package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/spool"
)

// MB stands for a megabyte: a tape has 150 MB of capacity in place of 1.5 TB, so it takes as long.
const MB = 100

// spoolRig has a drive as slow as a real one, with a spool of 10 GB, and a mounted volume.
func spoolRig(t *testing.T) (*rig, *line, tape.Spooled) {
	t.Helper()
	dir := t.TempDir()
	r := newRig(t, usual, fake.DriveOptions{}, 150e6, func(d tape.Drive) tape.Drive {
		return spool.New(d, spool.Options{
			Dir: dir, Size: 10_000 * MB, Least: 1000, Reserve: 1, Memory: 256 * MB,
			Fastest: 140 * MB, Slowest: 47 * MB, DriveMemory: 256 * MB, Log: quiet,
		})
	})
	r.ready()
	l := newLine()
	r.connect(l.way)
	v := r.spooled()
	r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
	return r, l, v
}

func (r *rig) put(v tape.Volume, name string, size int) {
	r.Helper()
	r.ok(put(r.Context(), v, name, bytesOf(name, size)))
}

func (r *rig) marked(v tape.Spooled) tape.Mark {
	r.Helper()
	m, err := v.Mark()
	r.ok(err)
	return m
}

// want checks what is on the tape, with an index.
func (r *rig) want(names ...string) {
	r.Helper()
	if got := r.onTape(); !slices.Equal(got, names) {
		r.Errorf("the tape has %q, want %q", got, names)
	}
}

// again connects, and returns when the drive can be used.
func (r *rig) again() (before Work) {
	r.Helper()
	r.connect(newLine().way)
	before = r.conn.Offers()[0].Work
	for r.conn.Offers()[0].Drive == nil {
		pass(time.Second)
	}
	return before
}

func TestOffers(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		if got := r.conn.Computer(); got != (Computer{Name: "pc", Version: "1.2.3", LTFS: "2.4.8.1", Start: "one"}) {
			t.Errorf("%+v", got)
		}
		first := r.drive()
		// The main program knows on which computer the drive is.
		info := r.real.Info()
		info.Computer = "pc"
		if o := r.conn.Offers()[0]; o.Spool != 10_000*MB || o.Without != "" || o.Info != info || first.Info() != info {
			t.Errorf("%+v", o)
		}
		r.ok(v.Unmount())

		second, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 6})
		r.ok(err)
		twin, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU3", Generation: 6})
		r.ok(err)
		plug := func(d ...tape.Drive) {
			r.mu.Lock()
			r.drives = d
			r.mu.Unlock()
			time.Sleep(3 * time.Second)
		}
		spooled := r.drives[0]
		plug(spooled, second, sameSerial{twin, "HU2"}, sameSerial{twin, ""})
		offers := r.conn.Offers()
		if len(offers) != 2 || offers[0].Drive != first || offers[1].Info.Serial != "HU2" || offers[1].Spool != 0 {
			t.Fatalf("%+v", offers)
		}
		plug(second)
		if offers := r.conn.Offers(); len(offers) != 1 || offers[0].Info.Serial != "HU2" {
			t.Errorf("%+v", offers)
		}
		_, err = first.Status(t.Context())
		r.is(err, tape.ErrDriveGone) // and not the one that is there now
		plug(sameSerial{r.real, "HU1"})
		if o := r.conn.Offers(); len(o) != 1 || o[0].Drive == nil || o[0].Drive == first {
			t.Errorf("a drive that was attached again is %+v", o)
		}
		plug()
		if o := r.conn.Offers(); len(o) != 0 {
			t.Errorf("%+v", o)
		}
	})
}

// sameSerial is a drive with another serial number.
type sameSerial struct {
	tape.Drive
	serial string
}

func (d sameSerial) Info() tape.DriveInfo {
	i := d.Drive.Info()
	i.Serial = d.serial
	return i
}

// A drive whose spool cannot be used says why, and works without one.
func TestNoSpool(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		r := newRig(t, usual, fake.DriveOptions{}, 150e6, func(d tape.Drive) tape.Drive {
			return spool.New(d, spool.Options{Dir: filepath.Join(missing, "deeper"), Log: quiet})
		})
		r.ok(os.WriteFile(missing, nil, 0o600))
		r.ready()
		r.connect(newLine().way)
		if o := r.conn.Offers()[0]; o.Spool != 0 || !strings.Contains(o.Without, missing) || o.Drive == nil {
			t.Errorf("%+v", o)
		}
		v := r.mount()
		if _, ok := tape.As[tape.Spooled](v); ok {
			t.Error("the volume has a spool")
		}
		r.put(v, "a", 100)
		r.ok(v.Unmount())
		r.want("a")
	})
}

