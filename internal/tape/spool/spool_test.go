package spool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// crash ends the process and starts the next one, which mounts the tape.
func (r *rig) crash() {
	r.Helper()
	r.real.CrashApp()
	_ = r.volume.Unmount()
	r.next()
}

func (r *rig) next() {
	r.Helper()
	r.start()
	r.ok(r.real.Load(r.Context()))
	r.mount()
}

func (r *rig) begin(key string) {
	r.Helper()
	r.ok(r.volume.Begin(r.Context(), key, tape.SpoolOptions{}))
}

// onDisk returns what the spool has on the disk, without the journal.
func (r *rig) onDisk() []string {
	return slices.DeleteFunc(r.disk.list(), func(name string) bool { return name == journalName })
}

func (r *rig) emptyDisk() {
	r.Helper()
	if left := r.onDisk(); len(left) > 0 {
		r.Errorf("the spool still has %q", left)
	}
}

// Large and small compared with the spool, and with its pieces and parts.
func TestSizes(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 100_000})
		var names []string
		for _, size := range []int{0, 1, 511, 512, 513, 1561, 1562, 1563, 6248, 6249, 12_500, 49_000, 51_000, 60_000, 99_000, 100_000, 100_001, 350_000, 7} {
			name := fmt.Sprint(size)
			names = append(names, name)
			r.write(name, size)
		}
		r.lists(names...)
		r.ok(r.volume.Sync())
		r.want(names...)
		r.lists(names...)
		r.emptyDisk()
		if r.disk.most > 100_000 {
			t.Errorf("the spool had %d bytes", r.disk.most)
		}
		if s := r.volume.Spool(); s.Waiting != 0 || s.Room != 100_000 {
			t.Errorf("%+v", s)
		}
		r.ok(r.volume.Unmount())
		if len(r.disk.list()) != 0 {
			t.Errorf("the spool still has %q", r.disk.list())
		}
	})
}

// A file larger than half of the spool waits like any other one, so it is still there after a crash.
// One for which the spool has no room goes to the tape while it arrives, and only that.
func TestWhatPassesThrough(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 100_000})
		r.begin("key")
		r.write("large", 70_000)
		if !r.watch.begins.IsZero() {
			t.Error("the tape has started although the spool has room")
		}
		r.marked()
		r.crash()
		r.begin("key")
		r.want("large")

		w, err := r.volume.Create(t.Context(), "larger", time.Time{})
		r.ok(err)
		p := content("larger", 300_000)
		_, err = w.Write(p[:200_000])
		r.ok(err)
		synctest.Wait()
		if used := r.disk.used(); used > 100_000 {
			t.Errorf("the spool has %d bytes", used)
		}
		r.lists("large") // it is not complete
		_, err = w.Write(p[200_000:])
		r.ok(err)
		r.ok(w.Close())
		r.lists("large", "larger")
		r.ok(r.volume.Unmount())
		r.want("large", "larger")
	})
}

// So many files that their number fills the spool and not their size.
func TestThousandsOfTinyFiles(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.drive.most = 120
		r.ok(r.volume.Unmount())
		r.mount()
		const all = 1200
		for i := range all {
			r.write(fmt.Sprintf("folder %d/%04d", i/100, i), i%7)
			if len(r.disk.list()) > 121 {
				t.Fatalf("%d files are in the spool", len(r.disk.files))
			}
		}
		if len(r.listed()) != all {
			t.Error("some are not listed")
		}
		r.ok(r.volume.Unmount())
		files, err := r.tape.Files()
		r.ok(err)
		if len(files) != all || r.watch.syncs > 3*all/120+6 {
			t.Errorf("%d files on the tape, with %d indexes", len(files), r.watch.syncs)
		}
	})
}

// Names that are valid on a tape and not on every disk never get to the disk. This test uses a
// real folder.
func TestNames(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		dir := t.TempDir()
		r := fast(t, Options{Size: 100_000, Dir: dir})
		r.drive.files = folder(filepath.Join(dir, "drive-HU1"))
		r.ok(r.volume.Unmount())
		r.mount()
		names := []string{
			"CON", "con", "a:b", `back\slash`, "what?*|<>\"", " space ", "dot.", "Zażółć gęślą jaźń", "Zażółć",
			"-rf", "~", strings.Repeat("long/", 60) + strings.Repeat("x", 200), "journal", "trial",
		}
		for i, name := range names {
			r.write(name, 1000*i)
		}
		left, err := os.ReadDir(filepath.Join(dir, "drive-HU1"))
		r.ok(err)
		if len(left) < len(names)/2 {
			t.Errorf("only %d files are in the folder", len(left))
		}
		for _, f := range left {
			if !regexp.MustCompile(`^(journal|[A-Z2-7]{10}-\d+\.\d+)$`).MatchString(f.Name()) {
				t.Errorf("the folder has %q", f.Name())
			}
		}
		r.ok(r.volume.Unmount())
		r.want(names...)
		if left, err := os.ReadDir(filepath.Join(dir, "drive-HU1")); err != nil || len(left) != 0 {
			t.Errorf("%v, %v are left", left, err)
		}
	})
	for serial, want := range map[string]string{"HU1234ABCD": "drive-HU1234ABCD", "../x": "drive-_2e_2e_2fx", "": "drive-", "a b": "drive-a_20b"} {
		if got := folderName(serial); got != want {
			t.Errorf("the folder of %q is %q, want %q", serial, got, want)
		}
	}
}

