package spool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The one promise: what Spool calls safe is on the tape, with an index, whatever happens next. And
// what is listed is there, with its own content.
//
// The calls of the spool to the tape and to its disk go through one counter. The process is cut off
// at the first one, the second one, and so on, until it comes to its end. Then the next process
// mounts the tape, and everything is compared. Two goroutines make the steps, so their order is not
// the same each time. So that none is left out, the steps of each kind are counted apart.

// cutter ends a process at a step.
type cutter struct {
	r     *rig
	power bool   // everything in the computer ends, and not only the process
	done  bool   // the step still happens, but nobody learns it
	op    string // only steps of this kind count, if it is set
	at    int    // 0 for never
	seed  uint64
	mu    sync.Mutex
	step  int
	dead  bool
}

var errCut = fmt.Errorf("the process has ended: %w", tape.ErrUnmounted)

// next counts a step. It returns an error if the process does not live to see its end.
func (c *cutter) next(op string, after bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return errCut
	}
	if c.op != "" && op != c.op {
		return nil
	}
	if !after {
		c.step++
	}
	if c.step != c.at || after != c.done {
		return nil
	}
	c.dead = true
	if c.power {
		c.r.real.PowerOff()
		c.r.disk.damage(rand.New(rand.NewPCG(c.seed, uint64(c.step))))
		c.r.real.PowerOn()
	} else {
		c.r.real.CrashApp()
	}
	return errCut
}

func (c *cutter) isDead() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead
}

// attach lets the process of a rig go through the counter.
func (c *cutter) attach() {
	before := func(op, _ string) error {
		switch op {
		case "names", "open", "read", "free":
			// Nothing changes, so to end here is the same as before the next step.
			if c.isDead() {
				return errCut
			}
			return nil
		}
		return c.next(op, false)
	}
	after := func(op, _ string) error { return c.next(op, true) }
	c.r.watch.before, c.r.watch.after = before, after
	c.r.disk.before, c.r.disk.after, c.r.disk.torn = before, after, true
}

// model is what a process has asked for.
type model struct {
	files map[string]int // the size of each, which makes its content
	// marks have the files in front of each mark. Those that a later call has touched are taken out.
	marks []map[string]int
	// late has the files in front of a mark that the spool has set just before the process ended, so that the
	// process has not learned it, and lateAt is its number. Nobody counts on that mark, but it can be safe.
	late   map[string]int
	lateAt tape.Mark
	// loose are marks from which on Begin brings nothing back, unless they are safe: those after a
	// change, and after a file that passed through.
	loose []tape.Mark
	// ever is every content that a name had.
	ever map[string][]int
	// dead says that the process has ended, so it does not learn the result of a call.
	dead func() bool
}

func newModel() *model {
	return &model{files: map[string]int{}, marks: []map[string]int{{}}, ever: map[string][]int{}}
}

func (m *model) touch(names ...string) {
	m.loose = append(m.loose, tape.Mark(len(m.marks)))
	for _, marked := range append(slices.Clip(m.marks), m.late) {
		for _, name := range names {
			delete(marked, name)
		}
	}
}

// spoolSize is so small that the scenario needs all ways of the spool.
const spoolSize = 4000

