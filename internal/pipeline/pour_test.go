package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"golang.org/x/sys/unix"
)

// Chunks never lie on each other and never beyond the limit, also if the limit changes and files
// are taken out again, and the room is used.
func TestTheSpoolInCircles(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	s := &spool{}
	type region struct{ at, end int64 }
	var in []region
	var items []*item
	most, full := int64(0), 0
	for range 100_000 {
		limit := int64(1000)
		if random.IntN(3) == 0 {
			limit = max(700, s.size) // the disk has no more room
		}
		switch n := random.IntN(100); {
		case n < 55:
			size := int64(random.IntN(90))
			at, ok := s.place(size, limit)
			if !ok {
				full++
				if s.bytes < 700-2*90 { // it can still be in the circle of the smaller limit
					t.Fatalf("no room for %d, although only %d are in use", size, s.bytes)
				}
				continue
			}
			r := region{at, at + size}
			if size > 0 && (r.end > limit || slices.ContainsFunc(in, func(o region) bool { return o.at < r.end && r.at < o.end && o.at < o.end })) {
				t.Fatalf("%v is over %v", r, in)
			}
			if len(items) == 0 || random.IntN(4) == 0 {
				items = append(items, &item{})
			}
			in = append(in, r)
			s.push(chunk{item: items[len(items)-1], at: at, size: size, files: 1})
		case s.chunks.len() > 0:
			s.pop()
			in = in[1:]
		}
		most = max(most, s.bytes)
		sum := int64(0)
		for _, r := range in {
			sum += r.end - r.at
		}
		if sum != s.bytes || s.files != len(in) || s.size > 1000 {
			t.Fatalf("%d bytes and %d files, want %d and %d", s.bytes, s.files, sum, len(in))
		}
	}
	if most < 950 || full < 100 {
		t.Errorf("at most %d of 1000 bytes were in use, and it was full %d times", most, full)
	}
}

// disk is the disk of the staging folder. The system keeps some of what is written in memory, and
// the disk writes it later, or in turns with what is read.
type disk struct {
	rate float64

	mu   sync.Mutex
	owed time.Duration // what it still has to write
	last time.Time
	size int64 // of the file at most
	// turns is how often it has changed between reading and writing.
	turns int
	read  bool
}

func (r *rig) onDisk(rate float64) *disk {
	d := &disk{rate: rate, last: time.Now()}
	r.p.spool = func(f *os.File, p []byte, at int64) (int, error) {
		d.size = max(d.size, at+int64(len(p)))
		time.Sleep(d.write(d.takes(p)))
		return f.WriteAt(p, at)
	}
	r.p.unspool = func(f *os.File, p []byte, at int64) (int, error) {
		time.Sleep(d.reads(d.takes(p)))
		return f.ReadAt(p, at)
	}
	return d
}

func (d *disk) takes(p []byte) time.Duration {
	return time.Duration(float64(len(p)) / d.rate * float64(time.Second))
}

// turn lets the disk write while nobody reads.
func (d *disk) turn(read bool) {
	now := time.Now()
	if d.last.Before(now) {
		d.owed = max(0, d.owed-now.Sub(d.last))
		d.last = now
	}
	if d.read != read {
		d.turns++
		d.read = read
	}
}

func (d *disk) write(takes time.Duration) (wait time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turn(false)
	d.owed += takes
	return max(0, d.owed-time.Second)
}

func (d *disk) reads(takes time.Duration) (wait time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turn(true)
	wait = takes + min(takes, d.owed)
	d.owed -= min(takes, d.owed)
	d.last = d.last.Add(wait) // it does not write more meanwhile
	return wait
}

// hB is a hundred bytes, which stand for a megabyte: the tape holds 150 MB here.
const hB = 100

// spooled are the options for a share of 38 MB/s, a buffer of 2 GB in memory and one of 10 GB on a
// disk.
func spooled(t *testing.T) Options {
	return Options{
		Buffer: 2000 * hB, Block: 10 * hB, StallAfter: time.Minute, StageBelow: 47 * hB, Staging: t.TempDir(), StagingLimit: 10_000 * hB,
		Slowest: 47 * hB, DriveMemory: 256 * hB, Meter: &Meter{},
	}
}