// An aborted file costs no tape, gives its room back and leaves its name free.
func TestAbort(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 100_000})
		for range 20 {
			w, err := r.volume.Create(t.Context(), "a", time.Time{})
			r.ok(err)
			_, err = w.Write(content("no", 60_000))
			r.ok(err)
			w.Abort()
			w.Abort()
			r.is(w.Close(), w.Close())
			r.emptyDisk()
		}
		ctx, cancel := context.WithCancel(t.Context())
		w, err := r.volume.Create(ctx, "a", time.Time{})
		r.ok(err)
		_, err = w.Write(content("no", 60_000))
		r.ok(err)
		cancel()
		_, err = w.Write([]byte("x"))
		r.is(err, context.Canceled)
		if !r.watch.begins.IsZero() {
			t.Error("the tape has got something")
		}
		r.write("a", 100)

		// One that passes through has to go from the tape, too.
		w, err = r.volume.Create(t.Context(), "b", time.Time{})
		r.ok(err)
		_, err = w.Write(content("no", 250_000))
		r.ok(err)
		w.Abort()
		r.write("b", 200)
		r.lists("a", "b")
		r.ok(r.volume.Unmount())
		r.want("a", "b")
	})
}

// What the context of a file says counts also while the caller waits for room, and while the tape
// waits for the rest of the file.
func TestCancelledWhileItWaits(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		for i := range 9 {
			r.write(fmt.Sprint(i), 1000*MB)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		began := time.Now()
		r.is(put(ctx, r.volume, "waits for room", make([]byte, 2000*MB)), context.DeadlineExceeded)
		if took := time.Since(began); took != 10*time.Second {
			t.Errorf("it took %v", took)
		}

		ctx, cancel = context.WithTimeout(t.Context(), 10*time.Minute)
		defer cancel()
		w, err := r.volume.Create(ctx, "passes through", time.Time{})
		r.ok(err)
		_, err = w.Write(make([]byte, 20_000*MB))
		r.ok(err)
		time.Sleep(time.Hour) // the source hangs
		r.lists("0", "1", "2", "3", "4", "5", "6", "7", "8")
		w.Abort()
		r.ok(r.volume.Unmount())
		r.want("0", "1", "2", "3", "4", "5", "6", "7", "8")
	})
}

// A file that is replaced, renamed or removed while it waits.
func TestChangesOfWhatWaits(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.begin("key")
		r.write("a", 100)
		r.write("b", 200)
		r.write("c/d", 300)
		_, err := r.volume.Create(t.Context(), "a", time.Time{})
		r.is(err, fs.ErrExist)
		_, err = r.volume.Create(t.Context(), "c", time.Time{})
		r.is(err, fs.ErrExist)
		_, err = r.volume.Create(t.Context(), "a/x", time.Time{})
		r.is(err, fs.ErrExist)
		r.marked()

		r.ok(r.volume.Remove("a"))
		r.write("a", 101)
		r.ok(r.volume.Rename("b", "e"))
		r.write("b", 201)
		r.is(r.volume.Remove("nothing"), fs.ErrNotExist)
		r.is(r.volume.Rename("nothing", "else"), fs.ErrNotExist)
		r.ok(r.volume.SetLabel("New text"))
		r.lists("e", "c/d", "a", "b")
		r.marked()

		// The tape still has the old a after the crash. So what was written after that does not come
		// back, because it belongs to the new one.
		r.ok(r.volume.Remove("a"))
		r.write("a", 102)
		r.write("belongs to the new a", 10)
		r.marked()
		r.crash()
		r.begin("key")
		r.lists("e", "c/d", "a", "b")
		if f, err := r.volume.Stat("a"); err != nil || f.Size != 101 {
			t.Errorf("a has %d bytes, %v", f.Size, err)
		}
		r.ok(r.volume.Unmount())
	})
}

// What waits can be read at once, from the tape.
func TestOpen(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.write("a", 5000)
		f, err := r.volume.Open(t.Context(), "a", 0, -1)
		r.ok(err)
		_, err = r.volume.Create(t.Context(), "b", time.Time{})
		r.is(err, tape.ErrBusy)
		r.is(r.volume.Sync(), tape.ErrBusy)
		r.is(r.volume.Unmount(), tape.ErrBusy)
		r.is(r.volume.Leave(), tape.ErrBusy)
		r.is(r.volume.Stop(t.Context()), tape.ErrBusy)
		_, err = r.volume.Mark()
		r.is(err, tape.ErrBusy)
		got, err := io.ReadAll(f)
		r.ok(err)
		r.ok(f.Close())
		_ = f.Close()
		if string(got) != string(content("a", 5000)) {
			t.Error("it has other content")
		}
		r.ok(r.volume.Unmount())
	})
}