// scenario uses everything that a caller can do, until an error.
func scenario(ctx context.Context, v tape.Spooled, m *model, round int) error {
	write := func(name string, size int) func() error {
		return func() error {
			m.ever[name] = append(m.ever[name], size)
			if err := put(ctx, v, name, content(name, size)); err != nil {
				return err
			}
			m.files[name] = size
			return nil
		}
	}
	mark := func() error {
		n, err := v.Mark()
		switch {
		case err != nil:
		case m.dead():
			m.late, m.lateAt = maps.Clone(m.files), n
		default:
			for len(m.marks) <= int(n) {
				m.marks = append(m.marks, maps.Clone(m.files))
			}
		}
		return err
	}
	n := func(name string) string { return fmt.Sprint(name, round) }
	steps := []func() error{
		write(n("a/1"), 300), write(n("a/2"), 0), mark,
		write(n("b"), 900), mark,
		write(n("c"), 1500), write(n("d"), 1400), // the spool is full
		mark,
		func() error {
			m.touch(n("a/1"))
			delete(m.files, n("a/1"))
			return v.Remove(n("a/1"))
		},
		write(n("a/1"), 301), // the same name with other content
		mark,
		func() error { m.touch(); return nil },
		write(n("large"), 9000), // passes through
		write(n("e"), 100), mark,
		func() error {
			m.touch(n("e"))
			delete(m.files, n("e"))
			m.ever[n("f")] = append(m.ever[n("f")], 100)
			return v.Rename(n("e"), n("f")) // its content is that of e, so it is checked apart
		},
		write(n("g"), 10), write(n("h"), 20), write(n("i"), 700), mark,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// compare checks what the tape has after a process has ended, or runs.
func (m *model) compare(r *rig, what string, v tape.Volume, safe tape.Mark) {
	r.Helper()
	files, err := v.List(r.Context())
	r.ok(err)
	on, err := r.tape.Files()
	r.ok(err)
	if len(on) != len(files) {
		r.Errorf("%s: the volume lists %d files, the tape has %d", what, len(files), len(on))
	}
	there := map[string]int{}
	for _, f := range files {
		there[f.Path] = int(f.Size)
		got, err := r.tape.ReadFile(f.Path)
		r.ok(err)
		name := f.Path
		if name[0] == 'f' {
			name = "e" + name[1:] // it was renamed
		}
		if !slices.Contains(m.ever[f.Path], int(f.Size)) || !bytes.Equal(got, content(name, int(f.Size))) {
			r.Errorf("%s: %s is on the tape with %d bytes that nobody has written", what, f.Path, f.Size)
		}
	}
	var marked map[string]int
	switch {
	case int(safe) < len(m.marks):
		marked = m.marks[safe]
	case m.late != nil && safe == m.lateAt:
		marked = m.late
	default:
		r.Fatalf("%s: mark %d is safe, which nobody has set", what, safe)
	}
	for name, size := range marked {
		if got, ok := there[name]; !ok || got != size {
			r.Errorf("%s: %s is in front of mark %d, but on the tape are %v", what, name, safe, there)
		}
	}
}

// TestTheOnePromise is the whole scenario, cut at every step, and then the next process, cut as well.
func TestTheOnePromise(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		power, done bool
	}{{"killed before a step", false, false}, {"killed after a step", false, true}, {"power cut before a step", true, false}, {"power cut after a step", true, true}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			total := 0
			for _, op := range []string{"create", "write", "close", "sync", "remove", "rename", "unmount"} {
				at := 1
				for ended := false; !ended && at < 1000; at++ {
					in(t, func(t *testing.T) {
						r := fast(t, Options{Size: spoolSize})
						c := &cutter{r: r, power: tt.power, done: tt.done, op: op, at: at, seed: 1}
						ended = lives(r, c, fmt.Sprintf("cut at %s %d", op, at))
					})
					if t.Failed() {
						return
					}
				}
				if at < 3 {
					t.Errorf("there was no %s", op)
				}
				total += at - 2
			}
			t.Log(total, "cuts")
		})
	}
}

// lives runs processes until one is not cut. The second one is cut, too, at a step that changes with
// the first one.
func lives(r *rig, first *cutter, what string) (ended bool) {
	m := newModel()
	const key = "job 57"
	safe := tape.Mark(0)
	for round := 0; ; round++ {
		c := first
		switch round {
		case 0:
		case 1:
			c = &cutter{r: r, power: first.power, done: first.done, at: 1 + first.at*7%40, seed: 2}
		default:
			c = &cutter{r: r}
		}
		if round > 0 {
			r.ok(r.real.Load(r.Context()))
			r.disk.before, r.disk.after, r.disk.torn = nil, nil, false
			r.start()
			r.mount()
		}
		v := r.volume
		c.attach()
		m.dead = c.isDead
		err := v.Begin(r.Context(), key, tape.SpoolOptions{})
		if err == nil && round > 0 && !c.isDead() {
			// A process that was killed has left all of it on the disk.
			last := tape.Mark(len(m.marks) - 1)
			for _, loose := range m.loose {
				if loose > safe {
					last = min(last, loose-1)
				}
			}
			if first.power {
				last = safe
			}
			m.compare(r, fmt.Sprintf("%s, round %d, after Begin", what, round), r.watch.volume.Volume, last)
			m = again(m, r.watch.volume.Volume, r)
			safe = 0
		}
		// If Begin was cut off, the next one has to do the same.
		began := err == nil && !c.isDead()
		if err == nil && round < 2 {
			err = scenario(r.Context(), v, m, round)
		}
		if err == nil && round == 1 {
			err = v.Stop(r.Context()) // in place of the long way
		}
		if err == nil {
			err = v.Unmount()
		}
		if c.at == 0 || !c.dead {
			r.ok(err)
		}
		if err := v.Unmount(); errors.Is(err, tape.ErrBusy) {
			r.Errorf("%s, round %d: Unmount: %v", what, round, err)
		}
		if began {
			safe = v.Spool().Safe
		}
		if err == nil && round != 1 { // Unmount has promised everything
			safe = tape.Mark(len(m.marks) - 1)
		}
		if round == 0 {
			ended = !c.dead && c.step < c.at
		}

		// The tape as the next process finds it.
		r.disk.before, r.disk.after, r.disk.torn = nil, nil, false
		r.ok(r.real.Load(r.Context()))
		behind, err := r.real.Mount(r.Context(), tape.ReadWrite)
		r.ok(err)
		m.compare(r, fmt.Sprintf("%s, round %d", what, round), behind, safe)
		r.ok(behind.Unmount())
		if !c.dead {
			if round > 0 && len(r.disk.list()) > 0 && round != 1 {
				r.Errorf("%s: the spool still has %q", what, r.disk.list())
			}
			return ended
		}
	}
}

// again is the model for the next process: what the tape has is all that counts.
func again(m *model, v tape.Volume, r *rig) *model {
	next := newModel()
	next.ever, next.dead = m.ever, m.dead
	files, err := v.List(r.Context())
	r.ok(err)
	for _, f := range files {
		next.files[f.Path] = int(f.Size)
	}
	return next
}