// A disk that can do both at once is filled while it is emptied. One that gives less than the
// drive needs while it is written goes over to turns, before the tape stops for that, and stays
// there. So it is never worse than in turns from the beginning.
func TestTheDiskDoesWhatItCan(t *testing.T) {
	const total, rate = 80_000 * hB, 38 * hB
	at := func(rate float64) time.Duration { return time.Duration(total / rate * float64(time.Second)) }
	reading := at(rate)
	for _, tt := range []struct {
		name    string
		disk    float64
		refills int
		most    time.Duration
		inTurns bool
	}{
		{"a fast one", 400 * hB, 5, reading + reading/10, false},      // 80 GB in runs of 13.7
		{"just fast enough", 90 * hB, 3, reading + reading/10, false}, // it gives the drive 52 MB/s, so a run has 37 GB
		{"too slow for both", 80 * hB, 7, reading + at(80*hB), true},  // in runs of 10 GB
		{"barely fast enough for one", 50 * hB, 7, reading + at(50*hB), true},
	} {
		in(t, tt.name, func(t *testing.T) {
			r := newRigOn(t, 150e6)
			r.know(slowShare, rate)
			d := r.onDisk(tt.disk)
			o := spooled(t)
			var files []File
			for i := range 20 {
				files = append(files, from("/slow", fmt.Sprint(i), &source{size: total / 20, rate: rate, device: slowShare}))
			}
			begin := time.Now()
			stats, err := r.write(o, files...)
			took := time.Since(begin)
			r.ok(err)
			if stats.Stops != 0 || stats.Refills > tt.refills || took > tt.most {
				t.Errorf("%+v in %s, want %d refills and no stop in %s: %+v", stats, took, tt.refills, tt.most, o.Meter.Take())
			}
			// In turns, the disk changes its work twice for each run, after the trial.
			if inTurns := d.turns < 1000; inTurns != tt.inTurns {
				t.Errorf("the disk has changed between reading and writing %d times", d.turns)
			}
			if d.size > o.StagingLimit {
				t.Errorf("the file had %d bytes, more than the limit", d.size)
			}
			r.check()
			r.empty(o.Staging)

			// The next call knows it, or tries it again for some seconds if that was an hour ago.
			most := 10
			if took > forgetAfter {
				most = 100
			}
			if d.turns = 0; tt.inTurns {
				r.results = nil
				_, err = r.write(o, from("/slow", "again", &source{size: 2 * int(o.StagingLimit), rate: rate, device: slowShare}))
				r.ok(err)
				if d.turns > most {
					t.Errorf("the next call has tried it again: %d turns", d.turns)
				}
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// A disk that is too slow even for one thing is found out, and not used for the next files.
func TestTheDiskIsTooSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRigOn(t, 150e6)
		r.know(slowShare, 38*hB)
		r.onDisk(20 * hB)
		o := spooled(t)
		var files []File
		for i := range 10 {
			files = append(files, from("/slow", fmt.Sprint(i), &source{size: 4000 * hB, rate: 38 * hB, device: slowShare}))
		}
		_, err := r.write(o, files...)
		r.ok(err)
		if f := o.Meter.Take()["/slow"]; f.Obstacle != SlowDisk || f.Refused < f.Bytes/2 {
			t.Errorf("%+v", f)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// A file that is larger than the buffer goes through it, and the files keep their order.
func TestAFileLargerThanTheSpool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		d := r.onDisk(1e9)
		o := staging(t)
		o.StagingLimit = 100 * kB
		_, err := r.write(o, file("a", slow(10*kB)), file("b", slow(450*kB+7)), file("c", slow(0)), file("d", slow(10*kB)))
		r.ok(err)
		r.want("a: ok (staged)", "b: ok (staged)", "c: ok (staged)", "d: ok (staged)")
		if d.size > o.StagingLimit || d.size < o.StagingLimit*9/10 {
			t.Errorf("the file had %d bytes", d.size)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// A file can fail while the tape has its beginning already, with files behind it in the spool.
func TestAFileFailsOnItsWay(t *testing.T) {
	for _, tt := range []struct {
		name string
		fail func(*source)
		want string
		lost bool
	}{
		{"it has changed", func(s *source) { s.end = ErrChanged }, "b: the file has changed (staged)", true},
		{"it cannot be read", func(s *source) { s.at = map[int]func() error{300 * kB: func() error { return syscall.EIO }} }, "b: the source is unreachable (staged)", true},
		{"it fails before the tape has it", func(s *source) { s.at = map[int]func() error{50 * kB: func() error { return syscall.EIO }} }, "b: the source is unreachable (staged)", false},
	} {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 18*kB)
			o := staging(t)
			o.StagingLimit = 100 * kB
			b := slow(310 * kB)
			tt.fail(b)
			read := 0
			r.p.unspool = func(f *os.File, p []byte, at int64) (int, error) { read += len(p); return f.ReadAt(p, at) }
			_, err := r.write(o, file("a", slow(30*kB)), file("b", b), file("c", slow(150*kB)))
			r.ok(err)
			r.want("a: ok (staged)", tt.want, "c: ok (staged)")
			if lost := r.results[1].Lost; (lost > 0) != tt.lost {
				t.Errorf("%d bytes of the tape are lost", lost)
			}
			if !tt.lost && read != 180*kB {
				t.Errorf("%d bytes were read from the spool, also those that nobody needs", read)
			}
			r.check()
			r.ok(r.volume.Unmount())
		})
	}
}

// The power goes off, the tape is full, or the call is cancelled, while one part of the buffer is
// written to the tape and another one is filled. What was synced is there, what has a Result was in
// its order, and the rest can be written by the next call.
func TestAnEndInTheMiddleOfBoth(t *testing.T) {
	for _, name := range []string{"power", "full", "cancelled"} {
		in(t, name, func(t *testing.T) {
			capacity := int64(1.5e9)
			if name == "full" {
				capacity = 330 * kB
			}
			r := newRigOn(t, capacity)
			r.know(slowShare, 18*kB)
			d := r.onDisk(1e9)
			o := staging(t)
			o.StagingLimit = 100 * kB
			var files []File
			for i := range 20 {
				files = append(files, file(fmt.Sprintf("%02d", i), slow(25*kB)))
			}
			if name == "power" {
				r.drive.PowerOffAfter(330 * kB)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			synced := 0
			_, err := r.p.Write(ctx, r.volume, slices.Values(files), o, func(result Result) error {
				r.ok(r.done(result))
				if len(r.results) == 6 {
					r.ok(r.volume.Sync())
					synced = 6
				}
				if name == "cancelled" && len(r.results) == 13 {
					cancel()
				}
				return nil
			})
			if d.turns < 10 {
				t.Errorf("the disk was not filled while it was emptied: %d turns", d.turns)
			}
			r.empty(o.Staging)
			for i, result := range r.results {
				if result.File != files[i] || result.Err != nil {
					t.Errorf("result %d is %+v", i, result)
				}
			}
			had := len(r.results)
			if had < 9 || had > 13 {
				t.Errorf("%d files have a result", had)
			}
			switch name {
			case "power":
				if !errors.Is(err, tape.ErrDriveGone) {
					t.Error(err)
				}
				_ = r.volume.Unmount()
				r.drive.PowerOn()
				r.ok(r.drive.Load(t.Context()))
				r.mount()
				listed, err := r.volume.List(t.Context())
				r.ok(err)
				if len(listed) != synced {
					t.Errorf("%d files are on the tape, want the %d of the last sync", len(listed), synced)
				}
				r.results, had = r.results[:synced], synced
			case "full":
				if !errors.Is(err, tape.ErrNoSpace) {
					t.Error(err)
				}
				r.check()
				r.ok(r.volume.Unmount())
				return
			}
			_, err = r.write(o, files[had:]...)
			r.ok(err)
			if len(r.results) != len(files) {
				t.Errorf("%d results", len(r.results))
			}
			r.check()
			r.ok(r.volume.Unmount())
		})
	}
}

// When the user pauses the job in the middle of a file that waits in the spool, only the rest of
// that file is awaited, and not until the spool is full.
func TestStopInAFileThatIsCollected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := staging(t)
		o.StagingLimit = 400 * kB
		begin, wanted := time.Now(), time.Duration(0)
		o.Progress = func(p Progress) {
			if wanted == 0 && p.Phase == Staging && p.Bytes > 0 { // it is collected again
				wanted = time.Since(begin)
			}
		}
		o.Stop = func() bool { return wanted > 0 }
		_, err := r.write(o, file("a", slow(480*kB)), file("b", slow(900*kB)))
		if err != ErrStopped {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok (staged)")
		// The tape gets 459 kB in one run, and the rest of a takes a second. To fill the spool
		// takes 22, and the memory 4.
		if took := time.Since(begin) - wanted; wanted == 0 || took > 3*time.Second {
			t.Errorf("it took %s after %s", took, wanted)
		}
		r.check()
		r.empty(o.Staging)
		r.ok(r.volume.Unmount())
	})
}

// The disk of the staging folder stops answering.
func TestTheDiskHangs(t *testing.T) {
	for _, reading := range []bool{false, true} {
		in(t, fmt.Sprint("reading ", reading), func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 18*kB)
			o := staging(t)
			o.StagingLimit = 100 * kB
			dead, n := make(chan struct{}), 0
			hang := func() {
				if n++; n == 150 {
					<-dead
				}
			}
			if reading {
				r.p.unspool = func(f *os.File, p []byte, at int64) (int, error) { hang(); return f.ReadAt(p, at) }
			} else {
				r.p.spool = func(f *os.File, p []byte, at int64) (int, error) { hang(); return f.WriteAt(p, at) }
			}
			var files []File
			for i := range 10 {
				files = append(files, file(fmt.Sprint(i), slow(40*kB)))
			}
			_, err := r.write(o, files...)
			if !errors.Is(err, ErrStaging) {
				t.Errorf("Write = %v", err)
			}
			if last := r.results[len(r.results)-1]; !errors.Is(last.Err, ErrStaging) {
				t.Errorf("%q", r.summary())
			}
			r.check()
			if _, err := r.write(o, files[9]); !errors.Is(err, ErrUnreachable) {
				t.Errorf("the next call has begun: %v", err)
			}
			close(dead)
			time.Sleep(time.Second)
			r.results = nil
			_, err = r.write(o, files[9])
			r.ok(err)
			r.want("9: ok (staged)")
			r.empty(o.Staging)
			r.ok(r.volume.Unmount())
		})
	}
}

// What was written cannot be read again.
func TestTheDiskForgetsAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 18*kB)
		o := staging(t)
		n := 0
		r.p.unspool = func(f *os.File, p []byte, at int64) (int, error) {
			if n++; n == 70 {
				return 0, syscall.EIO
			}
			return f.ReadAt(p, at)
		}
		_, err := r.write(o, file("a", slow(50*kB)), file("b", slow(50*kB)), file("c", slow(50*kB)))
		r.ok(err)
		r.want("a: ok (staged)", "b: the staging folder failed (staged)", "c: ok (staged)")
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// Many small files fill the spool like a few large ones, and only what has very many files ends it
// before, because their names are in memory.
func TestSmallFilesFillTheSpool(t *testing.T) {
	for _, tt := range []struct {
		name    string
		files   int // in each pack
		refills int
	}{{"files", 0, 3}, {"packs", mostFiles / 100, 19}} {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			r.know(slowShare, 1*kB)
			o := measured(t)
			o.StagingLimit = 10 * kB
			o.Buffer = 2 * block
			var files []File
			for i := range 2000 {
				f := from("/slow", fmt.Sprintf("%05d", i), &source{size: 20, rate: 1 * kB, device: slowShare})
				f.Files = tt.files
				files = append(files, f)
			}
			stats, err := r.write(o, files...)
			r.ok(err)
			if stats.Refills != tt.refills || stats.Stops > 0 || len(r.results) != len(files) {
				t.Errorf("%+v, want %d refills: %+v", stats, tt.refills, o.Meter.Take())
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// If it is known how much comes, the tape begins when the rest comes in time, and not when the
// spool is full or the source is read.
func TestTheLastRunBeginsInTime(t *testing.T) {
	for _, tt := range []struct {
		name  string
		total int64
		most  float64 // of the time for reading
		least float64
	}{
		{"known", 8000 * hB, 1.1, 1},
		{"not known", 0, 1.3, 1.2},
		{"more than there is", 16_000 * hB, 1.3, 1.2},
		{"less than there is", 4000 * hB, 1.3, 1},
	} {
		in(t, tt.name, func(t *testing.T) {
			r := newRigOn(t, 150e6)
			r.know(slowShare, 38*hB)
			o := spooled(t)
			o.Buffer = 500 * hB
			o.Total, o.Fastest = tt.total, 140*hB
			begin := time.Now()
			stats, err := r.write(o, file("a", &source{size: 5000 * hB, rate: 38 * hB, device: slowShare}), file("b", &source{size: 3000 * hB, rate: 38 * hB, device: slowShare}))
			r.ok(err)
			took := time.Since(begin).Seconds() / (8000. / 38)
			if took > tt.most || took < tt.least || stats.Stops > 0 || stats.Refills > 1 {
				t.Errorf("%.2f times as long as reading, %+v", took, stats)
			}
			r.check()
			r.ok(r.volume.Unmount())
		})
	}
}

// A source whose speed is close to the limit does not go to and fro between the two ways.
func TestASpeedCloseToTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.know(slowShare, 45*kB)
		o := measured(t)
		var files []File
		for i := range 20 {
			rate := 44 * kB
			if i%2 == 1 {
				rate = 55 * kB
			}
			files = append(files, from("/a", fmt.Sprint(i), &source{size: 150 * kB, rate: float64(rate), device: slowShare}))
		}
		_, err := r.write(o, files...)
		r.ok(err)
		if f := o.Meter.Take()["/a"]; f.Staged != 20*150*kB {
			t.Errorf("%+v", f)
		}
		r.ok(r.volume.Unmount())
	})
}