// A volume for reading has no spool, and what waits for the tape stays.
func TestReadOnly(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.begin("key")
		r.write("a", 100)
		r.marked()
		r.real.CrashApp()
		_ = r.volume.Unmount()
		before := r.disk.list()
		r.start()
		r.ok(r.real.Load(t.Context()))
		repaired, err := r.real.Mount(t.Context(), tape.ReadWrite)
		r.ok(err)
		r.ok(repaired.Unmount())
		v, err := r.drive.Mount(t.Context(), tape.ReadOnly)
		r.ok(err)
		if _, spooled := tape.As[tape.Spooled](v); spooled {
			t.Error("it has a spool")
		}
		r.ok(v.Unmount())
		if after := r.disk.list(); !slices.Equal(after, before) {
			t.Errorf("the spool has %q, and had %q", after, before)
		}

		// Neither does a mount that writes nothing touch it.
		r.mount()
		r.lists()
		r.ok(r.volume.Unmount())
		r.mount()
		r.begin("key")
		r.lists("a")
		r.ok(r.volume.Unmount())
		r.want("a")
	})
}

// Begin uses what is left only for the same volume and the same key, up to the last mark.
func TestWhatIsLeft(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		do   func(r *rig)
		key  string
		want []string
	}{
		{"the same key", func(*rig) {}, "key", []string{"a", "b"}},
		{"another key", func(*rig) {}, "other", nil},
		{"another tape", func(r *rig) {
			r.ok(r.real.Eject())
			r.ok(r.real.TakeOut())
			other, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 150e6})
			r.ok(err)
			r.tape = other
			r.ok(r.real.Insert(other))
			r.ok(r.real.Load(r.Context()))
			r.ok(r.real.Format(r.Context(), tape.FormatOptions{Name: "Other", Barcode: "T00002L5"}))
		}, "key", nil},
		{"an older format", func(r *rig) { r.editJournal(`"format":1`, `"format":0`) }, "key", nil},
		{"no journal", func(r *rig) { delete(r.disk.files, journalName) }, "key", nil},
		{"a journal with other content", func(r *rig) { r.disk.files[journalName] = []byte("what\x00is\nthis\n") }, "key", nil},
		{"the end of the journal is missing", func(r *rig) {
			text := r.disk.files[journalName]
			r.disk.files[journalName] = text[:bytes.LastIndex(text, []byte(`{"mark":2}`))+5]
		}, "key", []string{"a"}},
		{"a number in the journal is damaged", func(r *rig) {
			r.disk.files[journalName] = bytes.Replace(r.disk.files[journalName], []byte(`"path":"b"`), []byte(`"path":"c"`), 1)
		}, "key", []string{"a"}},
		{"files of others", func(r *rig) { r.disk.files["holiday.jpg"] = []byte("x") }, "key", []string{"a", "b"}},
		{"a damaged file", func(r *rig) {
			for _, name := range r.onDisk() {
				if strings.Contains(name, "-2.") {
					r.disk.files[name][100] ^= 1
				}
			}
		}, "key", []string{"a"}},
		{"a missing file", func(r *rig) {
			for _, name := range r.onDisk() {
				if strings.Contains(name, "-1.") {
					delete(r.disk.files, name)
				}
			}
		}, "key", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := fast(t, Options{})
				r.begin("key")
				r.write("a", 1000)
				r.marked()
				r.write("b", 2000)
				r.marked()
				r.write("not in front of a mark", 3000)
				r.real.CrashApp()
				_ = r.volume.Unmount()
				r.ok(r.real.Load(t.Context()))
				tt.do(r)
				r.next()
				r.begin(tt.key)
				r.want(tt.want...)
				r.lists(tt.want...)
				r.emptyDisk()
				if s := r.volume.Spool(); s.Safe != 0 || s.Waiting != 0 || s.Stops != 0 {
					t.Errorf("%+v", s)
				}
				if err := r.volume.Begin(t.Context(), "", tape.SpoolOptions{}); err == nil {
					t.Error("Begin works without a key")
				}
			})
		})
	}
}

// editJournal changes the first line and its sum.
func (r *rig) editJournal(from, to string) {
	first, rest, _ := strings.Cut(string(r.disk.files[journalName]), "\n")
	text := strings.Replace(first[9:], from, to, 1)
	if text == first[9:] {
		r.Fatalf("the journal begins with %s", first)
	}
	r.disk.files[journalName] = fmt.Appendf(nil, "%08x %s\n%s", checksum([]byte(text)), text, rest)
}

// Begin ends after the file in hand when its context does, and can be called again.
func TestBeginIsCancelled(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		r.begin("key")
		for i := range 5 {
			r.write(fmt.Sprint(i), 1000*MB)
		}
		r.marked()
		r.crash()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		r.is(r.volume.Begin(ctx, "key", tape.SpoolOptions{}), context.DeadlineExceeded)
		r.want("0", "1")
		r.lists("0", "1")
		r.begin("key")
		r.want("0", "1", "2", "3", "4")
		if err := r.volume.Begin(t.Context(), "key", tape.SpoolOptions{}); err == nil {
			t.Error("Begin can be called twice")
		}
		r.ok(r.volume.Unmount())
	})
}

