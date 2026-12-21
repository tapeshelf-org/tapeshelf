package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// pass lets time go by for a helper. It panics outside of the fake clock, so nobody can wait with it
// in real time.
func pass(d time.Duration) {
	synctest.Wait()
	time.Sleep(d)
}

// in runs a test on the fake clock, which fails if a goroutine is left.
func in(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, f)
}

// content is what a file has in a test.
func bytesOf(name string, size int) []byte {
	var seed [32]byte
	copy(seed[:], name)
	p := make([]byte, size)
	rand.NewChaCha8(seed).Read(p)
	return p
}

// counted counts what reaches the drive.
type counted struct {
	tape.Drive
	mu    sync.Mutex
	calls map[string]int
}

func (d *counted) count(what string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls[what]++
}

func (d *counted) times(what string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[what]
}

func (d *counted) Format(ctx context.Context, o tape.FormatOptions) error {
	d.count("format")
	return d.Drive.Format(ctx, o)
}

func (d *counted) Erase(ctx context.Context, cartridge string) error {
	d.count("erase")
	return d.Drive.Erase(ctx, cartridge)
}

func (d *counted) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	d.count("mount")
	v, err := d.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return countedVolume{v, d}, nil
}

type countedVolume struct {
	tape.Volume
	d *counted
}

func (v countedVolume) Create(ctx context.Context, path string, at time.Time) (tape.FileWriter, error) {
	v.d.count("create " + path)
	return v.Volume.Create(ctx, path, at)
}

func (v countedVolume) Unwrap() tape.Volume { return v.Volume }

// story is a job with everything in it. It returns the files that count as written.
func story(ctx context.Context, d tape.Drive) (formatted bool, safe []string, err error) {
	if err := d.Load(ctx); err != nil {
		return false, nil, err
	}
	if err := d.Format(ctx, names); err != nil {
		return false, nil, err
	}
	v, err := d.Mount(ctx, tape.ReadWrite)
	if err != nil {
		return true, nil, err
	}
	spooled, _ := tape.As[tape.Spooled](v)
	if spooled != nil {
		if err := spooled.Begin(ctx, "key", tape.SpoolOptions{}); err != nil {
			return true, nil, err
		}
	}
	var closed []string
	for i, size := range []int{10, 0, 300, 2_000, 100, 200} {
		name := fmt.Sprintf("folder/%d", i)
		if err := put(ctx, v, name, bytesOf(name, size)); err != nil {
			return true, safe, err
		}
		closed = append(closed, name)
		switch {
		case i == 2 && spooled != nil:
			if _, err := spooled.Mark(); err != nil {
				return true, safe, err
			}
		case i == 3:
			if err := v.Sync(); err != nil {
				return true, safe, err
			}
			safe = closed[:len(closed):len(closed)]
		}
		if spooled != nil && spooled.Spool().Safe > 0 && len(safe) < 3 {
			safe = closed[:3:3]
		}
	}
	if err := v.Rename("folder/4", "folder/new"); err != nil {
		return true, safe, err
	}
	if err := v.Unmount(); err != nil {
		return true, safe, err
	}
	return true, append(closed[:4:4], "folder/5"), nil
}