// Whenever a mark is safe, the files in front of it are on the tape, and Stat has their positions.
func TestMarks(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		var inFront []int // of each mark
		for i := range 24 {
			r.put(v, fmt.Sprint(i), 500*MB)
			if i%4 == 3 {
				if m := r.marked(v); int(m) != len(inFront)+1 {
					t.Errorf("mark %d after %d others", m, len(inFront))
				}
				inFront = append(inFront, i+1)
			}
		}
		if m := r.marked(v); int(m) != len(inFront) {
			t.Errorf("a mark without a change is %d", m)
		}
		seen := map[tape.Mark]bool{}
		look := func() {
			safe := v.Spool().Safe
			seen[safe] = true
			if safe == 0 {
				return
			}
			onTape := r.onTape()
			for i := range inFront[safe-1] {
				f, err := v.Stat(fmt.Sprint(i))
				if err != nil || f.Position.Block == 0 && i > 0 || f.Position.Partition == "" {
					t.Errorf("mark %d is safe, and file %d is %+v, %v", safe, i, f, err)
				}
				if !slices.Contains(onTape, f.Path) {
					t.Errorf("mark %d is safe, and the tape does not have file %d", safe, i)
				}
			}
		}
		done := make(chan error, 1)
		go func() { done <- v.Sync() }()
		for waiting := true; waiting; {
			select {
			case err := <-done:
				r.ok(err)
				waiting = false
			case <-time.After(500 * time.Millisecond):
			}
			look()
		}
		if len(seen) < 4 || !seen[tape.Mark(len(inFront))] {
			t.Errorf("only these marks were seen to be safe: %v", seen)
		}
		if s := v.Spool(); s.Waiting != 0 || s.Room == 0 || s.Speed.Fastest != 140*MB {
			t.Errorf("%+v", s)
		}
		r.ok(v.Unmount())
		<-v.Done()
	})
}

// The positions travel in front of the mark that makes them safe, so the main program never sees one
// without the other.
func TestPositionsComeFirst(t *testing.T) {
	t.Parallel()
	sent := httptest.NewRecorder()
	v := &mounted{volume: placedFiles{}, spooled: placedFiles{}, mount: &call{w: sent}, holds: make(chan struct{}, 1)}
	v.unplaced, v.marks = []string{"a", "b", "c"}, []placedMark{{1, 1}, {2, 2}, {3, 3}}
	v.askSpool()
	var order []string
	for f := (frames{r: sent.Body}); ; {
		_, payload, err := f.next(largestFrame)
		if err == io.EOF {
			break
		}
		var c volumeChange
		if err := errors.Join(err, decode(payload, &c)); err != nil {
			t.Fatal(err)
		}
		for _, f := range c.Files {
			order = append(order, f.Path)
		}
		if c.Spool != nil {
			order = append(order, fmt.Sprint("mark ", c.Spool.Safe))
		}
	}
	if want := []string{"a", "b", "mark 2"}; !slices.Equal(order, want) || !slices.Equal(v.unplaced, []string{"c"}) {
		t.Errorf("sent %q, want %q; %q waits", order, want, v.unplaced)
	}
}

// placedFiles is a volume where every file has a position and two marks are safe.
type placedFiles struct{ tape.Spooled }

func (placedFiles) Spool() tape.SpoolState { return tape.SpoolState{Safe: 2} }
func (placedFiles) Stat(path string) (tape.File, error) {
	return tape.File{Path: path, Size: 1, Position: tape.Position{Partition: "b", Block: 7}}, nil
}

