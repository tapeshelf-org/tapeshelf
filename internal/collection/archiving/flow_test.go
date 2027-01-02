package archiving

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// share is a source with a speed, a pause in each gigabyte, and a device of its own.
type share struct {
	pipeline.Source
	speed  float64 // bytes per second
	gap    time.Duration
	device uint64 // 0 is that of the folder
}

func (s share) Open() (pipeline.Content, error) {
	c, err := s.Source.Open()
	return &shareContent{Content: c, share: s}, err
}

type shareContent struct {
	pipeline.Content
	share
	read, next int64
}

func (c *shareContent) Info() pipeline.Info {
	info := c.Content.Info()
	if c.device != 0 {
		info.Device = c.device
	}
	return info
}

func (c *shareContent) Read(p []byte) (int, error) {
	if c.read >= c.next {
		time.Sleep(c.gap)
		c.next += 1e9 / small
	}
	n, err := c.Content.Read(p)
	c.read += int64(n)
	time.Sleep(time.Duration(float64(n) / c.speed * float64(time.Second)))
	return n, err
}

// small is how many times smaller than in reality the tape and the files are here, and how many
// times slower the shares. So the times are the real ones. Only a block is ten times as large as a real one, because
// each of them takes computing time.
const small = 10_000

func (r *rig) onShare(s share) {
	r.t.Helper()
	r.tune = func(o *pipeline.Options) {
		o.Buffer, o.Block = o.Buffer/small, 1000
		o.StageBelow, o.StagingLimit, o.Fastest, o.Slowest, o.DriveMemory = o.StageBelow/small, o.StagingLimit/small, o.Fastest/small, o.Slowest/small, o.DriveMemory/small
	}
	s.speed /= small
	r.source = func(_ string, real pipeline.Source) pipeline.Source { s.Source = real; return s }
}

// fill puts files of some GB each on the NAS, and a tape of LTO-5 into the drive.
func (r *rig) fill(gb ...int) (slug string, tp *fake.Tape) {
	r.t.Helper()
	for i, size := range gb {
		r.put(fmt.Sprintf("g/%d/large", i), size*1e9/small)
	}
	slug = r.collect("g")
	r.scan()
	tp = must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 1.5e12 / small}))
	r.insert(tp)
	return slug, tp
}

// real returns the record that a real tape would have.
func real(f buffer.Record) buffer.Record {
	f.Tape.Capacity *= small
	for _, n := range []*int64{&f.Bytes, &f.Staged, &f.Refused, &f.Read, &f.Spooled} {
		*n *= small
	}
	return f
}

// again starts the server anew, with a staging folder if it has one.
func (r *rig) again(staging bool) {
	r.t.Helper()
	r.stop()
	r.start(r.store)
	if staging {
		r.must(os.Mkdir(r.kind.StagingDir, 0o700))
	}
}

// advice is what the user gets to see after the job.
func (r *rig) advice(now buffer.Now) buffer.Source {
	r.t.Helper()
	records := must(r.flows.Since(r.t.Context(), time.Now().Add(-buffer.LookBack)))
	for i := range records {
		records[i] = real(records[i])
	}
	now.At, now.Generation, now.Size, now.Folder.Path = time.Now(), 5, buffer.FirstSize, r.kind.StagingDir
	now.Mounts = []storage.Mount{{Path: r.nas, Kind: storage.Network, Disk: "server nas"}}
	all := buffer.Advise(records, now)
	if len(all) != 1 {
		r.t.Fatalf("%d sources: %+v", len(all), all)
	}
	return all[0]
}