// The connection breaks at any byte, in both directions. Then every file that counts as written is on
// the tape, no file is there in part, nothing was sent twice, and the drive comes back.
func TestBreakAnywhere(t *testing.T) {
	t.Parallel()
	const breaks = 40
	for _, tt := range []struct {
		name  string
		spool int64
		which func(*line) *pipe
	}{
		{"to the agent", 0, func(l *line) *pipe { return l.up }},
		{"to the main program", 0, func(l *line) *pipe { return l.down }},
		{"to the agent with a spool", 3e6, func(l *line) *pipe { return l.up }},
		{"to the main program with a spool", 3e6, func(l *line) *pipe { return l.down }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var total int64
			outcomes := map[string]int{}
			for i := range breaks + 1 {
				in(t, func(t *testing.T) {
					l := newLine()
					if i > 0 {
						tt.which(l).cutAt = max(1, total*int64(i)/(breaks+1))
					}
					d := &counted{calls: map[string]int{}}
					r := newRig(t, usual, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 0, func(real tape.Drive) tape.Drive {
						d.Drive = real
						if tt.spool > 0 {
							d.Drive = withSpool(t, tt.spool)(real)
						}
						return d
					})
					var formatted bool
					var safe []string
					agent, main := l.way(t)
					ended := make(chan error, 1)
					go func() { ended <- r.agent.Serve(agent) }()
					c, err := connect(t.Context(), main, r.log, r.timing)
					var first tape.Drive
					if err == nil {
						c.mu.Lock()
						for _, d := range c.drives { // also if the connection has ended already
							first = d
						}
						c.mu.Unlock()
						formatted, safe, err = story(t.Context(), first)
					}
					if i == 0 {
						r.ok(err)
						total = tt.which(l).total()
						c.Close()
						<-ended
						return
					}
					if err == nil {
						outcomes["nothing"]++ // the break came after the last answer
					} else {
						outcomes[fmt.Sprint(formatted, len(safe))]++
					}
					if err != nil && (!errors.Is(err, tape.ErrDriveGone) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
						t.Errorf("break %d: %v, want only ErrDriveGone", i, err)
					}
					if c != nil {
						c.Close()
						if _, err := first.Status(t.Context()); !errors.Is(err, tape.ErrDriveGone) {
							t.Errorf("Status after the break: %v", err)
						}
					}
					<-ended

					r.connect(newLine().way)
					for r.conn.Offers()[0].Drive == nil {
						time.Sleep(time.Second)
					}
					r.checkAfterBreak(d, formatted, safe)
				})
			}
			t.Log(outcomes)
			if len(outcomes) < 3 {
				t.Errorf("the breaks are all in the same place: %v", outcomes)
			}
		})
	}
}

func (r *rig) checkAfterBreak(d *counted, formatted bool, safe []string) {
	r.Helper()
	drive := r.drive()
	r.ok(drive.Load(r.Context()))
	status, err := drive.Status(r.Context())
	r.ok(err)
	if formatted && status.Tape.Content != tape.ContentVolume || status.Tape.Content == tape.ContentOther {
		r.Errorf("the tape is %s", status.Tape.Content)
	}
	d.mu.Lock()
	for what, n := range d.calls {
		if n > 1 {
			r.Errorf("%s has reached the drive %d times", what, n)
		}
	}
	d.mu.Unlock()
	if status.Tape.Content == tape.ContentBlank {
		return
	}
	v := r.mount()
	files, err := v.List(r.Context())
	r.ok(err)
	there := map[string]bool{}
	for _, f := range files {
		there[f.Path] = true
		in, err := v.Open(r.Context(), f.Path, 0, tape.ToEnd)
		r.ok(err)
		got, err := io.ReadAll(in)
		r.ok(err)
		r.ok(in.Close())
		name := f.Path
		size := map[string]int{"folder/0": 10, "folder/1": 0, "folder/2": 300, "folder/3": 2000, "folder/4": 100, "folder/5": 200}
		if name == "folder/new" {
			name = "folder/4"
		}
		if !bytes.Equal(got, bytesOf(name, size[name])) {
			r.Errorf("%s has %d bytes that are not its own", f.Path, len(got))
		}
	}
	for _, name := range safe {
		if !there[name] {
			r.Errorf("%s counts as written and is not on the tape, which has %v", name, there)
		}
	}
	r.ok(v.Unmount())
}