// After a break, a tape that runs goes on to the last mark, and one that does not stays as it is.
func TestBreakWithSpool(t *testing.T) {
	t.Parallel()
	// full fills the spool, so that the tape runs.
	full := func(r *rig, v tape.Spooled) {
		for i := range 9 {
			r.put(v, fmt.Sprint(i), 1000*MB)
		}
		r.marked(v)
		r.put(v, "late", 1500*MB)
		if !v.Spool().Writing {
			pass(2 * time.Second)
		}
		if !v.Spool().Writing {
			r.Fatal("the tape does not run")
		}
	}
	marked := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8"}

	t.Run("nobody comes back for hours", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, l, v := spoolRig(t)
			full(r, v)
			w, err := v.Create(t.Context(), "open", time.Time{})
			r.ok(err)
			_, err = w.Write(make([]byte, 100*MB))
			r.ok(err)
			l.cut()
			r.is(w.Close(), tape.ErrDriveGone)
			r.ok(v.Leave())
			time.Sleep(3 * time.Hour)
			r.want(marked...)
			if before := r.again(); before != "" {
				t.Errorf("still there: %s", before)
			}
			v = r.spooled()
			r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
			r.ok(v.Unmount())
			r.want(marked...)
		})
	})
	t.Run("the next connection comes at once", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, l, v := spoolRig(t)
			full(r, v)
			l.cut()
			<-r.ends
			time.Sleep(3 * time.Second)
			start := time.Now()
			if before := r.again(); before != Writing {
				t.Errorf("in the drive runs %q", before)
			}
			// One file of 1 GB, an index and the unmount.
			if d := time.Since(start); d > 5*time.Minute {
				t.Errorf("the drive was free after %v", d)
			}
			if n := len(r.onTape()); n == 0 || n > 5 {
				t.Errorf("%d files are on the tape", n)
			}
			v = r.spooled()
			r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
			files, err := v.List(t.Context())
			r.ok(err)
			if len(files) != 9 || files[8].Position.Block == 0 {
				t.Errorf("after Begin, there are %+v", files)
			}
			r.ok(v.Unmount())
			r.want(marked...)
		})
	})
	t.Run("the tape has not started", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, l, v := spoolRig(t)
			r.put(v, "a", 500*MB)
			r.marked(v)
			r.put(v, "b", 500*MB)
			l.cut()
			r.again()
			r.want()
			v = r.spooled()
			r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
			r.ok(v.Unmount())
			r.want("a")
		})
	})
	t.Run("during a Sync", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, l, v := spoolRig(t)
			r.put(v, "a", 5000*MB)
			time.AfterFunc(9*time.Second, func() {
				// What another connection would hear, however soon it comes.
				if work := r.agent.list(nil).Drives[0].Work; work != Writing {
					t.Errorf("in the drive runs %q", work)
				}
			})
			time.AfterFunc(10*time.Second, l.cut)
			r.is(v.Sync(), tape.ErrDriveGone)
			if before := r.again(); before != Writing {
				t.Errorf("in the drive runs %q", before)
			}
			r.want("a") // nothing can cut a Sync short
		})
	})
}

func TestStopAndLeave(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		for i := range 4 {
			r.put(v, fmt.Sprint(i), 2000*MB)
		}
		r.marked(v)
		done := make(chan error, 1)
		ctx, cancel := context.WithCancel(t.Context())
		go func() { done <- put(ctx, v, "more", make([]byte, 9000*MB)) }() // it fills the spool
		time.Sleep(20 * time.Second)
		cancel()
		r.is(<-done, context.Canceled)
		r.ok(v.Stop(t.Context()))
		_, err := v.Create(t.Context(), "x", time.Time{})
		r.is(err, tape.ErrReadOnly)
		files, err := v.List(t.Context())
		r.ok(err)
		if len(files) == 0 || len(files) > 3 || files[0].Position == (tape.Position{}) {
			t.Errorf("after Stop: %+v", files)
		}
		r.ok(v.Unmount())

		v = r.spooled()
		ended := make(chan error, 1)
		go func() { ended <- v.Begin(t.Context(), "key", tape.SpoolOptions{}) }()
		time.Sleep(10 * time.Second)
		r.is(v.Sync(), tape.ErrBusy)
		r.is(v.Leave(), tape.ErrBusy)
		r.ok(<-ended)
		r.put(v, "a", 2000*MB)
		r.put(v, "b", 2000*MB)
		r.marked(v)
		r.ok(v.Leave())
		r.ok(v.Leave())
		r.ok(v.Unmount())
		_, err = v.List(t.Context())
		r.is(err, tape.ErrUnmounted)
		_, err = r.drive().Mount(t.Context(), tape.ReadWrite)
		r.is(err, tape.ErrBusy)
		r.ok(v.Stop(t.Context()))
		<-v.Done()
		r.want("0", "1", "2", "3")
		r.ok(r.mount().Unmount())
	})
}

