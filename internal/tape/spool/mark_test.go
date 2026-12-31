package spool

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// askedVolume calls asks in front of each question how much room the tape has.
type askedVolume struct {
	tape.Volume
	asks func()
}

func (v askedVolume) Usage() (tape.Usage, error) {
	v.asks()
	return v.Volume.Usage()
}

// around calls f before and after every step of the tape and of the disk of the spool, with a name for
// the step. The volume must be mounted.
func (r *rig) around(f func(step string)) {
	before := func(op, name string) error { f("before " + op + " " + name); return nil }
	after := func(op, name string) error { f("after " + op + " " + name); return nil }
	r.watch.before, r.watch.after = before, after
	r.disk.set(func() { r.disk.before, r.disk.after = before, after })
	r.watch.volume.Volume = askedVolume{r.watch.volume.Volume, func() { f("usage") }}
}

// runs lets the tape start, and does not wait for it.
func (r *rig) runs() {
	r.Helper()
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	r.is(r.volume.Drain(ctx), context.Canceled)
}

// marking remembers which files are in front of each mark.
type marking struct {
	*rig
	mu     sync.Mutex
	files  int   // that are closed, with the names 0, 1, 2 and so on
	fronts []int // how many there were at each mark, from mark 1 on
}

// put writes the next file.
func (m *marking) put(size int) {
	m.Helper()
	m.write(fmt.Sprint(m.files), size)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files++
}

// mark sets a mark. While Drain runs, it cannot, and then nothing happens.
func (m *marking) mark() {
	m.Helper()
	n, err := m.volume.Mark()
	if errors.Is(err, tape.ErrBusy) {
		return
	}
	m.ok(err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if int(n) > len(m.fronts) {
		m.fronts = append(m.fronts, m.files)
	}
}

// honest checks that the tape has an index of everything in front of the last safe mark.
func (m *marking) honest(when string) {
	m.Helper()
	safe := int(m.volume.Spool().Safe) // first, because the tape can only get more
	m.mu.Lock()
	defer m.mu.Unlock()
	files, err := m.tape.Files()
	m.ok(err)
	if safe > len(m.fronts) {
		safe = len(m.fronts) // the call of Mark has not returned yet
	}
	if safe > 0 && len(files) < m.fronts[safe-1] {
		m.Errorf("%s: mark %d is safe with %d files on the tape, and %d are in front of it", when, safe, len(files), m.fronts[safe-1])
	}
}

// drained checks that everything is safe after a Drain.
func (m *marking) drained(when string) {
	m.Helper()
	m.ok(m.volume.Drain(m.Context()))
	m.honest(when)
	if safe := int(m.volume.Spool().Safe); safe != len(m.fronts) {
		m.Errorf("%s: after Drain, mark %d is safe, and %d were set", when, safe, len(m.fronts))
	}
}

// A mark comes at any step of the last run, so also while that ends, and after it. It is safe after
// Drain, and never before the tape has an index of everything in front of it.
func TestMarkAtAnyStep(t *testing.T) {
	t.Parallel()
	for name, comes := range map[string]func(m *marking){
		"a mark":                    func(m *marking) { m.mark() },
		"two marks":                 func(m *marking) { m.mark(); m.mark() },
		"a file and a mark":         func(m *marking) { m.put(10 * MB); m.mark() },
		"a mark, a file and a mark": func(m *marking) { m.mark(); m.put(10 * MB); m.mark() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var steps []string
			for ended := false; !ended && !t.Failed(); {
				in(t, func(t *testing.T) {
					m := &marking{rig: newRig(t, Options{})}
					m.put(10 * MB)
					m.mark()
					m.put(10 * MB)
					var mu sync.Mutex
					var caller sync.WaitGroup
					ran := make(chan struct{}) // closed when Drain has returned, because it refuses a file
					step, when := 0, ""
					m.around(func(what string) {
						mu.Lock()
						now := step == len(steps) && when == ""
						if step++; now {
							when = what
						}
						mu.Unlock()
						if now {
							caller.Go(func() { <-ran; comes(m); m.honest(what) })
							synctest.Wait() // the caller is done, or waits for this step
							m.honest(what)
						}
					})
					m.runs()
					close(ran)
					time.Sleep(time.Hour)
					caller.Wait()
					mu.Lock()
					if ended = when == ""; ended {
						when = "after the run"
					}
					steps = append(steps, when)
					mu.Unlock()
					if ended {
						comes(m)
					}
					m.honest(when)
					m.drained(when)
					m.ok(m.volume.Unmount())
				})
			}
			for _, want := range []string{"before sync ", "after sync ", "before write journal", "before remove ", "usage"} {
				if !strings.Contains(strings.Join(steps, "\n"), want) {
					t.Errorf("there was no step %q in %q", want, steps)
				}
			}
		})
	}
}