// The tape is full, as Usage says.
func TestFullTape(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := rigOn(t, Options{}, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 200_000)
		u, err := r.volume.Usage()
		r.ok(err)
		r.write("a", int(u.Free)/2)
		after, err := r.volume.Usage()
		r.ok(err)
		if used := u.Free - after.Free; used != u.Free/2 {
			t.Errorf("a file of %d bytes takes %d", u.Free/2, used)
		}
		r.is(put(t.Context(), r.volume, "b", make([]byte, u.Free)), tape.ErrNoSpace)
		r.lists("a") // what fits is there
		_, err = r.volume.Create(t.Context(), "c", time.Time{})
		r.is(err, tape.ErrNoSpace)
		r.marked()
		r.ok(r.volume.Sync())
		r.want("a")
		r.ok(r.volume.Unmount())
	})
}

// The tape ends before it should, long after the files were closed.
func TestEarlyEnd(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"Sync", "Unmount", "Remove"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := fast(t, Options{})
				r.begin("key")
				r.ok(r.tape.EndAt(40_000))
				r.write("a", 10_000)
				safe := r.marked()
				for i := range 5 {
					r.write(fmt.Sprint(i), 10_000)
				}
				r.marked()
				switch end {
				case "Sync":
					r.is(r.volume.Sync(), tape.ErrNoSpace)
				case "Unmount":
					r.is(r.volume.Unmount(), tape.ErrNoSpace)
					r.want("a", "0")
					return
				case "Remove":
					r.is(r.volume.Remove("a"), tape.ErrNoSpace)
					_, err := r.volume.Mark()
					r.is(err, tape.ErrNoSpace)
					r.is(r.volume.Sync(), tape.ErrNoSpace)
				}
				r.want("a", "0")
				r.lists("a", "0")
				r.emptyDisk()
				if s := r.volume.Spool(); s.Safe != safe || s.Waiting != 0 {
					t.Errorf("%+v, want mark %d to be safe, and no other", s, safe)
				}
				_, err := r.volume.Mark()
				r.is(err, tape.ErrNoSpace)
				_, err = r.volume.Create(t.Context(), "more", time.Time{})
				r.is(err, tape.ErrNoSpace)
				if u, err := r.volume.Usage(); err != nil || u.Free != 0 {
					t.Errorf("%+v, %v", u, err)
				}
				r.ok(r.volume.Sync()) // the caller knows it now
				r.ok(r.volume.Remove("0"))
				r.ok(r.volume.Rename("a", "b"))
				r.ok(r.volume.Unmount())
			})
		})
	}
}

// The caller notices it while it writes, and stops in place of a Sync.
func TestStopAfterAnEarlyEnd(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 30_000})
		r.begin("key")
		r.watch.before = func(op, name string) error {
			if op == "write" && name == "2" {
				return tape.ErrNoSpace
			}
			return nil
		}
		var err error
		for i := 0; err == nil && i < 100; i++ {
			err = put(t.Context(), r.volume, fmt.Sprint(i), content(fmt.Sprint(i), 8000))
		}
		r.is(err, tape.ErrNoSpace)
		r.is(r.volume.Stop(t.Context()), tape.ErrNoSpace)
		r.want("0", "1")
		r.lists("0", "1")
		r.ok(r.volume.Stop(t.Context()))
		r.ok(r.volume.Unmount())
	})
}

// Errors of the tape that end the mount, while files wait.
func TestLost(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		do   func(r *rig)
		want error
		left bool // in the spool, for the next mount
	}{
		{"the tape is damaged", func(r *rig) { r.ok(r.tape.FailWritesAt(25_000)) }, tape.ErrMedia, false},
		{"the power is gone", func(r *rig) { r.real.PowerOffAfter(25_000) }, tape.ErrDriveGone, true},
		{"the power is gone in a sync", func(r *rig) { r.real.PowerOffAtSync(2, fake.BeforeIndex) }, tape.ErrDriveGone, true},
		{"the tape was pulled out", func(r *rig) {
			r.watch.before = func(op, name string) error {
				if op == "create" && name == "2" {
					r.ok(r.real.PullOut())
				}
				return nil
			}
		}, tape.ErrNoTape, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := fast(t, Options{})
				r.begin("key")
				r.write("0", 10_000)
				first := r.marked()
				r.ok(r.volume.Sync())
				tt.do(r)
				for i := range 4 {
					r.write(fmt.Sprint(i+1), 10_000)
					r.marked()
				}
				r.is(r.volume.Sync(), tt.want)
				if s := r.volume.Spool(); s.Safe < first || s.Safe > 3 || s.Waiting != 0 || s.Writing {
					t.Errorf("%+v", s)
				}
				_, err := r.volume.Create(t.Context(), "more", time.Time{})
				r.is(err, tt.want)
				_, err = r.volume.Mark()
				r.is(err, tt.want)
				r.is(r.volume.Remove("0"), tt.want)
				r.is(r.volume.Unmount(), tt.want)
				if left := len(r.onDisk()) > 0; left != tt.left {
					t.Errorf("the spool has %q", r.onDisk())
				}
				r.ok(r.volume.Unmount())
				if files, err := r.tape.Files(); err != nil || len(files) < int(r.volume.Spool().Safe) {
					t.Errorf("mark %d is safe with %d files on the tape, %v", r.volume.Spool().Safe, len(files), err)
				}
				_, err = r.volume.List(t.Context())
				r.is(err, tape.ErrUnmounted)
			})
		})
	}
}