// The log of the agent says who wants an unmount, because LTFS and the drive cannot tell.
func TestWhoUnmounts(t *testing.T) {
	t.Parallel()
	for _, spooled := range []bool{false, true} {
		in(t, func(t *testing.T) {
			var around func(tape.Drive) tape.Drive
			if spooled {
				around = withSpool(t, 10_000)
			}
			r := newRig(t, usual, fake.DriveOptions{}, 150e6, around)
			var log bytes.Buffer // slog writes one line at a time, and it is read when nothing runs
			r.log = slog.New(slog.NewTextHandler(&log, nil))
			r.start()
			r.ready()
			r.connect(newLine().way)
			r.ok(r.mount().Unmount())
			synctest.Wait()
			const asked, over = "the main program unmounts the tape", "the main program does not use the tape any more"
			if got := log.String(); strings.Count(got, asked) != 1 || strings.Contains(got, over) {
				t.Errorf("spool %t, after Unmount:\n%s", spooled, got)
			}
			log.Reset()
			r.mount()
			r.conn.Close()
			r.agent.Shutdown(t.Context())
			synctest.Wait()
			if got := log.String(); strings.Contains(got, asked) || strings.Count(got, over) != 1 {
				t.Errorf("spool %t, after the end of the connection:\n%s", spooled, got)
			}
		})
	}
}

// A cancelled Drain returns at once, and the tape goes on.
func TestDrain(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		for i := range 4 {
			r.put(v, fmt.Sprint(i), 2000*MB)
			r.marked(v)
		}
		var safe []tape.Mark
		for {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			began := time.Now()
			err := v.Drain(ctx)
			cancel()
			if took := time.Since(began); took > 6*time.Second {
				t.Fatalf("Drain took %v", took)
			}
			safe = append(safe, v.Spool().Safe)
			if err == nil {
				break
			}
			r.is(err, context.DeadlineExceeded)
		}
		if len(safe) < 8 || safe[0] != 0 || !slices.IsSorted(safe) || safe[len(safe)-1] != 4 {
			t.Errorf("after each call, these marks were safe: %v", safe)
		}
		for i := range 4 {
			if f, err := v.Stat(fmt.Sprint(i)); err != nil || f.Position == (tape.Position{}) {
				t.Errorf("%+v, %v", f, err)
			}
		}
		r.ok(v.Unmount())
		r.want("0", "1", "2", "3")
	})
}

// A cancelled Begin returns, and keeps the rest.
func TestBeginIsCancelled(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, l, v := spoolRig(t)
		for i := range 4 {
			r.put(v, fmt.Sprint(i), 2000*MB)
		}
		r.marked(v)
		l.cut()
		r.again()
		v = r.spooled()
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		r.is(v.Begin(ctx, "key", tape.SpoolOptions{}), context.DeadlineExceeded)
		r.ok(v.Unmount())
		if n := len(r.onTape()); n == 0 || n == 4 {
			t.Errorf("the tape has %d files", n)
		}
		v = r.spooled()
		r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
		r.ok(v.Unmount())
		r.want("0", "1", "2", "3")
	})
}

// A tape that ends early: the error comes late, and then the main program knows what is there.
func TestLateNoSpace(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		r.ok(r.tape.EndAt(2500 * MB))
		for i := range 5 {
			r.put(v, fmt.Sprint(i), 1000*MB)
		}
		r.is(v.Sync(), tape.ErrNoSpace)
		files, err := v.List(t.Context())
		r.ok(err)
		if len(files) != 2 || files[1].Path != "1" || files[1].Position.Block == 0 {
			t.Errorf("%+v", files)
		}
		_, err = v.Stat("2")
		r.is(err, fs.ErrNotExist)
		if u, err := v.Usage(); err != nil || u.Free != 0 {
			t.Errorf("%+v, %v", u, err)
		}
		_, err = v.Create(t.Context(), "x", time.Time{})
		r.is(err, tape.ErrNoSpace)
		r.ok(v.Unmount())
		r.want("0", "1")
	})
}

