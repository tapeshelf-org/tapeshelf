package spool

import (
	"fmt"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The tests here are about when the tape runs. Their clock is the fake one, and their tape is as
// slow as a real one: an LTO-5 drive writes between 47 and 140 MB in a second.

func (r *rig) many(files, size int, rate ...float64) {
	r.Helper()
	for i := range files {
		r.write(fmt.Sprintf("%03d", i), size, rate...)
	}
}

// A source that is slower than the drive. The drive may stop only when the spool is empty.
func TestTheTapeRunsUntilTheSpoolIsEmpty(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		began := time.Now()
		r.many(60, 500*MB, 30*MB) // 30 GB in 1,000 seconds
		r.ok(r.volume.Sync())
		s := r.volume.Spool()

		if first := r.watch.begins.Sub(began); first < 300*time.Second || first > 340*time.Second {
			t.Errorf("the tape has started after %v, want when 10 GB are there, after 333 s", first)
		}
		if len(r.watch.gaps) != 2 { // each time 10 GB
			t.Errorf("the tape has stopped %d times: %v", len(r.watch.gaps), r.watch.gaps)
		}
		idle := time.Duration(0)
		for i, gap := range r.watch.gaps {
			idle += gap.to.Sub(gap.from)
			if i == 0 && gap.waiting < 9_000*MB { // the last one ends because of Sync
				t.Errorf("the tape has started again with %d bytes", gap.waiting)
			}
		}
		if s.Stops != len(r.watch.gaps) || (s.Idle-idle).Abs() > time.Minute {
			t.Errorf("Spool says %d stops for %v; it were %d for %v", s.Stops, s.Idle, len(r.watch.gaps), idle)
		}
		if s.Speed.Source < 28*MB || s.Speed.Source > 32*MB || s.Speed.Slowest != 47*MB || s.Speed.Fastest != 140*MB {
			t.Errorf("speeds: %+v", s.Speed)
		}
		r.ok(r.volume.Unmount())
	})
}

// The last call tells the spool how much comes. So the tape starts as soon as it can run to the end,
// unless the caller wants everything there first.
func TestWhenTheTapeStarts(t *testing.T) {
	t.Parallel()
	const all = 20 * 500 * MB
	for _, tt := range []struct {
		name  string
		o     tape.SpoolOptions
		rate  float64
		after time.Duration // the tape starts
		stops int
	}{
		// 10 GB take 100 s, and the tape needs 71 s. The guess needs a minute and is careful.
		{"a fast source", tape.SpoolOptions{Total: all}, 100 * MB, 60 * time.Second, 0},
		{"a slow source", tape.SpoolOptions{Total: all}, 25 * MB, 360 * time.Second, 0},
		{"nobody knows how much", tape.SpoolOptions{}, 100 * MB, 100 * time.Second, 0},
		{"everything first", tape.SpoolOptions{Total: all, Everything: true}, 100 * MB, 100 * time.Second, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := newRig(t, Options{Size: 50_000 * MB})
				r.ok(r.volume.Begin(t.Context(), "key", tt.o))
				began := time.Now()
				said := r.whenItStarts(func() { time.Sleep(time.Second) })
				r.many(20, 500*MB, tt.rate)
				r.ok(r.volume.Sync())
				said(tt.o)
				if first := r.watch.begins.Sub(began); (first - tt.after).Abs() > 12*time.Second {
					t.Errorf("the tape has started after %v, want %v", first, tt.after)
				}
				if s := r.volume.Spool(); s.Stops != tt.stops || len(r.watch.gaps) != tt.stops {
					t.Errorf("Spool says %d stops, the tape had %v, want %d", s.Stops, r.watch.gaps, tt.stops)
				}
				r.ok(r.volume.Unmount())
			})
		})
	}
}

// whenItStarts asks the spool again and again when the tape is going to start, until it does. pause is
// the time between two questions. The result compares the answers with what has come of it.
func (r *rig) whenItStarts(pause func()) func(tape.SpoolOptions) {
	began := time.Now()
	type answer struct {
		after  time.Duration
		starts int64
	}
	var said []answer
	started := make(chan int64)
	go func() {
		held := int64(0)
		for {
			v := r.volume.(*volume)
			s := v.Spool()
			if s.Writing {
				started <- held
				return
			}
			v.mu.Lock()
			held = v.unwritten
			v.mu.Unlock()
			said = append(said, answer{time.Since(began), s.Starts})
			pause()
		}
	}()
	return func(o tape.SpoolOptions) {
		r.T.Helper()
		held := <-started
		for _, a := range said {
			switch {
			case o.Total == 0 || !o.Everything && a.after < 59*time.Second:
				if a.starts != 0 {
					r.T.Fatalf("after %v it says that the tape starts with %d, which nobody can know", a.after, a.starts)
				}
			case o.Everything && a.starts != o.Total:
				r.T.Fatalf("after %v it says %d, and the tape waits for everything", a.after, a.starts)
			case a.after > 62*time.Second && (a.starts-held > 700*MB || held-a.starts > 700*MB):
				r.T.Fatalf("after %v it says %d, and the tape started with %d", a.after, a.starts, held)
			}
		}
		if s := r.volume.Spool(); s.Starts != 0 {
			r.T.Errorf("the tape has started, and it still says %d", s.Starts)
		}
	}
}