// A computer that sleeps or hangs is noticed on both sides within 30 seconds, and until then a
// question with a limit of its own ends in time.
func TestHang(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		l := newLine()
		r.connect(l.way)
		r.ready()
		v := r.mount()
		r.ok(put(t.Context(), v, "a", []byte("a")))
		time.Sleep(5 * time.Hour) // nobody says anything, and the pings keep it
		r.ok(v.Sync())
		w, err := v.Create(t.Context(), "b", time.Time{})
		r.ok(err)

		l.hold(true)
		start := time.Now()
		short, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		_, err = r.drive().Status(short)
		r.is(err, context.DeadlineExceeded)
		if d := time.Since(start); d != 5*time.Second {
			t.Errorf("Status has returned after %v", d)
		}
		for err = nil; err == nil; {
			_, err = w.Write(make([]byte, 64<<10))
		}
		r.is(err, tape.ErrDriveGone)
		r.is(w.Close(), tape.ErrDriveGone)
		r.is(<-r.ends, errSilent)
		if d := time.Since(start); d > 31*time.Second {
			t.Errorf("noticed after %v", d)
		}
		for name, call := range map[string]func() error{
			"List": func() error { _, err := v.List(t.Context()); return err }, "Usage": func() error { _, err := v.Usage(); return err },
			"Stat": func() error { _, err := v.Stat("a"); return err }, "Sync": v.Sync, "Remove": func() error { return v.Remove("a") },
			"Create": func() error { _, err := v.Create(t.Context(), "c", time.Time{}); return err }, "Unmount": v.Unmount,
			"Open":   func() error { _, err := v.Open(t.Context(), "a", 0, tape.ToEnd); return err },
			"Digest": func() error { return r.digester(v).Digest(t.Context(), files("a"), nil, nil) },
		} {
			if err := call(); !errors.Is(err, tape.ErrDriveGone) && !errors.Is(err, tape.ErrUnmounted) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(r.conn.Offers()) != 0 {
			t.Error("a lost connection still offers drives")
		}
		<-r.conn.Done()
		r.is(r.conn.Err(), tape.ErrDriveGone)
		// net/http says only that the connection is lost. The user reads why.
		if !r.conn.Silent() || !strings.Contains(r.conn.Err().Error(), errSilent.Error()) {
			t.Errorf("the end is not silent: %v", r.conn.Err())
		}
	})
}

// When a ping has no answer, net/http ends every call with an error of its own, and closes the
// connection only after that. The user reads that the other side does not answer, however long the
// closing takes.
func TestSilentWhicheverComesFirst(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		tm := usual
		tm.closing = time.Second
		r := newRig(t, tm, fake.DriveOptions{}, 0, nil)
		l := newLine()
		r.connect(l.way)
		l.hold(true) // the call /drives waits
		<-r.conn.Done()
		if !r.conn.Silent() || !strings.Contains(r.conn.Err().Error(), errSilent.Error()) {
			t.Errorf("the end is not silent: %v", r.conn.Err())
		}
		time.Sleep(tm.closing) // until net/http has closed it, also when the test fails
	})
}

// A frame that breaks the rules of HTTP/2 makes net/http close the connection as well. The other side
// has said something, so the end is not silent, and the user reads what was wrong.
func TestABrokenFrameIsNoSilence(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		l := newLine()
		r.connect(l.way)
		synctest.Wait() // between two frames
		time.Sleep(time.Second)
		// The header of a frame that is larger than the main program reads.
		l.down.set(func(p *pipe) { p.data = append(p.data, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0) })
		<-r.conn.Done()
		if r.conn.Silent() || strings.Contains(r.conn.Err().Error(), errSilent.Error()) {
			t.Errorf("the end is silent: %v", r.conn.Err())
		}
	})
}

// Closing a connection ends a Read that waits, with an error that says nothing. It must not take the
// place of the reason.
func TestReasonOfTheEnd(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		first func(*session)
		want  error
	}{
		"closed by net/http":  {func(*session) {}, errSilent},
		"closed for a reason": {func(s *session) { s.note(errDamaged) }, errDamaged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := &session{over: make(chan struct{})}
			read := make(chan struct{})
			inner, other := net.Pipe()
			defer other.Close()
			s.conn = watchedConn{lateClose{inner, read}, s.note, func() { close(s.over) }}
			go func() {
				defer close(read)
				if _, err := s.conn.Read(make([]byte, 1)); err == nil {
					t.Error("something has arrived")
				}
			}()
			tt.first(s)
			s.conn.Close()
			<-s.over
			if err := s.why(); !errors.Is(err, tt.want) {
				t.Errorf("%v, want %v", err, tt.want)
			}
		})
	}
	t.Run("a Write that fails", func(t *testing.T) {
		t.Parallel()
		s := &session{over: make(chan struct{})}
		inner, other := net.Pipe()
		other.Close()
		s.conn = watchedConn{inner, s.note, func() { close(s.over) }}
		_, err := s.conn.Write([]byte("a"))
		s.conn.Close()
		if err == nil || s.why() != err {
			t.Errorf("%v, want %v", s.why(), err)
		}
	})
}