// Unmount says it too, if nothing else has.
func TestLateNoSpaceAtTheUnmount(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		r.ok(r.tape.EndAt(1500 * MB))
		r.put(v, "0", 1000*MB)
		r.put(v, "1", 1000*MB)
		r.is(v.Unmount(), tape.ErrNoSpace)
		r.want("0")
		r.ok(r.mount().Unmount())
	})
}

// The reason why a spool has failed reaches the job.
func TestReasonOfTheSpool(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		r.put(v, "a", 100*MB)
		dirs, err := filepath.Glob(filepath.Join(filepath.Dir(t.TempDir()), "*", "drive-HU1"))
		r.ok(err)
		for _, dir := range dirs {
			r.ok(os.RemoveAll(dir))
		}
		for i := range 50 {
			if err = put(t.Context(), v, fmt.Sprint(i), make([]byte, 100*MB)); err != nil {
				break
			}
		}
		if !errors.Is(err, tape.ErrDriveGone) || !strings.Contains(err.Error(), "the spool in ") {
			t.Errorf("%v", err)
		}
		r.is(v.Unmount(), tape.ErrDriveGone)
		if r.conn.Err() != nil {
			t.Error("the connection has ended, too")
		}
	})
}

// A file for which there is no room stops nothing else, and can be given up.
func TestFileThatWaits(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		r.real.SlowWrites(1000)
		r.put(v, "a", 9000*MB)
		ctx, cancel := context.WithCancel(t.Context())
		w, err := v.Create(ctx, "b", time.Time{})
		r.ok(err)
		written := make(chan error, 1)
		go func() { _, err := w.Write(make([]byte, 9000*MB+3*largestFrame)); written <- err }()
		time.Sleep(time.Minute)
		select {
		case err := <-written:
			t.Fatalf("the spool has room for everything: %v", err)
		default:
		}
		start := time.Now()
		r.ok(r.conn.Ping(t.Context()))
		_, err = r.drive().Status(t.Context())
		r.ok(err)
		_, err = v.List(t.Context())
		r.ok(err)
		r.is(v.Sync(), tape.ErrBusy)
		cancel()
		r.is(<-written, context.Canceled)
		r.is(w.Close(), context.Canceled)
		if d := time.Since(start); d > time.Second {
			t.Errorf("it has taken %v", d)
		}
		r.real.SlowWrites(1)
		r.ok(v.Unmount())
		r.want("a")
	})
}

// The room on the tape is right after each file, without a question to the drive for each of them.
func TestUsage(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, _, v := spoolRig(t)
		empty, err := v.Usage()
		r.ok(err)
		for i := range 5 {
			r.put(v, fmt.Sprint(i), 100*MB)
			if u, err := v.Usage(); err != nil || u.Capacity != empty.Capacity || empty.Free-u.Free != int64(i+1)*100*MB {
				t.Errorf("after %d files: %+v, %v", i+1, u, err)
			}
		}
		before, _ := v.Usage()
		w, err := v.Create(t.Context(), "dropped", time.Time{})
		r.ok(err)
		_, err = w.Write(make([]byte, 5000*MB))
		r.ok(err)
		w.Abort()
		if u, _ := v.Usage(); u != before {
			t.Errorf("a file that was dropped has taken %d", before.Free-u.Free)
		}
		r.ok(v.Unmount())
	})
}