// Every way in which a source can stop the tape is found by a job and stored with it, and a
// source that keeps the tape running leads to nothing.
func TestTheJobSaysWhyTheTapeStops(t *testing.T) {
	t.Parallel()
	const slow, fast = 38e6, 110e6
	missing := storage.OwnFolder{State: storage.Missing}
	there := storage.OwnFolder{State: storage.Available, FreeBytes: 900e9, Disk: "device sdb"}
	for _, tt := range []struct {
		name    string
		share   share
		staging bool
		env     string // NAS is the storage folder
		folder  storage.OwnFolder
		below   int64
		state   buffer.State
		reason  buffer.Reason
	}{
		{"no folder", share{speed: slow}, false, "", missing, 47e6, buffer.Stops, buffer.NoFolder},
		{"the same disk", share{speed: slow}, true, "", there, 47e6, buffer.Stops, buffer.SameDisk},
		{"switched off", share{speed: slow, device: 7}, true, "TAPESHELF_STAGE_BELOW_MB_S=0", there, 0, buffer.Stops, buffer.SwitchedOff},
		{"gaps", share{speed: fast, device: 7, gap: 10 * time.Second}, true, "", there, 47e6, buffer.Stops, buffer.Gaps},
		{"gaps through the folder", share{speed: fast, device: 7, gap: 10 * time.Second}, true, "TAPESHELF_STAGE_ALWAYS=NAS", there, 47e6, buffer.Buffered, ""},
		{"slow through the folder", share{speed: slow, device: 7}, true, "", there, 47e6, buffer.Buffered, ""},
		{"fast", share{speed: fast, device: 7}, false, "", missing, 47e6, buffer.Steady, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, 1, func(t *testing.T, r *rig) {
				if tt.env != "" {
					r.env = []string{strings.ReplaceAll(tt.env, "NAS", r.nas)}
				}
				r.onShare(tt.share)
				r.again(tt.staging)
				g, _ := r.fill(20, 20, 20)
				id := r.queue(g)
				r.finish(id)
				s := r.advice(buffer.Now{Folder: tt.folder, StageBelow: tt.below})
				if s.State != tt.state || s.Reason != tt.reason || (s.Proposal != nil) != (tt.state == buffer.Stops) {
					t.Errorf("%s, %s, want %s, %s\nlast: %+v", s.State, s.Reason, tt.state, tt.reason, s.Last)
				}
				if s.Last == nil || s.Last.Job != id || s.Last.Bytes != 60e9 || s.Last.Tape != buffer.TapeFor(5) {
					t.Errorf("the last job is %+v", s.Last)
				}
			})
		})
	}
}

// stored returns what a job has counted until now.
func (r *rig) stored(id int64) pipeline.Flow {
	r.t.Helper()
	records := must(r.flows.OfJob(r.t.Context(), id))
	if len(records) != 1 || records[0].Source != r.nas {
		r.t.Fatalf("%+v", records)
	}
	return real(records[0]).Flow
}

// After a power cut, the numbers have everything until the last sync, which is after 75 GB here.
func TestThePowerCutKeepsTheNumbers(t *testing.T) {
	t.Parallel()
	with(t, 1, func(t *testing.T, r *rig) {
		r.onShare(share{speed: 38e6, device: 7})
		r.again(false)
		g, _ := r.fill(40, 40, 40)
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(45 * time.Minute) // the third file is on its way
		found := r.cutPower()
		r.start(found)
		if f := r.stored(id); f.Bytes != 80e9 || f.Stops < 50 || f.Obstacle != pipeline.NoFolder {
			t.Errorf("%+v", f)
		}
	})
}

