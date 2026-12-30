package pipeline

import (
	"testing"
	"testing/synctest"
	"time"
)

// StartsAt has the rules by which the tape starts, and says nothing while nobody can.
func TestStartsAt(t *testing.T) {
	const gb = int64(1e9)
	// 62 MB/s for 10 minutes, and a drive that writes 140.
	slow := Filling{Waiting: 37 * gb, Room: 200 * gb, Left: 59 * gb, Guess: true, Collected: 37 * gb, Took: 600 * time.Second, Fastest: 140e6}
	with := func(change func(*Filling)) Filling { f := slow; change(&f); return f }
	for _, tt := range []struct {
		name string
		f    Filling
		want int64 // in GB
	}{
		{"the rest comes in time", slow, 62},
		{"a slower source needs more", with(func(f *Filling) { f.Took *= 2 }), 79},
		{"the first minute", with(func(f *Filling) { f.Took = 59 * time.Second }), 0},
		{"the guess was used", with(func(f *Filling) { f.Guess, f.Took = false, 0 }), 96},
		{"nobody knows the drive", with(func(f *Filling) { f.Fastest = 0 }), 96},
		{"a job that is larger than the buffer", with(func(f *Filling) { f.Left = 2000 * gb }), 200},
		{"a full buffer", with(func(f *Filling) { f.Waiting, f.Left = 200*gb, 2000*gb }), 200},
		{"nobody knows how much comes", with(func(f *Filling) { f.Left = -1 }), 0},
		{"nothing arrives", with(func(f *Filling) { f.Collected = 0 }), 96},
		{"it would start now", with(func(f *Filling) { f.Collected = 600 * gb }), 37},
		{"a large file to come", with(func(f *Filling) { f.Late = 20 * gb }), 69},
		{"the number of files", with(func(f *Filling) { f.Files, f.MostFiles = 90_000, 100_000 }), 41},
	} {
		got := tt.f.StartsAt()
		if got/gb != tt.want {
			t.Errorf("%s: %.1f GB, want %d", tt.name, float64(got)/1e9, tt.want)
		}
		// The tape starts there, and not a gigabyte before, by the rule itself.
		if f := tt.f; tt.want > 0 && f.Guess && f.Fastest > 0 && got < f.Waiting+min(f.Left, f.Room-f.Waiting) && f.Late == 0 && f.Files == 0 {
			in := func(waiting int64) bool {
				return InTime(waiting, f.Waiting+f.Left-waiting, f.Collected, f.Took, f.Fastest)
			}
			if !in(got+1000) || got-gb > f.Waiting && in(got-gb) {
				t.Errorf("%s: InTime does not agree with %d", tt.name, got)
			}
		}
	}
}

// What Progress says about the staging folder is what comes of it: how much waits when the tape starts.
func TestProgressSaysWhenTheTapeStarts(t *testing.T) {
	for _, tt := range []struct {
		name  string
		total int64
		known bool
	}{{"known", 8000 * hB, true}, {"not known", 0, false}} {
		in(t, tt.name, func(t *testing.T) {
			r := newRigOn(t, 150e6)
			r.know(slowShare, 38*hB)
			o := spooled(t)
			o.Buffer, o.Total, o.Fastest = 500*hB, tt.total, 140*hB
			o.StagingLimit = 20_000 * hB
			var said []Buffered
			started := int64(0)
			o.Progress = func(p Progress) {
				switch b := p.Buffer; {
				case b == nil || started > 0:
				case b.Pouring:
					started = b.Waiting
				default:
					said = append(said, *b)
				}
			}
			var files []File
			for _, name := range []string{"a", "b", "c", "d"} {
				files = append(files, file(name, &source{size: 2000 * hB, rate: 38 * hB, device: slowShare}))
			}
			_, err := r.write(o, files...)
			r.ok(err)
			if started == 0 || len(said) < 60 {
				t.Fatalf("it started with %d, after %d reports", started, len(said))
			}
			if first := said[0]; first.Starts != 0 && tt.known || first.Room <= tt.total {
				t.Errorf("at first: %+v", first)
			}
			for _, b := range said {
				if !tt.known && b.Starts != 0 {
					t.Fatalf("nobody knows how much comes, and it says %+v", b)
				}
				if off := b.Starts - started; b.Starts != 0 && (off > started/20 || off < -started/20) {
					t.Fatalf("it says %+v, and the tape started with %d", b, started)
				}
			}
			if last := said[len(said)-1]; tt.known && last.Starts == 0 {
				t.Errorf("it never said when the tape starts: %+v", last)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// A source that does not answer is told after a minute, with the moment since when, and no longer than
// it lasts. A full buffer, on which the reader waits, is something else.
func TestQuietSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		hangs := &source{size: 50 * kB}
		from := time.Now() // the time in the test stands still until the source hangs
		hangs.at = map[int]func() error{30 * kB: func() error { time.Sleep(100 * time.Second); return nil }}
		var quiet []time.Time
		var at []time.Duration
		o := Options{Buffer: 20 * kB, Block: kB, Progress: func(p Progress) {
			if !p.Quiet.IsZero() {
				quiet, at = append(quiet, p.Quiet), append(at, time.Since(from))
			}
		}}
		_, err := r.write(o, file("a", hangs))
		r.ok(err)
		if len(quiet) == 0 {
			t.Fatal("nobody has said that the source is quiet")
		}
		if d := quiet[0].Sub(from).Abs(); d > time.Second || at[0] < QuietAfter || at[0] > QuietAfter+2*time.Second || at[len(at)-1] > 101*time.Second {
			t.Errorf("it was quiet from %v on, told from %v to %v", quiet[0].Sub(from), at[0], at[len(at)-1])
		}
		r.ok(r.volume.Unmount())
	})
}
