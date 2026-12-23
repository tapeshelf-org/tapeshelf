package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

const (
	slowShare = 7 // a device
	fastShare = 8
)

func staging(t *testing.T) Options {
	o := small()
	o.Staging, o.StageBelow = t.TempDir(), 47*kB
	return o
}

func slow(size int) *source { return &source{size: size, rate: 18 * kB, device: slowShare} }

// know lets the pipeline find out how fast a share is.
func (r *rig) know(device uint64, rate int) {
	r.p.rates.add(device, rate*5, time.Second)
	for range 4 {
		r.p.rates.add(device, 0, time.Second)
	}
}

// knowDisk does the same for the disk of the staging folder.
func (r *rig) knowDisk(device uint64, rate int) {
	r.p.disks.add(device, rate*181, time.Second)
	for range 180 {
		r.p.disks.add(device, 0, time.Second)
	}
}

func (r *rig) empty(dir string) {
	r.Helper()
	entries, err := os.ReadDir(dir)
	r.ok(err)
	if len(entries) > 0 {
		r.Errorf("the staging folder has %v", entries)
	}
}

func TestSlowSourcesGoThroughStaging(t *testing.T) {
	tests := []struct {
		name   string
		rate   int
		below  int64
		staged bool
	}{
		{"below the threshold", 46 * kB, 47 * kB, true},
		{"at the threshold", 47 * kB, 47 * kB, false},
		{"above the threshold", 108 * kB, 47 * kB, false},
		{"without a threshold", 1 * kB, 0, false},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, tt.rate)
			o := staging(t)
			o.StageBelow = tt.below
			s := func() *source { return &source{size: 150 * kB, rate: float64(tt.rate), device: slowShare} }
			// Not even a crash leaves anything, from the first byte on. Before that, the empty file has
			// a name for a moment, and a report can come just then.
			var used atomic.Bool
			r.p.spool = func(f *os.File, p []byte, at int64) (int, error) {
				used.Store(true)
				r.empty(o.Staging)
				return f.WriteAt(p, at)
			}
			o.Progress = func(Progress) {
				if used.Load() || !tt.staged {
					r.empty(o.Staging)
				}
			}
			stats, err := r.write(o, file("a", s()), file("b", s()), file("c", s()))
			r.ok(err)
			for _, result := range r.results {
				if result.Err != nil || result.Staged != tt.staged || result.NotStaged != nil {
					t.Errorf("%+v, want staged = %t", result, tt.staged)
				}
			}
			if tt.staged && r.volume.longest() > time.Millisecond {
				t.Errorf("the tape waited for %v, but everything was in staging", r.volume.longest())
			}
			if tt.staged && stats.Stops+stats.Refills != 0 {
				t.Errorf("%+v", stats)
			}
			if used.Load() != tt.staged {
				t.Errorf("something was written to the staging folder: %t", used.Load())
			}
			r.check()
			r.empty(o.Staging)
			r.ok(r.volume.Unmount())
		})
	}
}

// Nobody knows how fast a share is before its first file. The rest of the file still goes the
// other way, and nothing is read twice.
func TestSlowSourceIsFoundOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := staging(t)
		o.Buffer = 100 * kB
		first := slow(500 * kB)
		_, err := r.write(o, file("small", slow(10*kB)), file("big", first), file("fast", &source{size: 100 * kB, device: fastShare}),
			file("next", slow(20*kB)))
		r.ok(err)
		r.want("small: ok", "big: ok (staged)", "fast: ok", "next: ok (staged)")
		if first.opened != 1 || first.read != 500*kB {
			t.Errorf("the first file was opened %d times, and %d bytes were read", first.opened, first.read)
		}
		r.check()

		// The next call knows it.
		again := slow(100 * kB)
		_, err = r.write(o, file("again", again))
		r.ok(err)
		if again.opened != 1 || !r.results[4].Staged {
			t.Errorf("opened %d times, result %+v", again.opened, r.results[4])
		}

		// But not for ever.
		time.Sleep(forgetAfter + time.Second)
		if r.p.rates.below(slowShare, 47*kB) {
			t.Error("a speed from long ago still counts")
		}
		r.ok(r.volume.Unmount())
	})
}

