package pipeline

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// measured are the options for a drive of LTO-5, a thousand times smaller.
func measured(t *testing.T) Options {
	o := staging(t)
	o.Slowest, o.DriveMemory, o.Meter = 47*kB, 256*kB, &Meter{}
	return o
}

func from(mount, name string, s *source) File { return File{Name: name, Source: s, From: mount} }

func near(got, want, within time.Duration) bool { return (got - want).Abs() <= within }

// A source that is always a little too slow never makes the tape wait for a second, and yet
// stops it: the memory of the drive runs empty each 256·47/(47−R) kB, which is 445 for 20 kB per
// second and 1337 for 38. With R at the lowest speed of the drive, it never does.
func TestASteadySourceThatIsTooSlow(t *testing.T) {
	for _, tt := range []struct {
		rate  float64
		stops int
	}{{20 * kB, 7}, {38 * kB, 2}, {44 * kB, 0}, {47 * kB, 0}, {60 * kB, 0}, {200 * kB, 0}} {
		in(t, fmt.Sprintf("%.0f kB per second", tt.rate/kB), func(t *testing.T) {
			r := newRig(t)
			o := measured(t)
			o.StageBelow = 0
			var files []File
			for i := range 3 {
				files = append(files, from("/storage/movies", fmt.Sprint(i), &source{size: 1000 * kB, rate: tt.rate, device: slowShare}))
			}
			stats, err := r.write(o, files...)
			r.ok(err)
			f := o.Meter.Take()["/storage/movies"]
			if f.Stops != stats.Stops || f.Stops != tt.stops || (f.Idle > 0) != (tt.stops > 0) {
				t.Errorf("%d stops, want %d: %+v", f.Stops, tt.stops, f)
			}
			if f.Bytes != 3000*kB || f.Staged+f.Refused != 0 || f.Obstacle != "" || f.Refills != 0 || f.Largest != 1000*kB {
				t.Errorf("%+v", f)
			}
			if read := float64(f.Read) / f.ReadTime.Seconds(); read < tt.rate*0.95 || read > tt.rate*1.05 {
				t.Errorf("read %.0f bytes per second, want %.0f", read, tt.rate)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// A source that is fast on average, but stops for some seconds now and then.
func TestASourceWithGaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := measured(t)
		gap := func() error { time.Sleep(5 * time.Second); return nil }
		s := &source{size: 900 * kB, rate: 130 * kB, device: fastShare, at: map[int]func() error{300 * kB: gap, 600 * kB: gap}}
		stats, err := r.write(o, from("/storage/nas", "a", s))
		r.ok(err)
		f := o.Meter.Take()["/storage/nas"]
		if stats.Stops != 2 || f.Stops != 2 || f.Refused != 0 || !near(f.Idle, 10*time.Second, 2*time.Second) {
			t.Errorf("%+v, %+v", stats, f)
		}
		if speed := float64(f.Read) / f.ReadTime.Seconds(); speed < 47*kB {
			t.Errorf("a source with gaps counts as slow: %.0f", speed)
		}
		if !near(f.Took, 17*time.Second, 2*time.Second) {
			t.Errorf("it took %v", f.Took)
		}
		r.ok(r.volume.Unmount())
	})
}

// What is meant is no stop: the time before the first file, a sync, which is in the function
// done, a share that is gone, and what comes after the last file.
func TestWhatIsNoStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := measured(t)
		o.StallAfter = 3 * time.Second
		wait := func(d time.Duration) map[int]func() error {
			return map[int]func() error{0: func() error { time.Sleep(d); return nil }}
		}
		files := []File{
			from("/a", "late", &source{size: 100 * kB, device: fastShare, at: wait(2 * time.Second)}),
			from("/a", "b", &source{size: 100 * kB, device: fastShare}),
			from("/b", "hangs", &source{size: 100 * kB, device: slowShare, at: wait(time.Minute)}),
		}
		_, err := r.p.Write(t.Context(), r.volume, func(yield func(File) bool) {
			for _, f := range files {
				if !yield(f) {
					return
				}
			}
			time.Sleep(10 * time.Second) // the list ends late
		}, o, func(result Result) error {
			if result.File.Name == "late" {
				time.Sleep(30 * time.Second) // a sync
			}
			return result.Err
		})
		if !errors.Is(err, ErrUnreachable) {
			t.Error(err)
		}
		flows := o.Meter.Take()
		for source, f := range flows {
			if f.Stops+f.Refills != 0 || f.Idle != 0 {
				t.Errorf("%s: %+v", source, f)
			}
		}
		if took := flows["/a"].Took; flows["/a"].Bytes != 200*kB || took > 10*time.Second {
			t.Errorf("the syncs and the time before the first file count: %+v", flows["/a"])
		}
		time.Sleep(time.Minute) // until the read that hangs has ended
		r.ok(r.volume.Unmount())
	})
}