// A drive that nobody uses for an hour while the spool fills can go as well. The next call says so.
func TestDriveGoesWhileTheSpoolFills(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.write("a", 100)
		r.real.PowerOff()
		_, err := r.volume.Create(t.Context(), "b", time.Time{})
		r.is(err, tape.ErrDriveGone)
		r.is(r.volume.Unmount(), tape.ErrDriveGone)
	})
}

// Stop finishes the file in hand. What waits is not listed any more, and Begin has it later.
func TestStop(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		r.begin("key")
		for i := range 10 {
			r.write(fmt.Sprint(i), 990*MB)
			r.marked()
		}
		r.write("last", 200*MB) // the spool is full, so the tape runs
		time.Sleep(90 * time.Second)
		began := time.Now()
		r.ok(r.volume.Stop(t.Context()))
		if took := time.Since(began); took > 40*time.Second {
			t.Errorf("Stop took %v", took)
		}
		on := r.listed()
		if len(on) == 0 || len(on) == 11 {
			t.Fatalf("the tape has %q", on)
		}
		r.want(on...)
		s := r.volume.Spool()
		if int(s.Safe) != len(on) || s.Waiting != 0 || s.Writing {
			t.Errorf("%+v with %q on the tape", s, on)
		}
		_, err := r.volume.Create(t.Context(), "more", time.Time{})
		r.is(err, tape.ErrReadOnly)
		r.is(r.volume.Remove("0"), tape.ErrReadOnly)
		_, err = r.volume.Mark()
		r.is(err, tape.ErrReadOnly)
		r.ok(r.volume.Sync())
		r.ok(r.volume.Stop(t.Context()))
		f, err := r.volume.Open(t.Context(), on[0], 0, -1)
		r.ok(err)
		r.ok(f.Close())
		r.ok(r.volume.Unmount())

		r.mount()
		r.begin("key")
		r.want("0", "1", "2", "3", "4", "5", "6", "7", "8", "9") // the last one had no mark
		r.ok(r.volume.Unmount())
		r.emptyDisk()
	})
}

// Drain starts the tape, and whoever calls it can do something else in between.
func TestDrain(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		r.begin("key")
		for i := range 8 {
			r.write(fmt.Sprint(i), 1000*MB)
			r.marked()
		}
		r.ok(r.volume.Remove("7")) // waits for the spool, like every Remove
		r.write("8", 1000*MB)
		for i := range 8 {
			r.write(fmt.Sprint("more/", i), 1000*MB)
			r.marked()
		}
		last, calls := r.marked(), 0
		for {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			began := time.Now()
			err := r.volume.Drain(ctx)
			cancel()
			if took := time.Since(began); took > time.Second {
				t.Fatalf("Drain took %v", took)
			}
			if calls++; err == nil {
				break
			}
			r.is(err, context.DeadlineExceeded)
			if calls == 20 {
				r.write("more/while it runs", 10*MB)
				last = r.marked()
			}
		}
		// 10 GB at 140 MB/s, and an index for each mark.
		if s := r.volume.Spool(); s.Safe != last || s.Waiting != 0 || s.Writing || s.Stops != 0 || calls < 40 || calls > 300 {
			t.Errorf("after %d calls: %+v, want mark %d", calls, s, last)
		}
		r.want("0", "1", "2", "3", "4", "5", "6", "8", "more/0", "more/1", "more/2", "more/3", "more/4", "more/5", "more/6", "more/7", "more/while it runs")
		r.ok(r.volume.Stop(t.Context()))
		r.ok(r.volume.Drain(t.Context()))
		r.ok(r.volume.Unmount())
		r.is(r.volume.Drain(t.Context()), tape.ErrUnmounted)
	})
}

// Before the tape has started, there is nothing to finish.
func TestStopBeforeTheTapeStarts(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		r.begin("key")
		r.write("a", 100*MB)
		r.marked()
		began := time.Now()
		r.ok(r.volume.Stop(t.Context()))
		if took := time.Since(began); took > time.Second {
			t.Errorf("it took %v", took)
		}
		r.lists()
		r.ok(r.volume.Unmount())
		r.mount()
		r.begin("key")
		r.lists("a")
		r.ok(r.volume.Unmount())
	})
}