// Shutdown ends everything in the limit that it gets, and nothing that is safe is lost.
func TestShutdown(t *testing.T) {
	t.Parallel()
	for _, limit := range []time.Duration{time.Second, time.Hour} {
		in(t, func(t *testing.T) {
			r, _, v := spoolRig(t)
			r.put(v, "a", 2000*MB)
			r.put(v, "b", 2000*MB)
			r.marked(v)
			synced := make(chan error, 1)
			go func() { synced <- v.Sync() }()
			time.Sleep(time.Second)
			second, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5})
			r.ok(err)
			blank, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5})
			r.ok(err)
			r.ok(second.Insert(blank))
			r.ok(second.Load(t.Context()))
			r.mu.Lock()
			r.drives = append(r.drives, second)
			r.mu.Unlock()
			time.Sleep(3 * time.Second)
			formatted := make(chan error, 1)
			other := r.conn.Offers()[1].Drive
			go func() { formatted <- other.Format(t.Context(), names) }()
			time.Sleep(time.Second)

			ctx, stop := context.WithTimeout(t.Context(), limit)
			defer stop()
			r.agent.Shutdown(ctx)
			r.is(<-synced, tape.ErrDriveGone)
			r.is(<-formatted, tape.ErrDriveGone)
			status, err := second.Status(t.Context())
			r.ok(err)
			if want := map[bool]tape.Content{true: tape.ContentVolume, false: tape.ContentOther}[limit > time.Minute]; status.Tape.Content != want {
				t.Errorf("with a limit of %v, the other tape is %s", limit, status.Tape.Content)
			}
			if limit > time.Minute {
				r.want("a", "b")
			} else {
				r.want("a") // the other one is in the spool
			}
			free, err := r.real.Mount(t.Context(), tape.ReadWrite)
			r.ok(err)
			r.ok(free.Unmount())
			r.is(r.agent.Serve(&end{l: newLine(), in: newLine().up, out: newLine().down}), ErrStopping)
			r.agent.Shutdown(t.Context()) // has nothing to do
		})
	}
}

// Sync and Unmount wait until the tape has the whole spool, which can need hours. They end when the time
// to stop is over, so that Docker does not kill the agent before the tape has its last index. What the
// tape has not got stays in the spool.
func TestShutdownWhileTheSpoolIsEmptied(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(tape.Spooled) error{"Sync": tape.Spooled.Sync, "Unmount": tape.Spooled.Unmount} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r, _, v := spoolRig(t)
				all := []string{"0", "1", "2", "3", "4", "5", "6", "7"}
				for _, name := range all {
					r.put(v, name, 1000*MB)
				}
				r.marked(v)
				ended := make(chan error, 1)
				go func() { ended <- call(v) }()
				time.Sleep(5 * time.Second)
				start := time.Now()
				ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
				defer stop()
				r.agent.Shutdown(ctx)
				if took := time.Since(start); took > 90*time.Second { // with an index and the unmount
					t.Errorf("it has taken %v", took)
				}
				r.is(<-ended, tape.ErrDriveGone)
				if got := r.onTape(); len(got) == 0 || len(got) > 5 || !slices.Equal(got, all[:len(got)]) {
					t.Errorf("the tape has %q", got)
				}
				r.start()
				r.again()
				v = r.spooled()
				r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
				r.ok(v.Unmount())
				r.want(all...)
			})
		})
	}
}

// After Shutdown, the process ends. So nothing may still ask a drive then, also no question that
// changes nothing.
func TestShutdownWaitsForQuestions(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		d := &slowStatus{}
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(real tape.Drive) tape.Drive { d.Drive = real; return d })
		r.connect(newLine().way)
		asked := make(chan error, 1)
		go func() { _, err := r.drive().Status(t.Context()); asked <- err }()
		time.Sleep(time.Second)
		r.agent.Shutdown(t.Context())
		if asking := d.asking.Load(); asking != 0 {
			t.Errorf("%d calls still use the drive", asking)
		}
		r.is(<-asked, tape.ErrDriveGone)
	})
}

// slowStatus is a drive that takes five seconds for an answer, whatever its context says.
type slowStatus struct {
	tape.Drive
	asking atomic.Int32
}

func (d *slowStatus) Status(ctx context.Context) (tape.Status, error) {
	d.asking.Add(1)
	defer d.asking.Add(-1)
	<-time.After(5 * time.Second)
	return d.Drive.Status(ctx)
}

// A large file does not keep a computer from going off: it stays in the spool.
func TestShutdownWithALargeFile(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, l, v := spoolRig(t)
		r.put(v, "a", 9000*MB)
		r.marked(v)
		w, err := v.Create(t.Context(), "b", time.Time{})
		r.ok(err)
		written := make(chan error, 1)
		go func() { _, err := w.Write(make([]byte, 3*largestFrame)); written <- err }() // it fills the spool
		time.Sleep(5 * time.Second)
		if !v.Spool().Writing {
			t.Error("the tape does not run")
		}
		l.cut()
		r.is(<-written, tape.ErrDriveGone)
		w.Abort()
		start := time.Now()
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		defer stop()
		r.agent.Shutdown(ctx)
		if d := time.Since(start); d > 2*time.Minute {
			t.Errorf("it has taken %v", d)
		}
		r.want()
		r.start()
		r.again()
		v = r.spooled()
		r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{}))
		r.ok(v.Unmount())
		r.want("a")
	})
}