// The tape can start with a file only when all of it has come. So the guess that the rest comes in
// time must count with another file as large as the largest one, or the tape waits for it.
func TestLargeFilesComeInTime(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 50_000 * MB})
		r.ok(r.volume.Begin(t.Context(), "key", tape.SpoolOptions{Total: 22_000 * MB}))
		for i, size := range []int{10_000, 2_000, 10_000} {
			r.write(fmt.Sprint(i), size*MB, 80*MB)
		}
		r.ok(r.volume.Unmount())
		if s := r.volume.Spool(); s.Stops != 0 || len(r.watch.gaps) != 0 {
			t.Errorf("Spool says %d stops, the tape had %v", s.Stops, r.watch.gaps)
		}
	})
}

// A disk that cannot be written and read at the same time, as fast as the drive needs. It does both
// in turns, and then the tape does not stop before the spool is empty. The next mount knows that.
func TestSlowDisk(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 10_000 * MB})
		r.disk.rate = 90 * MB
		r.many(40, 500*MB, 80*MB)
		r.ok(r.volume.Sync())
		s := r.volume.Spool().Speed
		if !s.Turns || s.Both == 0 || s.Both > s.Slowest {
			t.Errorf("speeds: %+v, want turns", s)
		}
		r.watch.gaps = nil
		for i := range 40 {
			r.write(fmt.Sprint("again", i), 500*MB, 80*MB)
		}
		if len(r.watch.gaps) == 0 {
			t.Error("the tape has not waited while files came")
		}
		for _, gap := range r.watch.gaps {
			if gap.waiting < 8_000*MB {
				t.Errorf("the tape has waited although %d bytes were there", gap.waiting)
			}
		}
		r.ok(r.volume.Unmount())
		r.mount()
		if s := r.volume.Spool().Speed; !s.Turns || s.Alone < 80*MB || s.Alone > 100*MB {
			t.Errorf("speeds after the next mount: %+v", s)
		}
		r.ok(r.volume.Unmount())
	})
}

// A disk that is too slow even for reading alone. Nothing helps then, but the numbers say it.
func TestTooSlowDisk(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 20_000 * MB})
		r.disk.rate = 20 * MB
		r.many(20, 500*MB)
		r.ok(r.volume.Sync())
		s := r.volume.Spool()
		if s.Stops < 5 || s.Idle < time.Minute || s.Speed.Alone < 19*MB || s.Speed.Alone > 20*MB {
			t.Errorf("%+v, want many stops and the speed", s)
		}
		r.ok(r.volume.Unmount())
	})
}

// An index makes room, and is written at each mark. It is not written for each file.
func TestHowOftenAnIndexIsWritten(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		marks int
		syncs int
	}{{"no marks", 0, 5}, {"marks", 4, 8}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r := newRig(t, Options{Size: 9_000 * MB})
				for i := range 40 { // 12 GB, and the source is faster than the tape
					r.write(fmt.Sprint(i), 300*MB, 300*MB)
					if tt.marks > 0 && i%10 == 9 {
						if m := r.marked(); int(m) != i/10+1 {
							t.Errorf("mark %d after %d files", m, i+1)
						}
					}
				}
				r.ok(r.volume.Sync())
				if r.watch.syncs > tt.syncs || r.watch.syncs < 3 {
					t.Errorf("%d indexes, want up to %d", r.watch.syncs, tt.syncs)
				}
				if s := r.volume.Spool(); int(s.Safe) != tt.marks || s.Waiting != 0 || s.Writing {
					t.Errorf("%+v", s)
				}
				if r.disk.most > 9_000*MB {
					t.Errorf("the spool had %d bytes", r.disk.most)
				}
				r.ok(r.volume.Unmount())
			})
		})
	}
}

// Marks become safe in their order, while the caller writes, and never too early.
func TestMarks(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{Size: 2_000 * MB})
		if m := r.marked(); m != 0 {
			t.Errorf("mark %d before anything was written", m)
		}
		seen := map[tape.Mark]bool{}
		for i := range 30 {
			r.write(fmt.Sprintf("%02d", i), 200*MB, 100*MB)
			if m, again := r.marked(), r.marked(); m != tape.Mark(i+1) || again != m {
				t.Fatalf("marks %d and %d, want %d twice", m, again, i+1)
			}
			safe := r.volume.Spool().Safe
			seen[safe] = true
			files, err := r.tape.Files()
			r.ok(err)
			if len(files) < int(safe) {
				t.Errorf("mark %d is safe with %d files on the tape", safe, len(files))
			}
		}
		if len(seen) < 3 {
			t.Errorf("only marks %v were safe meanwhile", seen)
		}
		r.ok(r.volume.Unmount())
		if safe := r.volume.Spool().Safe; safe != 30 {
			t.Errorf("mark %d is safe at the end", safe)
		}
	})
}

// A mark behind files that the tape has already does not wait for more files.
func TestMarkWithoutFilesThatWait(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, Options{})
		r.write("a", 100*MB)
		r.ok(r.volume.Sync())
		r.ok(r.volume.Remove("a"))
		m := r.marked()
		time.Sleep(time.Minute)
		if s := r.volume.Spool(); s.Safe != m || m != 1 || s.Writing {
			t.Errorf("%+v, want mark %d to be safe", s, m)
		}
		r.want()
		r.ok(r.volume.Unmount())
	})
}