// Somebody who cannot wait for a large file ends the context of Stop.
func TestStopNow(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 100_000 * MB})
		r.begin("key")
		r.write("small", 100*MB)
		r.marked()
		r.write("large", 85_000*MB)
		r.marked()
		r.write("more", 14_200*MB) // there is room for it when small has left, and then the tape gets large
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		began := time.Now()
		r.ok(r.volume.Stop(ctx))
		if took := time.Since(began); took > 40*time.Second {
			t.Errorf("it took %v", took)
		}
		r.lists("small")
		r.want("small")
		r.ok(r.volume.Unmount())
		r.mount()
		r.begin("key")
		r.want("small", "large")
		r.ok(r.volume.Unmount())
	})
}

// Leave lets a running tape go on up to the last mark.
func TestLeave(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		r.begin("key")
		for i := range 9 {
			r.write(fmt.Sprint(i), 1000*MB)
		}
		r.marked()
		r.write("not marked", 1500*MB) // the spool is full, so the tape runs
		r.ok(r.volume.Leave())
		r.ok(r.volume.Unmount())
		r.ok(r.volume.Leave())
		_, err := r.volume.List(t.Context())
		r.is(err, tape.ErrUnmounted)
		_, err = r.drive.Mount(t.Context(), tape.ReadWrite)
		r.is(err, tape.ErrBusy)
		select {
		case <-r.volume.Done():
			t.Error("Done before the tape has the files")
		default:
		}
		<-r.volume.Done()
		if s := r.volume.Spool(); s.Safe != 1 || s.Writing {
			t.Errorf("%+v", s)
		}
		r.want("0", "1", "2", "3", "4", "5", "6", "7", "8")
		r.mount()
		r.ok(r.volume.Unmount())
	})
}

// After Leave, Stop ends that early, and waits until the tape is free.
func TestStopAfterLeave(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		r.begin("key")
		for i := range 10 {
			r.write(fmt.Sprint(i), 990*MB)
		}
		r.write("last", 200*MB)
		r.marked()
		r.ok(r.volume.Leave())
		time.Sleep(20 * time.Second)
		began := time.Now()
		r.ok(r.volume.Stop(t.Context()))
		if took := time.Since(began); took > 2*time.Minute {
			t.Errorf("it took %v", took)
		}
		r.mount()
		if on := r.listed(); len(on) == 0 || len(on) > 8 {
			t.Errorf("the tape has %q", on)
		}
		r.begin("key")
		if on := r.listed(); len(on) != 11 {
			t.Errorf("after Begin, the tape has %q", on)
		}
		r.ok(r.volume.Unmount())
	})
}

// If the tape does not run, Leave does not start it, and the files wait for Begin.
func TestLeaveBeforeTheTapeStarts(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		r.begin("key")
		r.write("a", 100*MB)
		r.marked()
		r.ok(r.volume.Leave())
		r.ok(r.volume.Stop(t.Context()))
		r.want()
		r.mount()
		r.begin("key")
		r.want("a")
		r.ok(r.volume.Unmount())
	})
}

// Nobody unmounts. in fails if a goroutine is left, whether the tape runs or not.
func TestNobodyUnmounts(t *testing.T) {
	t.Parallel()
	for _, files := range []int{1, 15} {
		in(t, func(t *testing.T) {
			r := newRig(t, Options{Size: 10_000 * MB})
			r.many(files, 1000*MB)
			time.Sleep(time.Hour)
		})
	}
}

// The disk of the spool fails. The tape has an index of what it has, and the caller learns why.
func TestDiskFails(t *testing.T) {
	t.Parallel()
	broken := errors.New("input/output error")
	only := func(op string, err error) func(string, string) error {
		return func(got, name string) error {
			if got == op && name != journalName {
				return err
			}
			return nil
		}
	}
	for _, tt := range []struct {
		name string
		do   func(r *rig)
		says string
	}{
		{"it cannot be written", func(r *rig) { r.disk.failing(only("write", broken)) }, "input/output error"},
		{"it cannot be read", func(r *rig) { r.disk.failing(only("read", broken)) }, "input/output error"},
		{"it is gone", func(r *rig) { r.disk.failing(only("create", fs.ErrNotExist)) }, "is its disk still mounted?"},
		{"it returns other bytes", func(r *rig) {
			r.disk.mu.Lock()
			defer r.disk.mu.Unlock()
			for _, content := range r.disk.files {
				content[len(content)/2] ^= 4
			}
		}, "something else than what was written"},
		{"it hangs when it is written", func(r *rig) {
			hang := make(chan struct{})
			r.Cleanup(func() { close(hang) })
			r.disk.failing(func(op, name string) error {
				if op == "write" && name != journalName {
					<-hang
				}
				return nil
			})
		}, "does not answer"},
		{"it hangs when it is read", func(r *rig) {
			hang := make(chan struct{})
			r.Cleanup(func() { close(hang) })
			r.disk.failing(func(op, _ string) error {
				if op == "read" {
					<-hang
				}
				return nil
			})
		}, "does not answer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := fast(t, Options{Size: 100_000})
				r.begin("key")
				r.write("on the tape", 1000)
				r.ok(r.volume.Sync())
				safe := r.marked()
				r.write("waits", 2000)
				r.marked()
				tt.do(r)
				err := put(t.Context(), r.volume, "more", make([]byte, 300_000))
				r.is(err, tape.ErrDriveGone)
				if err == nil || !strings.Contains(err.Error(), tt.says) {
					t.Errorf("%v, want %q in it", err, tt.says)
				}
				synctest.Wait()
				if s := r.volume.Spool(); s.Safe < safe || s.Writing || s.Waiting != 0 {
					t.Errorf("%+v", s)
				}
				r.is(r.volume.Sync(), tape.ErrDriveGone)
				_, err = r.volume.Create(t.Context(), "again", time.Time{})
				r.is(err, tape.ErrDriveGone)
				began := time.Now()
				r.is(r.volume.Unmount(), tape.ErrDriveGone)
				if took := time.Since(began); took > 5*time.Minute {
					t.Errorf("Unmount took %v", took)
				}
				// The tape is fine, and has whole files only.
				r.disk.failing(nil)
				files, err := r.tape.Files()
				r.ok(err)
				if len(files) == 0 || files[0].Path != "on the tape" {
					t.Errorf("the tape has %+v", files)
				}
				r.next()
				r.ok(r.volume.Unmount())
			})
		})
	}
}