// The disk has a known amount of free room; the setting is much larger. The real reserve
// calculation limits growth, rather than a test double that has already subtracted it.
func TestStagingLeavesOneGBFree(t *testing.T) {
	t.Parallel()
	for _, free := range []int64{999e6, 1e9, 1e9 + 100*kB} {
		t.Run(fmt.Sprint(free), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t)
				r.know(slowShare, 18*kB)
				d := r.onDisk(1e9)
				r.p.space = func(*os.File) (int64, error) {
					return freeSpaceOf(unix.Statfs_t{Bavail: uint64(free - d.size), Bsize: 1}), nil
				}
				o := staging(t)
				o.StagingLimit = 1e9
				_, err := r.write(o, file("a", slow(400*kB)))
				r.ok(err)
				room := max(int64(0), free-1e9)
				if d.size > room {
					t.Errorf("the spool took %d of %d free bytes, leaving less than 1 GB", d.size, free)
				}
				if room > 0 && d.size != room {
					t.Errorf("the spool used %d bytes, want the available %d", d.size, room)
				}
				if result := r.results[0]; result.Err != nil || result.Staged != (room > 0) {
					t.Errorf("%+v", result)
				}
				r.check()
				r.ok(r.volume.Unmount())
				r.empty(o.Staging)
			})
		})
	}
}