// lateClose returns from Close after a Read has returned because of it.
type lateClose struct {
	net.Conn
	read chan struct{}
}

func (c lateClose) Close() error {
	err := c.Conn.Close()
	<-c.read
	return err
}

// A call that comes just after the end hears from net/http only that the connection is not usable.
// The user reads why it has ended, whichever call notices it first.
func TestReasonForTheMainProgram(t *testing.T) {
	t.Parallel()
	for range 20 {
		in(t, func(t *testing.T) {
			r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
			l := newLine()
			c := r.connect(l.way)
			c.mu.Lock() // the call /drives hears the reason, and cannot say it yet
			l.cut()
			for c.http.Err() == nil {
				runtime.Gosched()
			}
			req, err := http.NewRequest(http.MethodPost, "http://agent/ping", nil)
			r.ok(err)
			_, late := c.http.RoundTrip(req)
			c.mu.Unlock()
			if err := c.lost(late); !errors.Is(err, tape.ErrDriveGone) || !strings.Contains(err.Error(), errBroken.Error()) {
				t.Errorf("%v, want %v", err, errBroken)
			}
		})
	}
}

// A connection of 200 kB/s is no reason to give up.
func TestSlowConnection(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 20e6, nil)
		l := newLine()
		l.each(func(p *pipe) { p.rate = 200e3 })
		r.connect(l.way)
		r.ready()
		v := r.mount()
		want := bytesOf("slow", 8e6)
		written := make(chan error, 1)
		start := time.Now()
		go func() { written <- put(t.Context(), v, "slow", want) }()
		time.Sleep(5 * time.Second)
		asked := time.Now()
		if _, err := r.drive().Status(t.Context()); err != nil || time.Since(asked) > 20*time.Second {
			t.Errorf("Status beside a file: %v after %v", err, time.Since(asked))
		}
		r.ok(<-written)
		if d := time.Since(start); d < 39*time.Second || d > 50*time.Second {
			t.Errorf("8 MB at 200 kB/s have taken %v", d)
		}
		in, err := v.Open(t.Context(), "slow", 0, tape.ToEnd)
		r.ok(err)
		got, err := io.ReadAll(in)
		r.ok(err)
		r.ok(in.Close())
		if !bytes.Equal(got, want) {
			t.Error("it has other content")
		}
		r.ok(v.Unmount())
	})
}

// The end of a slow connection does not wait for what is still on the way.
func TestCloseOnASlowConnection(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 20e6, nil)
		l := newLine()
		l.each(func(p *pipe) { p.rate = 200e3 })
		r.connect(l.way)
		r.ready()
		v := r.mount()
		written := make(chan error, 1)
		go func() { written <- put(t.Context(), v, "slow", make([]byte, 8e6)) }()
		time.Sleep(5 * time.Second)
		start := time.Now()
		r.conn.Close()
		r.is(<-written, tape.ErrDriveGone)
		r.agent.Shutdown(t.Context())
		synctest.Wait()
		if r.conn.Silent() {
			t.Error("a connection that was closed counts as silent")
		}
		if d := time.Since(start); d > 0 {
			t.Errorf("it has taken %v", d)
		}
	})
}

// eraseRig has a tape with a volume and a drive that takes as long as a real one.
func eraseRig(t *testing.T) (*rig, *counted, *line) {
	d := &counted{calls: map[string]int{}}
	r := newRig(t, usual, fake.DriveOptions{}, 0, func(real tape.Drive) tape.Drive { d.Drive = real; return d })
	l := newLine()
	r.ready()
	r.connect(l.way)
	return r, d, l
}