// Another program needs the room on the disk.
func TestDiskGetsFull(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 100_000})
		r.disk.size = 100_000
		for i := range 5 {
			r.write(fmt.Sprint(i), 10_000)
		}
		r.disk.set(func() { r.disk.other = 49_000 }) // almost all that was free
		r.write("with less room", 15_000)
		if s := r.volume.Spool(); s.Room > 51_000 {
			t.Errorf("%+v, with room for 51,000", s)
		}
		r.write("larger than that", 90_000)
		r.disk.set(func() { r.disk.other = 0 })
		r.write("with more room", 80_000)
		if s := r.volume.Spool(); s.Room < 90_000 {
			t.Errorf("%+v, with room for 100,000", s)
		}

		// It says that there is room, and has none, as with a limit for a user.
		r.disk.failing(func(op, name string) error {
			if op == "write" && name != journalName && len(r.onDisk()) > 1 {
				return syscall.ENOSPC
			}
			return nil
		})
		r.write("after some waiting", 5000)
		r.disk.failing(nil)

		r.ok(r.volume.Sync())
		r.disk.set(func() { r.disk.other = 100_000 })
		err := put(t.Context(), r.volume, "without room", make([]byte, 5000))
		r.is(err, tape.ErrDriveGone)
		if err == nil || !strings.Contains(err.Error(), "other programs") {
			t.Errorf("%v, want it to say why", err)
		}
		r.is(r.volume.Unmount(), tape.ErrDriveGone)
		r.want("0", "1", "2", "3", "4", "with less room", "larger than that", "with more room", "after some waiting")
	})
}

// Without its journal, the spool does its work, and only nothing comes back after a crash.
func TestJournalFails(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		var log strings.Builder
		r := fast(t, Options{Log: slog.New(slog.NewTextHandler(&log, nil))})
		r.begin("key")
		r.write("a", 100)
		r.ok(r.volume.Sync())
		r.marked()
		r.disk.failing(func(op, name string) error {
			if op == "write" && name == journalName {
				return syscall.EIO
			}
			return nil
		})
		r.write("b", 100)
		r.write("c", 100)
		r.marked()
		if n := strings.Count(log.String(), "journal"); n != 1 {
			t.Errorf("the log has it %d times: %s", n, log.String())
		}
		r.crash()
		r.disk.failing(nil)
		r.begin("key")
		r.want("a")
		r.ok(r.volume.Unmount())
	})
}

// A folder that cannot be used: the volume works without a spool, and the log says why.
func TestNoSpool(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		dir  func(t *testing.T) string
		o    Options
		says string
	}{
		{"the folder is missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") }, Options{}, "no such file"},
		{"it is a file", func(t *testing.T) string {
			name := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(name, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return name
		}, Options{}, "not a directory"},
		{"it cannot be written", func(t *testing.T) string {
			if os.Geteuid() == 0 {
				t.Skip("root can write to every folder")
			}
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			return dir
		}, Options{}, "permission denied"},
		{"it has too little room", func(t *testing.T) string { return t.TempDir() }, Options{Reserve: 1 << 60}, "room for 0 MB"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := fast(t, Options{})
				r.ok(r.volume.Unmount())
				var log lockedBuilder
				tt.o.Dir, tt.o.Log = tt.dir(t), slog.New(slog.NewTextHandler(&log, nil))
				d := New(r.real, tt.o)
				if _, err := d.Room(); err == nil || !strings.Contains(err.Error(), tt.says) {
					t.Errorf("Room: %v, want %q in it", err, tt.says)
				}
				v, err := d.Mount(t.Context(), tape.ReadWrite)
				r.ok(err)
				if _, spooled := tape.As[tape.Spooled](v); spooled {
					t.Error("it has a spool")
				}
				if !strings.Contains(log.String(), tt.says) {
					t.Errorf("the log has %q", log.String())
				}
				r.ok(put(t.Context(), v, "a", content("a", 100)))
				r.ok(v.Unmount())
				r.want("a")
			})
		})
	}
}