// A disk that has to spin up first is not slow.
func TestSpinUpIsNotSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		o := staging(t)
		o.Buffer = 600 * kB
		_, err := r.write(o, file("a", &source{size: 900 * kB, rate: 108 * kB, device: slowShare,
			at: map[int]func() error{0: func() error { time.Sleep(15 * time.Second); return nil }}}))
		r.ok(err)
		r.want("a: ok")
		r.ok(r.volume.Unmount())
	})
}

// Files are collected up to the limit. Then the tape gets all of them, and more as long as the
// folder is filled quickly enough.
func TestStagingIsFilledToTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		d := r.onDisk(1e9)
		o := staging(t)
		o.StagingLimit = 100 * kB
		var files []File
		for i, size := range []int{40, 40, 40, 40, 150, 10, 0} {
			files = append(files, file(fmt.Sprint(i), slow(size*kB)))
		}
		stats, err := r.write(o, files...)
		r.ok(err)
		// The tape runs for 100·140/(140−18) = 115 kB, and what is in memory.
		if stats.Refills != 2 || stats.Stops != 0 {
			t.Errorf("%+v, want 2 refills", stats)
		}
		if d.size > o.StagingLimit || d.size < 95*kB {
			t.Errorf("%d bytes were in staging", d.size)
		}
		for _, result := range r.results {
			if !result.Staged || result.Err != nil {
				t.Errorf("%+v", result)
			}
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestStagingIsNotPossible(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(r *rig, o *Options)
		why     string
	}{
		{"not configured", func(r *rig, o *Options) { o.Staging = "" }, "there is no staging folder"},
		{"missing", func(r *rig, o *Options) { o.Staging = filepath.Join(o.Staging, "no") }, "no such file"},
		{"no room", func(r *rig, o *Options) {
			r.p.space = func(*os.File) (int64, error) { return 63 * kB, nil }
		}, "no room for 64000 bytes"},
		{"same disk", func(r *rig, o *Options) {
			info, err := os.Stat(o.Staging)
			r.ok(err)
			r.p.rates.byDevice[deviceOf(info)] = r.p.rates.byDevice[slowShare]
		}, "same disk"},
		{"slow itself", func(r *rig, o *Options) {
			info, err := os.Stat(o.Staging)
			r.ok(err)
			r.knowDisk(deviceOf(info), 20*kB)
		}, "too slow itself"},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 18*kB)
			o := staging(t)
			tt.prepare(r, &o)
			s := slow(100 * kB)
			if tt.name == "same disk" {
				info, err := os.Stat(o.Staging)
				r.ok(err)
				s.device = deviceOf(info)
			}
			_, err := r.write(o, file("a", s))
			r.ok(err)
			r.want("a: ok")
			if why := r.results[0].NotStaged; why == nil || !strings.Contains(why.Error(), tt.why) {
				t.Errorf("not staged: %v, want %q", why, tt.why)
			}
			r.check()
			r.ok(r.volume.Unmount())
		})
	}
}

// Another program fills the disk while a file is copied, or the disk breaks. What could not be
// written is still in memory, so the file goes on from there, and is not read again.
func TestStagingFillsUp(t *testing.T) {
	for _, tt := range []struct {
		name  string
		err   error
		times int    // how often it fails
		after string // what happens to the next file
		why   string // the rest of b is not staged
	}{
		{"full for a moment", syscall.ENOSPC, 1, "c: ok (staged)", ""},
		{"full", syscall.ENOSPC, 2, "c: ok (staged)", "no space"},
		{"broken", syscall.EIO, 1, "c: ok", "input/output"},
	} {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 18*kB)
			o := staging(t)
			o.Meter = &Meter{}
			writes := 0
			r.p.spool = func(f *os.File, p []byte, at int64) (int, error) {
				if writes++; writes >= 60 && writes < 60+tt.times {
					return 0, tt.err
				}
				return f.WriteAt(p, at)
			}
			b := slow(50 * kB)
			_, err := r.write(o, file("a", slow(30*kB)), file("b", b), file("c", slow(20*kB)))
			r.ok(err)
			r.want("a: ok (staged)", "b: ok (staged)", tt.after)
			why := r.results[1].NotStaged
			if b.opened != 1 || (why != nil) != (tt.why != "") || why != nil && !strings.Contains(why.Error(), tt.why) {
				t.Errorf("b was opened %d times, not staged: %v", b.opened, why)
			}
			if f := o.Meter.Take()[""]; tt.why != "" && f.Refused < 20*kB || f.Staged+f.Refused != 100*kB {
				t.Errorf("%+v", f)
			}
			r.check()
			r.empty(o.Staging)
			r.ok(r.volume.Unmount())
		})
	}
}