// Whenever a Mount is cancelled, the caller gets no volume, and the drive is free.
func TestCancelledMount(t *testing.T) {
	t.Parallel()
	for _, spooled := range []bool{false, true} {
		for _, after := range []time.Duration{0, time.Second, 29 * time.Second, 30 * time.Second, 30*time.Second + 1, 31 * time.Second} {
			in(t, func(t *testing.T) {
				var around func(tape.Drive) tape.Drive
				if spooled {
					around = withSpool(t, 3e6)
				}
				r := newRig(t, usual, fake.DriveOptions{}, 0, around)
				r.ready()
				r.connect(newLine().way)
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(after, cancel)
				v, err := r.drive().Mount(ctx, tape.ReadWrite)
				if err == nil {
					if after < 30*time.Second {
						t.Errorf("a mount that was cancelled after %v has a volume", after)
					}
					r.ok(v.Unmount())
				} else {
					r.is(err, context.Canceled)
				}
				r.ok(r.mount().Unmount())
			})
		}
	}
}

// Reading: an error in the middle of a file, one that ends early, and one that is cancelled while the
// tape is slow.
func TestReading(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 150e6, nil)
		r.ready()
		r.connect(newLine().way)
		v := r.mount()
		r.put(v, "a", 5e6)
		r.put(v, "b", 1000)
		r.ok(v.Sync())
		r.ok(r.tape.MakeUnreadable("a", 3e6))
		file, err := v.Open(t.Context(), "a", 0, tape.ToEnd)
		r.ok(err)
		got, err := io.ReadAll(file)
		r.is(err, tape.ErrMedia)
		if !bytes.Equal(got, bytesOf("a", 5e6)[:3e6]) {
			t.Errorf("%d bytes in front of the error", len(got))
		}
		_, err = file.Read(make([]byte, 1))
		r.is(err, tape.ErrMedia)
		r.ok(file.Close())
		r.ok(file.Close())

		for range 3 { // given up early
			file, err = v.Open(t.Context(), "a", 0, tape.ToEnd)
			r.ok(err)
			_, err = io.ReadFull(file, make([]byte, 10))
			r.ok(err)
			r.ok(file.Close())
		}
		ctx, cancel := context.WithCancel(t.Context())
		file, err = v.Open(ctx, "a", 0, tape.ToEnd)
		r.ok(err)
		_, err = io.ReadFull(file, make([]byte, 10))
		r.ok(err)
		cancel()
		_, err = io.Copy(io.Discard, file)
		r.is(err, context.Canceled)
		r.ok(file.Close())

		file, err = v.Open(t.Context(), "b", 990, tape.ToEnd)
		r.ok(err)
		got, err = io.ReadAll(file)
		r.ok(err)
		if !bytes.Equal(got, bytesOf("b", 1000)[990:]) {
			t.Error("the range has other bytes")
		}
		r.ok(file.Close())
		for _, path := range []string{"../etc/passwd", "/etc/passwd", "\xff", ""} {
			_, err = v.Open(t.Context(), path, 0, tape.ToEnd)
			r.is(err, fs.ErrNotExist)
			r.is(v.Remove(path), fs.ErrNotExist)
			r.is(v.Rename(path, "x"), fs.ErrNotExist)
		}
		r.ok(v.Unmount())
	})
}

// A volume with more files than fit into one message.
func TestManyFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t, quick, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 0, nil)
	r.ready()
	v, err := r.real.Mount(t.Context(), tape.ReadWrite)
	r.ok(err)
	long := strings.Repeat("\"", 200) + "/" // as JSON, it needs twice the room
	for i := range 3*filesAtOnce + 7 {
		r.ok(put(t.Context(), v, strings.Repeat(long, 15)+fmt.Sprint(i), []byte("x")))
	}
	r.ok(v.Unmount())
	want := r.onTape()
	r.connect(direct)
	files, err := r.mount().List(t.Context())
	r.ok(err)
	var got []string
	for _, f := range files {
		got = append(got, f.Path)
		if f.Size != 1 || f.Position.Partition == "" {
			t.Errorf("%+v", f)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d files, want %d", len(got), len(want))
	}
}