type lockedBuilder struct {
	mu sync.Mutex
	strings.Builder
}

func (b *lockedBuilder) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Builder.Write(p)
}

// Room counts what an earlier mount has left, because that is used again, or goes.
func TestRoom(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{Size: 100_000})
		r.disk.size = 80_001
		r.begin("key")
		r.write("a", 50_000)
		r.marked()
		room, err := r.drive.Room()
		r.ok(err)
		if room != 80_000 {
			t.Errorf("room for %d bytes", room)
		}
		r.crash()
		if s := r.volume.Spool(); s.Room != 80_000 {
			t.Errorf("%+v", s)
		}
		r.begin("key")
		r.lists("a")
		r.ok(r.volume.Unmount())
	})
}

// Other programs always find some room on the disk.
func TestReserve(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := rigOn(t, Options{Size: 100_000, Reserve: 40_000}, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 150e6)
		r.disk.set(func() { r.disk.size = 90_000 })
		for i := range 10 {
			r.write(fmt.Sprint(i), 13_000)
		}
		r.write("large", 200_000)
		r.ok(r.volume.Unmount())
		if r.disk.most > 50_000 || r.disk.most < 40_000 {
			t.Errorf("the spool had %d bytes, want up to 50,000", r.disk.most)
		}
	})
}

// Spool answers at any time.
func TestSpoolState(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		w, err := r.volume.Create(t.Context(), "a", time.Time{})
		r.ok(err)
		_, err = w.Write(content("a", 1000*MB))
		r.ok(err)
		if s := r.volume.Spool(); s.Waiting != 0 || s.Writing {
			t.Errorf("%+v while a file is open", s)
		}
		r.ok(w.Close())
		if s := r.volume.Spool(); s.Waiting != 1000*MB || s.Writing {
			t.Errorf("%+v after a file", s)
		}
		done := make(chan error)
		go func() { done <- r.volume.Sync() }()
		time.Sleep(4 * time.Second)
		if s := r.volume.Spool(); s.Waiting < 300*MB || s.Waiting > 700*MB || !s.Writing {
			t.Errorf("%+v after 4 of 7 seconds", s)
		}
		time.Sleep(10 * time.Second)
		if s := r.volume.Spool(); s.Waiting != 0 || !s.Writing {
			t.Errorf("%+v during the sync", s)
		}
		r.ok(<-done)
		if s := r.volume.Spool(); s.Writing {
			t.Errorf("%+v after the sync", s)
		}
		r.ok(r.volume.Unmount())
	})
}

// Left counts what no index on the tape has, whichever job it is from, and nothing else.
func TestLeft(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		left := func(want int64) {
			t.Helper()
			if got, err := r.drive.Left(); got != want || err != nil {
				t.Errorf("%d, %v, want %d", got, err, want)
			}
		}
		left(0) // no journal yet
		r.ok(r.volume.Begin(t.Context(), "key", tape.SpoolOptions{Everything: true, Total: 1e9}))
		r.write("on the tape", 7*MB)
		r.ok(r.volume.Sync())
		r.write("a", 3*MB)
		r.write("empty", 0)
		r.marked()
		r.write("after the mark", 2*MB) // the next job may not want it, and nobody knows that here
		r.ok(r.volume.Leave())
		<-r.volume.Done()
		left(5*MB + 1)
		r.start() // another process
		left(5*MB + 1)
		r.mount()
		r.begin("key")
		r.ok(r.volume.Unmount())
		left(0)

		r.disk.failing(func(op, _ string) error { return syscall.EIO })
		if _, err := r.drive.Left(); !errors.Is(err, syscall.EIO) {
			t.Errorf("%v", err)
		}
		r.disk.failing(func(op, _ string) error { return fs.ErrNotExist })
		left(0) // the disk is not there, so the drive works without a spool
	})
}

// The disk does not answer while the journal gets a line, and the next line is lost without being tried:
// that a file is removed. Later there is another one with its name. The old one must not pass for it, so
// nothing may be used of a journal with such a gap.
func TestALineOfTheJournalIsLost(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := fast(t, Options{})
		r.begin("key")
		r.write("x", 1000)
		r.marked()
		r.ok(r.volume.Sync())

		once := false
		r.disk.failing(func(op, name string) error {
			if op == "write" && name == journalName && !once {
				once = true
				time.Sleep(3 * stallAfter)
			}
			return nil
		})
		r.write("y", 1000)
		r.ok(r.volume.Remove("x"))
		time.Sleep(3 * stallAfter)

		r.write("x", 2000)
		r.write("z", 1000)
		r.marked()
		r.crash()
		r.begin("key")
		r.lists("x", "y") // the old one, from the last index, and nothing that came after it
		if f, err := r.volume.Stat("x"); err != nil || f.Size != 1000 {
			t.Errorf("%+v, %v", f, err)
		}
		r.write("x2", 1000) // the next journal is a new one
		r.marked()
		r.crash()
		r.begin("key")
		r.lists("x", "y", "x2")
		r.ok(r.volume.Unmount())
	})
}