// The same with everything at random moments: files, marks, and a Drain that is given up.
func TestMarksAtRandomMoments(t *testing.T) {
	t.Parallel()
	for seed := range uint64(150) {
		in(t, func(t *testing.T) {
			var mu sync.Mutex
			random := rand.New(rand.NewPCG(seed, 1))
			pick := func(n int) int { mu.Lock(); defer mu.Unlock(); return random.IntN(n) }
			// Some spools are so small that they are full, or that a file passes through.
			m := &marking{rig: fast(t, Options{Size: []int64{20 * MB, 100 * MB, 5000 * MB}[pick(3)]})}
			m.around(func(step string) {
				m.honest(step)
				time.Sleep(time.Duration(pick(4)) * time.Millisecond)
			})
			for range 40 {
				switch pick(5) {
				case 0, 1:
					m.put([]int{1, 5 * MB, 30 * MB}[pick(3)])
				case 2:
					m.mark()
				case 3:
					ctx, cancel := context.WithTimeout(t.Context(), time.Duration(pick(30))*time.Millisecond)
					if err := m.volume.Drain(ctx); err != nil {
						m.is(err, context.DeadlineExceeded)
					}
					cancel()
				case 4:
					time.Sleep(time.Duration(pick(30)) * time.Millisecond)
				}
				m.honest("between two calls")
			}
			m.mark()
			m.drained(fmt.Sprint("seed ", seed))
			m.ok(m.volume.Unmount())
		})
		if t.Failed() {
			return
		}
	}
}

// An error of the tape ends the run in which a mark comes. What is safe stays so, and nothing more
// becomes safe.
func TestMarkWhileTheTapeFails(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"create", "write", "close", "sync"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				m := &marking{rig: newRig(t, Options{})}
				m.put(10 * MB)
				m.mark()
				m.drained("before the error")
				m.put(10 * MB)
				var caller sync.WaitGroup
				failed := false
				m.watch.before = func(what, _ string) error {
					if what != op || failed {
						return nil
					}
					failed = true
					caller.Go(m.mark)
					synctest.Wait()
					return tape.ErrMedia
				}
				m.runs()
				time.Sleep(time.Hour)
				caller.Wait()
				m.is(m.volume.Drain(t.Context()), tape.ErrMedia)
				_, err := m.volume.Mark()
				m.is(err, tape.ErrMedia)
				if safe := m.volume.Spool().Safe; len(m.fronts) != 2 || safe != 1 {
					t.Errorf("mark %d of %d is safe, want 1 of 2", safe, len(m.fronts))
				}
				m.is(m.volume.Unmount(), tape.ErrMedia)
				m.honest("after the end")
			})
		})
	}
}

// After Leave, a tape that does not run gets only the index of what was changed on it. The files stay
// in the spool, so their mark is not safe, and the next mount writes them.
func TestMarkBeforeLeave(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		r.begin("key")
		r.write("a", 10*MB)
		r.ok(r.volume.Rename("a", "b"))
		r.write("c", 10*MB)
		if m := r.marked(); m != 1 {
			t.Fatalf("mark %d", m)
		}
		r.ok(r.volume.Leave())
		<-r.volume.Done()
		files, err := r.tape.Files()
		r.ok(err)
		if safe := r.volume.Spool().Safe; safe != 0 || len(files) != 1 {
			t.Errorf("mark %d is safe with %d files on the tape", safe, len(files))
		}
		r.next()
		r.begin("key")
		r.lists("b", "c")
		r.ok(r.volume.Unmount())
	})
}

// The tape is full in a file that passes through, just after the caller has given that one up. A mark in
// front of it is safe. Another file after it is lost too, so the caller must learn that, and no mark after
// it is safe.
func TestMarkBehindAnAbortedFile(t *testing.T) {
	t.Parallel()
	for _, another := range []bool{false, true} {
		in(t, func(t *testing.T) {
			r := fast(t, Options{Size: 100 * MB})
			r.write("first", 50)
			r.ok(r.volume.Drain(t.Context()))
			there, on := make(chan struct{}), make(chan struct{})
			r.watch.before = func(op, name string) error {
				if op == "write" && name == "large" {
					close(there)
					<-on
					return tape.ErrNoSpace
				}
				return nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			go func() { <-there; synctest.Wait(); cancel() }()
			r.is(put(ctx, r.volume, "large", make([]byte, 300*MB)), context.Canceled)
			first := r.marked()
			want, last := error(nil), first
			if another {
				r.write("another", 50)
				last, want = r.marked(), tape.ErrNoSpace
			}
			close(on)
			synctest.Wait()
			m, err := r.volume.Mark()
			if r.is(err, want); err == nil && m != last {
				t.Errorf("mark %d without a change, want %d", m, last)
			}
			r.is(r.volume.Drain(t.Context()), want)
			if safe := r.volume.Spool().Safe; safe != first {
				t.Errorf("with another file %v: mark %d is safe, want %d", another, safe, first)
			}
			r.want("first")
			r.lists("first")
			r.ok(r.volume.Unmount())
		})
	}
}