// The power goes off, or the user pauses the job and the server starts anew, while one part of the
// buffer goes to the tape and another one is filled. The job goes on from the last sync, and in the
// end every file is on the tape as the catalog has it. A job that nobody disturbs takes about as
// long as reading the source.
func TestTheBufferIsFilledWhileItIsEmptied(t *testing.T) {
	t.Parallel()
	const reading = 160_000 / 38 * time.Second
	for _, tt := range []struct {
		name  string
		after time.Duration
	}{{"undisturbed", 0}, {"power", 13 * time.Minute}, {"power", 31 * time.Minute}, {"power", 45 * time.Minute}, {"pause", 31 * time.Minute}} {
		t.Run(fmt.Sprint(tt.name, " ", tt.after), func(t *testing.T) {
			t.Parallel()
			with(t, 1, func(t *testing.T, r *rig) {
				r.onShare(share{speed: 38e6, device: 7})
				shrink := r.tune
				r.tune = func(o *pipeline.Options) {
					shrink(o)
					o.Buffer, o.StagingLimit = 500e6/small, 10e9/small
				}
				r.staging = t.TempDir()
				r.stop()
				r.start(r.store)
				g, _ := r.fill(7, 1, 25, 7, 3, 7, 7, 33, 2, 28, 7, 33)
				id := r.queue(g)
				r.until(id, job.StepWrite)
				begin := time.Now()
				if tt.name == "undisturbed" {
					// The job is larger than the buffer, so the tape starts and goes on with a full one.
					r.wait(2 * time.Minute)
					first := r.get(id)
					if b := first.Buffer; b == nil || b.Runs || b.Starts != b.Room || b.Room != 10e9/small || b.Arrived != b.Waiting || b.Rate < 30e6/small || b.Rate > 40e6/small || first.Progress.Done.Bytes != 0 {
						t.Errorf("while the first files are collected: %+v, %+v", b, first.Progress)
					}
					runs, stops := false, 0
					for range 40 {
						r.wait(20 * time.Second)
						j := r.get(id)
						if b := j.Buffer; b != nil {
							runs, stops = runs || b.Runs, max(stops, b.Stops)
							if b.Runs && b.Starts != 0 || b.Waiting > b.Room || !j.Quiet.IsZero() {
								t.Errorf("%+v, quiet since %v", b, j.Quiet)
							}
						}
					}
					if !runs || stops == 0 {
						t.Errorf("in a quarter of an hour, the tape ran: %v, and has stopped %d times", runs, stops)
					}
				}
				r.wait(tt.after)
				switch tt.name {
				case "undisturbed":
					r.until(id, job.StepVerify)
					if took := time.Since(begin); took > reading*11/10 {
						t.Errorf("writing took %s, and reading takes %s", took, reading)
					}
				case "power":
					r.start(r.cutPower())
				case "pause":
					must(r.engine.Pause(t.Context(), id)) // after this file
					r.until(id, "paused")
					r.stop()
					r.start(r.store)
					must(r.engine.Resume(t.Context(), id))
				}
				if j := r.finish(id); j.State != job.Done {
					t.Error(summary(j))
				}
				for name, on := range r.compare(g) {
					if on.claimed != 12 || len(on.unknown) > 0 {
						t.Errorf("%s: %+v", name, on)
					}
				}
				if left := must(os.ReadDir(r.staging)); len(left) > 0 {
					t.Errorf("the staging folder has %v", left)
				}
				f := r.stored(id)
				if f.Bytes != 160e9 && tt.name != "power" || f.Staged < f.Bytes*8/10 || f.Stops > 0 || f.Refills < 8 {
					t.Errorf("%+v", f)
				}
			})
		})
	}
}

// What fits into the buffer does not wait until it is full, because the pipeline knows how much the
// job has. So a small job does not take longer than reading its files either.
func TestASmallJobDoesNotWaitForAFullBuffer(t *testing.T) {
	t.Parallel()
	with(t, 1, func(t *testing.T, r *rig) {
		const reading = 90_000 / 38 * time.Second
		r.onShare(share{speed: 38e6, device: 7})
		r.staging = t.TempDir()
		r.stop()
		r.start(r.store)
		g, _ := r.fill(30, 30, 30)
		id := r.queue(g)
		r.until(id, job.StepWrite)
		begin := time.Now()
		r.until(id, job.StepVerify)
		took := time.Since(begin)
		r.finish(id)
		if f := r.stored(id); f.Staged < f.Bytes*8/10 || f.Stops+f.Refills > 0 || took > reading*11/10 {
			t.Errorf("writing took %s, and reading takes %s: %+v", took, reading, f)
		}
	})
}