func (r *rig) cartridge() string {
	r.Helper()
	s, err := r.real.Status(r.Context())
	r.ok(err)
	return s.Tape.Cartridge
}

func (r *rig) content() tape.Content {
	r.Helper()
	s, err := r.real.Status(r.Context())
	r.ok(err)
	if s.Tape == nil {
		return tape.ContentUnknown
	}
	return s.Tape.Content
}

// An Erase or a Format that arrives late, or that nobody wants any more, changes nothing.
func TestLateErase(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func(*rig, *line) error{
		// The network stands still for less time than the pings need to notice it.
		"the word to begin comes after 12 seconds": func(r *rig, l *line) error {
			l.down.set(func(p *pipe) { p.held = true }) // the agent is ready, and nobody hears it
			time.AfterFunc(12*time.Second, func() { l.down.set(func(p *pipe) { p.held = false }) })
			return r.drive().Erase(r.Context(), r.cartridge())
		},
		// Sleep does not move the clock that counts the ten seconds.
		"the computer was asleep for an hour": func(r *rig, _ *line) error {
			asked := 0
			r.agent.wall = func() time.Time {
				asked++
				return time.Now().Add(time.Duration(asked) * time.Hour)
			}
			return r.drive().Erase(r.Context(), r.cartridge())
		},
		"somebody has set the clock back": func(r *rig, _ *line) error {
			asked := 0
			r.agent.wall = func() time.Time {
				asked++
				return time.Now().Add(time.Duration(asked) * -time.Hour)
			}
			return r.drive().Erase(r.Context(), r.cartridge())
		},
		"the connection breaks before the word": func(r *rig, l *line) error {
			time.AfterFunc(time.Second, l.cut)
			l.down.set(func(p *pipe) { p.held = true })
			return r.drive().Erase(r.Context(), r.cartridge())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r, d, l := eraseRig(t)
				r.is(f(r, l), tape.ErrDriveGone)
				time.Sleep(time.Hour)
				if d.times("erase") != 0 || r.content() != tape.ContentVolume {
					t.Errorf("%d calls have reached the drive, and the tape is %s", d.times("erase"), r.content())
				}
			})
		})
	}

	// The job was cancelled while the computer slept, and somebody wants the tape now.
	t.Run("given up meanwhile", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, d, l := eraseRig(t)
			l.hold(true)
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			time.AfterFunc(5*time.Second, func() { l.hold(false) })
			r.is(r.drive().Erase(ctx, r.cartridge()), context.DeadlineExceeded)
			time.Sleep(time.Hour)
			if d.times("erase") != 0 || r.content() != tape.ContentVolume {
				t.Errorf("%d calls have reached the drive, and the tape is %s", d.times("erase"), r.content())
			}
		})
	})
}

// The word to begin could overtake the one that gives up, so the main program does not say it when
// the Agent is ready too late.
func TestNoWordAfterGivingUp(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		agent, main := newLine().way(t)
		givenUp := make(chan struct{})
		var words atomic.Int32
		s := &session{over: make(chan struct{})}
		s.conn = watchedConn{agent, s.note, sync.OnceFunc(func() { close(s.over) })}
		server := &http.Server{Protocols: protocols(), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(callHeader, "1")
			switch r.URL.Path {
			case "/drives":
				say(w, change, driveList{Drives: []listedDrive{{Number: 1, Info: tape.DriveInfo{Serial: "HU1"}}}})
				<-r.Context().Done()
			case "/drives/1/erase":
				w.WriteHeader(http.StatusOK)
				_ = http.NewResponseController(w).Flush()
				<-givenUp
				say(w, reply, replyFrame{Ready: true})
				time.Sleep(time.Second)
				say(w, reply, replyFrame{End: true, Error: encodeError(context.Canceled)})
			case "/calls/1/cancel":
				close(givenUp)
			case "/calls/1/go":
				words.Add(1)
			}
		})}
		go func() { _ = server.Serve(&once{s: s}) }()
		c, err := Connect(t.Context(), main, quiet)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if err := c.Offers()[0].Drive.Erase(ctx, "x"); !errors.Is(err, context.DeadlineExceeded) || words.Load() != 0 {
			t.Errorf("%v, and the word to begin came %d times", err, words.Load())
		}
	})
}