// A sync takes some seconds, and the memory of the drive is full again after it. So a source that
// is a little too slow stops the tape only if it goes on for long without one.
func TestASyncFillsTheMemoryOfTheDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := measured(t)
		o.StageBelow = 0
		for _, tt := range []struct {
			sync  time.Duration
			stops int
		}{{1100 * time.Millisecond, 0}, {0, 3}} {
			var files []File
			for i := range 12 { // each takes 95 of the 256 kB
				files = append(files, from("/a", fmt.Sprint(tt.sync, i), &source{size: 400 * kB, rate: 38 * kB, device: slowShare}))
			}
			_, err := r.p.Write(t.Context(), r.volume, slices.Values(files), o, func(result Result) error {
				time.Sleep(tt.sync)
				return result.Err
			})
			r.ok(err)
			if f := o.Meter.Take()["/a"]; f.Stops != tt.stops {
				t.Errorf("with a sync of %v: %d stops, want %d", tt.sync, f.Stops, tt.stops)
			}
		}
		r.ok(r.volume.Unmount())
	})
}

// One stop for each filled buffer is meant, and has a number of its own.
func TestRefillsAreCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := measured(t)
		o.StagingLimit = 100 * kB
		var files []File
		for i := range 10 {
			files = append(files, from("/slow", fmt.Sprint(i), slow(50*kB)))
		}
		_, err := r.write(o, files...)
		r.ok(err)
		f := o.Meter.Take()["/slow"]
		// 500 kB in batches of 100, and the first one is before the first file.
		if f.Refills != 4 || f.Stops != 0 || f.Staged != f.Bytes || f.Bytes != 500*kB || f.Cramped != 0 || f.Spooled != 500*kB {
			t.Errorf("%+v", f)
		}
		if f.Filling < 10*time.Second || f.Filling > 23*time.Second { // 4 times 100 kB, less while the tape writes
			t.Errorf("filling took %v", f.Filling)
		}
		r.ok(r.volume.Unmount())
	})
}

// With less room on the disk than the limit, it is emptied more often.
func TestACrampedStagingFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := measured(t)
		r.p.space = func(f *os.File) (int64, error) {
			info, err := f.Stat()
			if err != nil {
				return 0, err
			}
			return 120*kB - info.Size(), nil
		}
		var files []File
		for i := range 6 {
			files = append(files, from("/slow", fmt.Sprint(i), slow(50*kB)))
		}
		_, err := r.write(o, files...)
		r.ok(err)
		if f := o.Meter.Take()["/slow"]; f.Refills != 2 || f.Cramped != 2 || f.Staged != 300*kB {
			t.Errorf("%+v", f)
		}
		r.ok(r.volume.Unmount())
	})
}