// Two drives of one computer work at once over the one connection.
func TestTwoDrives(t *testing.T) {
	t.Parallel()
	r := newRig(t, quick, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 20e6, withSpool(t, 3e6))
	second, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: fake.Instant})
	r.ok(err)
	other, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20e6})
	r.ok(err)
	r.ok(second.Insert(other))
	r.drives = append(r.drives, second)
	r.connect(direct)
	ended := make(chan error)
	for i, o := range r.conn.Offers() {
		go func() {
			ended <- func() error {
				ctx := t.Context()
				if err := errors.Join(o.Drive.Load(ctx), o.Drive.Format(ctx, names)); err != nil {
					return err
				}
				v, err := o.Drive.Mount(ctx, tape.ReadWrite)
				if err != nil {
					return err
				}
				for k := range 20 {
					name := fmt.Sprintf("%d/%d", i, k)
					if err := put(ctx, v, name, bytesOf(name, 300_000)); err != nil {
						return err
					}
				}
				return v.Unmount()
			}()
		}()
	}
	r.ok(<-ended)
	r.ok(<-ended)
	for i, on := range []*fake.Tape{r.tape, other} {
		for k := range 20 {
			name := fmt.Sprintf("%d/%d", i, k)
			if got, err := on.ReadFile(name); err != nil || !bytes.Equal(got, bytesOf(name, 300_000)) {
				t.Errorf("%s: %d bytes, %v", name, len(got), err)
			}
		}
	}
}

// What breaks the limits ends the connection, and the agent stays as it is.
func TestTooMuch(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func(*rig, tape.Volume) error{
		"arguments": func(r *rig, v tape.Volume) error { return v.Remove(strings.Repeat("x", mostArguments)) },
		"a frame": func(r *rig, v tape.Volume) error {
			w, err := v.Create(r.Context(), "a", time.Time{})
			r.ok(err)
			_ = w.(*writer).up.send(seal(content, make([]byte, frameHead+largestFrame+1)))
			return w.Close()
		},
		"damaged content": func(r *rig, v tape.Volume) error {
			w, err := v.Create(r.Context(), "a", time.Time{})
			r.ok(err)
			piece := seal(content, make([]byte, frameHead+100))
			piece[50]++
			_ = w.(*writer).up.send(piece)
			return w.Close()
		},
		"content without an end": func(r *rig, v tape.Volume) error {
			w, err := v.Create(r.Context(), "a", time.Time{})
			r.ok(err)
			_ = w.(*writer).up.send(seal(content, make([]byte, frameHead+100)))
			w.(*writer).up.complete()
			synctest.Wait() // the end is on its way
			return w.Close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
				r.ready()
				r.connect(newLine().way)
				r.is(f(r, r.mount()), tape.ErrDriveGone)
				<-r.conn.Done()
				r.is(<-r.ends, errDamaged)
				r.again()
				r.want()
			})
		})
	}
}

// A drive that panics costs the connection and not the agent.
func TestPanic(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(d tape.Drive) tape.Drive { return panics{d} })
		r.connect(newLine().way)
		r.is(r.drive().Load(t.Context()), tape.ErrDriveGone)
		if err := <-r.ends; err == nil || !strings.Contains(err.Error(), "a bug") {
			t.Error(err)
		}
		r.again()
		_, err := r.drive().Status(t.Context())
		r.ok(err)
	})
}

type panics struct{ tape.Drive }

func (panics) Load(context.Context) error { panic("a bug") }

// Nothing is left when both sides have ended, and an idle mount has no cost.
func TestNothingIsLeft(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		r.ready()
		r.connect(newLine().way)
		r.mount()
		r.conn.Close()
		r.conn.Close()
		r.agent.Shutdown(t.Context())
		synctest.Wait()
		r.agent.mu.Lock()
		defer r.agent.mu.Unlock()
		r.agent.session.mu.Lock()
		defer r.agent.session.mu.Unlock()
		if len(r.agent.uses) != 0 || len(r.agent.session.calls) != 0 || len(r.agent.session.volumes) != 0 {
			t.Errorf("%v, %v, %v", r.agent.uses, r.agent.session.calls, r.agent.session.volumes)
		}
	})
}