// emptyVolume has no files.
type emptyVolume struct{ tape.Volume }

func (emptyVolume) List(context.Context) ([]tape.File, error) { return nil, nil }
func (emptyVolume) Stat(string) (tape.File, error)            { return tape.File{}, fs.ErrNotExist }

// The pipeline learns how many files are in a pack, because it limits how many wait in the buffer.
func TestThePipelineCountsTheFilesOfAPack(t *testing.T) {
	t.Parallel()
	names := must(ontape.NamesAfter(t.Context(), emptyVolume{}))
	l := &walk{names: names, ahead: map[string]itemOnList{}, origin: func(string) (string, bool) { return "", false }}
	l.hand([]*unit{{files: []waiting{{}, {}, {}}, pack: &pack.Pack{}}}, func(f pipeline.File) bool {
		if f.Files != 3 {
			t.Errorf("%+v", f)
		}
		return true
	})
}

// So they have after an error of the tape, when there is no sync any more.
func TestABrokenTapeKeepsTheNumbers(t *testing.T) {
	t.Parallel()
	with(t, 1, func(t *testing.T, r *rig) {
		r.onShare(share{speed: 38e6, device: 7})
		r.again(false)
		g, tp := r.fill(20, 20, 20)
		r.must(tp.FailWritesAt(50e9 / small))
		id := r.queue(g)
		r.until(id, "stopped")
		if f := r.stored(id); f.Bytes != 40e9 || f.Stops < 20 {
			t.Errorf("%+v", f)
		}
	})
}

// A pause and a restart in the middle lose nothing, and nothing counts twice. The time of the
// pause is not in the numbers.
func TestTheNumbersOfAJobAddUp(t *testing.T) {
	t.Parallel()
	with(t, 1, func(t *testing.T, r *rig) {
		r.onShare(share{speed: 110e6, gap: 10 * time.Second, device: 7})
		r.again(false)
		g, _ := r.fill(20, 20, 20)
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(5 * time.Minute)               // of 18
		must(r.engine.Pause(t.Context(), id)) // after this file
		r.until(id, "paused")
		r.wait(time.Hour)
		r.stop()
		before := r.stored(id)
		if before.Stops == 0 || before.Bytes >= 60e9 {
			t.Fatalf("after the first part: %+v", before)
		}
		r.start(r.store)
		must(r.engine.Resume(t.Context(), id))
		r.finish(id)
		after := r.stored(id)
		// The source has 60 pauses, and the buffer in memory hides some of them.
		if after.Bytes != 60e9 || after.Stops <= before.Stops || after.Idle <= before.Idle || after.Took <= before.Took || after.Stops > 62 || after.Took > time.Hour {
			t.Errorf("%+v\nbefore the restart: %+v", after, before)
		}
		if j := r.get(id); j.State != job.Done {
			t.Error(summary(j))
		}
	})
}

// The mount of a file is the innermost one, and a folder in the setting counts with everything in
// it, but not one that only begins with the same letters.
func TestOrigins(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.mounts = func(places []storage.Place) []storage.Place {
			return append(places, storage.Place{Path: "movies"}, storage.Place{Path: "movies/new"})
		}
		w := &work{Kind: r.kind}
		origin := must(w.origins(t.Context(), []string{filepath.Join(r.nas, "movies/new"), filepath.Join(r.nas, "doc")}))
		for file, want := range map[string]string{
			"movies/a": "movies false", "movies/new/b/c": "movies/new true", "docs/d": ". false", "doc/d": ". true", "moviesx/e": ". false",
		} {
			from, stage := origin(file)
			if got := fmt.Sprint(must(filepath.Rel(r.nas, from)), " ", stage); got != want {
				t.Errorf("%s is from %s, want %s", file, got, want)
			}
		}
	})
}