// After the word to begin, an Erase ends as the main program wants it, or is finished if that is gone.
func TestEraseThatHasBegun(t *testing.T) {
	t.Parallel()
	begun := func(r *rig, d *counted, ctx context.Context) chan error {
		ended := make(chan error, 1)
		drive, cartridge := r.drive(), r.cartridge()
		go func() { ended <- drive.Erase(ctx, cartridge) }()
		pass(time.Second)
		if d.times("erase") != 1 {
			r.Fatal("the drive has not begun")
		}
		return ended
	}
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, d, _ := eraseRig(t)
			ctx, cancel := context.WithCancel(t.Context())
			ended := begun(r, d, ctx)
			cancel()
			r.is(<-ended, context.Canceled)
			if r.content() != tape.ContentOther {
				t.Errorf("the tape is %s", r.content())
			}
			// The answer has come after the end, so the drive is free.
			r.ok(r.drive().Erase(t.Context(), r.cartridge()))
		})
	})
	t.Run("the connection breaks", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			r, d, l := eraseRig(t)
			ended := begun(r, d, t.Context())
			l.cut()
			r.is(<-ended, tape.ErrDriveGone)
			old := r.agent.offered[0].number

			r.connect(newLine().way) // the drive is there, and cannot be used yet
			o := r.conn.Offers()
			if len(o) != 1 || o[0].Work != Erasing || o[0].Drive != nil || o[0].Info.Serial != "HU1" {
				t.Fatalf("%+v", o)
			}
			// Whoever asks in spite of that does not disturb it.
			forced := &drive{c: r.conn, number: old}
			r.is(forced.Eject(), tape.ErrBusy)
			_, err := forced.Mount(t.Context(), tape.ReadOnly)
			r.is(err, tape.ErrBusy)
			for r.conn.Offers()[0].Drive == nil {
				time.Sleep(time.Second)
			}
			if d.times("erase") != 1 || r.content() != tape.ContentBlank {
				t.Errorf("%d times, and the tape is %s", d.times("erase"), r.content())
			}
			r.ok(r.drive().Format(t.Context(), names))
		})
	})
}

// A second connection takes the place of the first one.
func TestNextConnection(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		r.connect(newLine().way)
		r.ready()
		first, v, ends := r.conn, r.mount(), r.ends
		r.connect(newLine().way)
		<-first.Done()
		if err := <-ends; err == nil {
			t.Error("the first one has ended without a reason")
		}
		r.is(v.Sync(), tape.ErrDriveGone)
		for r.conn.Offers()[0].Drive == nil {
			time.Sleep(time.Second)
		}
		r.ok(r.mount().Unmount())
		r.ok(r.conn.Ping(t.Context()))
	})
}

// What does not speak the protocol, or stops in the middle of it, ends the connection on the other
// side and keeps nobody waiting.
func TestOtherSideIsSomethingElse(t *testing.T) {
	t.Parallel()
	for name, talk := range map[string]func(io.ReadWriteCloser){
		"silent": func(io.ReadWriteCloser) {},
		"HTTP/1.1": func(c io.ReadWriteCloser) {
			_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n")
		},
		"closed": func(c io.ReadWriteCloser) { c.Close() },
	} {
		t.Run("for the main program: "+name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				agent, main := newLine().way(t)
				talk(agent.(io.ReadWriteCloser))
				start := time.Now()
				if _, err := Connect(t.Context(), main, quiet); !errors.Is(err, tape.ErrDriveGone) {
					t.Error(err)
				}
				if d := time.Since(start); d > 31*time.Second {
					t.Errorf("after %v", d)
				}
			})
		})
		t.Run("for the agent: "+name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				agent, main := newLine().way(t)
				talk(main.(io.ReadWriteCloser))
				start := time.Now()
				a := NewAgent(AgentOptions{Log: quiet, Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil }})
				if err := a.Serve(agent); err == nil {
					t.Error("it has ended without a reason")
				}
				if d := time.Since(start); d > 31*time.Second {
					t.Errorf("after %v", d)
				}
			})
		})
	}
	t.Run("an agent that answers pings and never says its drives", func(t *testing.T) {
		t.Parallel()
		in(t, func(t *testing.T) {
			agent, main := newLine().way(t)
			a := NewAgent(AgentOptions{Log: quiet, Drives: func(ctx context.Context) ([]tape.Drive, error) { <-ctx.Done(); return nil, ctx.Err() }})
			go func() { _ = a.Serve(agent) }()
			if _, err := Connect(t.Context(), main, quiet); !errors.Is(err, tape.ErrDriveGone) {
				t.Error(err)
			}
		})
	})
}