func TestErrorsWhileStaging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		broken, changed := slow(30*kB), slow(30*kB)
		broken.at = map[int]func() error{20 * kB: func() error { return syscall.EIO }}
		changed.end = ErrChanged
		_, err := r.write(staging(t), file("a", slow(10*kB)), file("b", broken), file("c", changed), file("d", slow(10*kB)))
		r.ok(err)
		r.want("a: ok (staged)", "b: the source is unreachable (staged)", "c: the file has changed (staged)", "d: ok (staged)")
		if r.results[1].Lost+r.results[2].Lost > 0 {
			t.Error("a file that failed on the way to staging has cost space on the tape")
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// The bytes that the tape gets are hashed, and must be those of the source.
func TestStagingDamagesAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		r.p.spool = func(f *os.File, p []byte, at int64) (int, error) {
			if at == 120*kB {
				p = slices.Clone(p)
				p[17] ^= 1
			}
			return f.WriteAt(p, at)
		}
		_, err := r.write(staging(t), file("a", slow(100*kB)), file("b", slow(100*kB)), file("c", slow(10*kB)))
		r.ok(err)
		r.want("a: ok (staged)", "b: the staging folder failed (staged)", "c: ok (staged)")
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestStalledWhileStaging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		dead := make(chan struct{})
		hangs := slow(50 * kB)
		hangs.at = map[int]func() error{30 * kB: func() error { <-dead; return nil }}
		o := staging(t)
		var spool *os.File
		r.p.spool = func(f *os.File, p []byte, at int64) (int, error) {
			spool = f
			return f.WriteAt(p, at)
		}
		_, err := r.write(o, file("a", &source{size: 10 * kB}), file("b", slow(20*kB)), file("c", hangs))
		if !errors.Is(err, ErrUnreachable) {
			t.Errorf("Write = %v", err)
		}
		// b was complete in staging.
		r.want("a: ok", "b: ok (staged)", "c: the source is unreachable (staged)")
		if info, err := spool.Stat(); err != nil || info.Size() != 0 {
			t.Errorf("staging still has the files while the share hangs: %v, %v", info, err)
		}
		r.empty(o.Staging)
		r.check()
		close(dead)
		time.Sleep(time.Second)
		if _, err := spool.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("the file in staging is still open: %v", err)
		}
		r.ok(r.volume.Unmount())
	})
}

func TestStopAndCancelWhileStaging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := staging(t)
		begin := time.Now()
		var phases []Phase
		o.Progress = func(p Progress) { phases = append(phases, p.Phase) }
		o.Stop = func() bool { return time.Since(begin) > 5*time.Second }
		_, err := r.write(o, file("a", slow(900*kB)))
		if err != ErrStopped || time.Since(begin) > 7*time.Second {
			t.Errorf("Write = %v after %v", err, time.Since(begin))
		}
		if !slices.Contains(phases, Staging) {
			t.Errorf("phases = %v", phases)
		}
		r.empty(o.Staging)
		r.ok(r.volume.Unmount())
	})
}

// A process can be killed between creating the file and removing its name.
func TestLeftoversInStaging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := staging(t)
		other := filepath.Join(o.Staging, "T007.copy")
		r.ok(os.WriteFile(other, nil, 0o600))
		for _, name := range []string{"tapeshelf-write-1.tmp", "tapeshelf-write-22.tmp"} {
			r.ok(os.WriteFile(filepath.Join(o.Staging, name), []byte("old"), 0o600))
		}
		_, err := r.write(o, file("a", slow(10*kB)))
		r.ok(err)
		r.want("a: ok (staged)")
		r.ok(os.Remove(other)) // was left alone
		r.empty(o.Staging)
		r.ok(r.volume.Unmount())
	})
}