// Every reason why a slow source goes to the tape directly, and the tape stops for it.
func TestObstacles(t *testing.T) {
	for _, tt := range []struct {
		name    string
		want    Obstacle
		prepare func(r *rig, o *Options, s *source)
	}{
		{"not configured", NoFolder, func(r *rig, o *Options, s *source) { o.Staging = "" }},
		{"missing", NoFolder, func(r *rig, o *Options, s *source) { o.Staging = filepath.Join(o.Staging, "no") }},
		{"no room", NoRoom, func(r *rig, o *Options, s *source) {
			r.p.space = func(*os.File) (int64, error) { return 63 * kB, nil }
		}},
		{"same disk", SameDisk, func(r *rig, o *Options, s *source) { s.device = r.deviceOf(o.Staging); r.know(s.device, 18*kB) }},
		{"slow disk", SlowDisk, func(r *rig, o *Options, s *source) { r.knowDisk(r.deviceOf(o.Staging), 20*kB) }},
		{"not writable", Unusable, func(r *rig, o *Options, s *source) {
			r.p.spool = func(*os.File, []byte, int64) (int, error) { return 0, os.ErrPermission }
		}},
	} {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 18*kB)
			o := measured(t)
			s := slow(900 * kB)
			tt.prepare(r, &o, s)
			_, err := r.write(o, from("/slow", "a", s))
			r.ok(err)
			if f := o.Meter.Take()["/slow"]; f.Obstacle != tt.want || f.Refused != 900*kB || f.Bytes != f.Refused || f.Stops == 0 {
				t.Errorf("%+v, want %s", f, tt.want)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

func (r *rig) deviceOf(dir string) uint64 {
	info, err := os.Stat(dir)
	r.ok(err)
	return deviceOf(info)
}

// The tape has the beginning of the file already when the share turns out to be slow. The rest of
// it goes through the folder, and the tape waits for it once.
func TestFoundLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := measured(t)
		o.Buffer = 20 * kB
		a := slow(500 * kB)
		stats, err := r.write(o, from("/slow", "a", a), from("/slow", "b", slow(50*kB)))
		r.ok(err)
		r.want("a: ok (staged)", "b: ok (staged)")
		if f := o.Meter.Take()["/slow"]; f.Obstacle != "" || f.Refused != 0 || f.Staged < 480*kB || f.Staged > 500*kB || f.Refills != 1 || f.Stops > 0 {
			t.Errorf("%+v", f)
		}
		if stats.Refills != 1 || a.opened != 1 || a.read != 500*kB {
			t.Errorf("%+v, opened %d times, read %d", stats, a.opened, a.read)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// File.Stage sends a file through the staging folder whatever the speed is, also if slow
// sources go directly.
func TestAlwaysThroughStaging(t *testing.T) {
	for _, below := range []int64{0, 47 * kB} {
		in(t, fmt.Sprint(below), func(t *testing.T) {
			r := newRig(t)
			o := measured(t)
			o.StageBelow = below
			r.know(fastShare, 130*kB)
			s := func() *source { return &source{size: 50 * kB, rate: 130 * kB, device: fastShare} }
			a, b := from("/fast", "a", s()), from("/other", "b", s())
			a.Stage = true
			_, err := r.write(o, a, b)
			r.ok(err)
			r.want("a: ok (staged)", "b: ok")
			flows := o.Meter.Take()
			if flows["/fast"].Staged != 50*kB || flows["/other"].Staged != 0 || flows["/other"].Refused != 0 {
				t.Errorf("%+v", flows)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// Take forgets, so nothing counts twice.
func TestTake(t *testing.T) {
	var m Meter
	m.add("/a", Flow{Bytes: 5, Stops: 1, Obstacle: NoRoom, Largest: 5, Took: time.Second})
	m.add("/a", Flow{Bytes: 2, Idle: time.Second, Largest: 2})
	m.add("/b", Flow{Refills: 1})
	want := map[string]Flow{"/a": {Bytes: 7, Stops: 1, Idle: time.Second, Obstacle: NoRoom, Largest: 5, Took: time.Second}, "/b": {Refills: 1}}
	if first := m.Take(); !maps.Equal(first, want) {
		t.Errorf("%+v", first)
	}
	if again := m.Take(); len(again) != 0 {
		t.Errorf("again: %+v", again)
	}
	var none *Meter
	none.add("/a", Flow{Bytes: 1})
}

func TestTheMemoryOfADrive(t *testing.T) {
	for g := tape.Generation(5); g <= 10; g++ {
		if g.Memory() < 2*g.Slowest() {
			t.Errorf("%s: a memory of %d bytes does not last for two seconds", g.Printed(), g.Memory())
		}
	}
}