// say sends a frame as an Agent does.
func say(w http.ResponseWriter, kind byte, value any) {
	frame, _ := message(kind, value)
	_, _ = w.Write(frame)
	_ = http.NewResponseController(w).Flush()
}

// The program behind the connection does not believe everything.
func TestAnswersThatCannotBe(t *testing.T) {
	t.Parallel()
	listed := func(w http.ResponseWriter) {
		say(w, change, driveList{Drives: []listedDrive{{Number: 1, Info: tape.DriveInfo{Serial: "HU1"}}}})
	}
	mounts := func(w http.ResponseWriter, r *http.Request) {
		say(w, reply, replyFrame{Ready: true, Value: []byte(`{"Number":5}`)})
		say(w, change, volumeChange{Number: 1, Begins: true, Complete: true})
		<-r.Context().Done()
	}
	create := func(ctx context.Context, d tape.Drive) error {
		v, err := d.Mount(ctx, tape.ReadWrite)
		if err != nil {
			return err
		}
		return put(ctx, v, "a", []byte("a"))
	}
	// check asks for the hash of 1000 bytes, or for the bytes.
	check := func(content bool) func(context.Context, tape.Drive) error {
		return func(ctx context.Context, d tape.Drive) error {
			v, err := d.Mount(ctx, tape.ReadOnly)
			if err != nil {
				return err
			}
			return v.(tape.Digester).Digest(ctx, []tape.Range{{Path: "a", Length: 1000, Content: content}}, nil, func(tape.Range, tape.Digest) error {
				return errors.New("it has an answer")
			})
		}
	}
	answers := func(frames ...any) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			for _, f := range frames {
				if bytes, ok := f.([]byte); ok {
					_, _ = w.Write(seal(content, append(make([]byte, frameHead), bytes...)))
				} else {
					say(w, digested, f)
				}
			}
			say(w, reply, replyFrame{End: true})
		}
	}
	hash := make([]byte, 32)
	for name, tt := range map[string]struct {
		path   string
		answer func(http.ResponseWriter)
		call   func(context.Context, tape.Drive) error
	}{
		"an end that never comes":  {"/drives/1/load", func(w http.ResponseWriter) { say(w, reply, replyFrame{Ready: true}) }, func(ctx context.Context, d tape.Drive) error { return d.Load(ctx) }},
		"nothing":                  {"/drives/1/load", func(http.ResponseWriter) {}, func(ctx context.Context, d tape.Drive) error { return d.Load(ctx) }},
		"another frame":            {"/drives/1/load", func(w http.ResponseWriter) { say(w, content, 1) }, func(ctx context.Context, d tape.Drive) error { return d.Load(ctx) }},
		"no frame":                 {"/drives/1/load", func(w http.ResponseWriter) { _, _ = io.WriteString(w, "<html>a page with an error</html>") }, func(ctx context.Context, d tape.Drive) error { return d.Load(ctx) }},
		"another status":           {"/drives/1/eject", func(w http.ResponseWriter) { w.WriteHeader(500) }, func(_ context.Context, d tape.Drive) error { return d.Eject() }},
		"no state":                 {"/drives/1/status", func(w http.ResponseWriter) { say(w, reply, replyFrame{End: true}) }, func(ctx context.Context, d tape.Drive) error { _, err := d.Status(ctx); return err }},
		"a mount without a volume": {"/drives/1/mount", func(w http.ResponseWriter) { say(w, reply, replyFrame{End: true}) }, func(ctx context.Context, d tape.Drive) error { _, err := d.Mount(ctx, tape.ReadOnly); return err }},
		"a volume that ends at once": {"/drives/1/mount", func(w http.ResponseWriter) {
			say(w, reply, replyFrame{Ready: true, Value: []byte(`{}`)})
			say(w, reply, replyFrame{End: true})
		}, func(ctx context.Context, d tape.Drive) error { _, err := d.Mount(ctx, tape.ReadOnly); return err }},
		"a file that nobody began":          {"/volumes/5/create", func(w http.ResponseWriter) { say(w, reply, replyFrame{End: true}) }, create},
		"a check without an answer":         {"/volumes/5/digest", answers(), check(false)},
		"a check of too little":             {"/volumes/5/digest", answers(digestFrame{Size: 999, Hash: hash}), check(false)},
		"a check of too much":               {"/volumes/5/digest", answers(digestFrame{Size: 1001, Hash: hash}), check(false)},
		"a check that goes on for too long": {"/volumes/5/digest", answers(digestFrame{Size: 1001, More: true}, digestFrame{Size: 1000, Hash: hash}), check(false)},
		"a check that goes back":            {"/volumes/5/digest", answers(digestFrame{Size: 500, More: true}, digestFrame{Size: 499, More: true}, digestFrame{Size: 1000, Hash: hash}), check(false)},
		"a check that never ends":           {"/volumes/5/digest", answers(digestFrame{Size: 1000, More: true}), check(false)},
		"a check without a hash":            {"/volumes/5/digest", answers(digestFrame{Size: 1000}), check(false)},
		"a check with half a hash":          {"/volumes/5/digest", answers(digestFrame{Size: 1000, Hash: hash[:16]}), check(false)},
		"content in place of a hash":        {"/volumes/5/digest", answers(make([]byte, 1000), digestFrame{Size: 1000, Hash: hash}), check(false)},
		"a hash in place of content":        {"/volumes/5/digest", answers(digestFrame{Size: 1000, Hash: hash}), check(true)},
		"too little content":                {"/volumes/5/digest", answers(make([]byte, 999), digestFrame{Size: 1000}), check(true)},
		"content twice":                     {"/volumes/5/digest", answers(make([]byte, 500), make([]byte, 500), digestFrame{Size: 1000}), check(true)},
		"content without an end":            {"/volumes/5/digest", answers(make([]byte, 1000)), check(true)},
		"a file complete before its end": {"/volumes/5/create", func(w http.ResponseWriter) {
			say(w, reply, replyFrame{Ready: true})
			say(w, reply, replyFrame{End: true})
		}, func(ctx context.Context, d tape.Drive) error {
			v, err := d.Mount(ctx, tape.ReadWrite)
			if err != nil {
				return err
			}
			w, err := v.Create(ctx, "a", time.Time{})
			if err != nil {
				return err
			}
			pass(time.Second)
			return w.Close()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				agent, main := newLine().way(t)
				over := make(chan struct{})
				server := &http.Server{Protocols: protocols(), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case tt.path:
						tt.answer(w)
					case "/drives":
						listed(w)
						<-r.Context().Done()
					case "/drives/1/mount":
						mounts(w, r)
					default:
						w.WriteHeader(http.StatusNoContent)
					}
				})}
				s := &session{over: over}
				s.conn = watchedConn{agent, s.note, sync.OnceFunc(func() { close(s.over) })}
				go func() { _ = server.Serve(&once{s: s}) }()
				c, err := Connect(t.Context(), main, quiet)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				err = tt.call(t.Context(), c.Offers()[0].Drive)
				if !errors.Is(err, tape.ErrDriveGone) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					t.Error(err)
				}
			})
		})
	}
}