// A chunk was written while the spool was abandoned, because the other goroutine at its disk hangs. It
// comes too late, and nobody would ever take it out of the spool, so the hasher must not wait for that.
func TestAChunkForAnAbandonedSpool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		f := newFlow(r.p, staging(t))
		f.spool, f.spooling, f.pouring = &spool{}, true, true
		old, late := &item{File: File{Name: "old"}}, &item{File: File{Name: "late"}}
		r.ok(f.keep(chunk{item: old, size: 1, files: 1, first: true, last: true}))
		f.begin(&f.empty, onStaging)
		f.setCurrent(late)

		f.mu.Lock()
		f.leave(&f.empty)
		f.mu.Unlock()
		if err := f.keep(chunk{item: late, at: 1, size: 1, files: 1, first: true, last: true}); err != errGone {
			t.Errorf("keep = %v", err)
		}
		done := make(chan struct{})
		go func() { f.hash(); close(done) }()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("the hasher waits for ever")
			f.mu.Lock()
			f.ended = true
			f.changed.Broadcast()
			f.mu.Unlock()
			<-done
		}
		p, ok, err := f.tryNext(false)
		if !ok || err != nil || p.item != old || !p.failed || !errors.Is(p.err, ErrStaging) {
			t.Errorf("the file that has waited: %+v, %t, %v", p, ok, err)
		}
		r.ok(r.volume.Unmount())
	})
}
