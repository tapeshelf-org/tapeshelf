package archiving

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// A change while files are being written waits for a new writing session. In particular,
// neither reading ahead nor a sync switches the options of the current tape.
func TestWritingSettingsChangeAtTheNextSession(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"next tape", "pause", "restart"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			withSpool(t, 1000, 0, func(t *testing.T, r *rig) {
				r.onShare(share{speed: 38e6, device: 7})
				shrink := r.tune
				type values struct{ size, below int64 }
				var seen []values
				r.staging = t.TempDir()
				r.tune = func(o *pipeline.Options) {
					if o.Staging == r.staging {
						seen = append(seen, values{o.StagingLimit, o.StageBelow})
					}
					shrink(o)
				}
				r.stop()
				r.start(r.store)
				change := func(size, below int) {
					t.Helper()
					current := must(settings.Open(t.Context(), r.config, r.store))
					now := must(current.Get(t.Context()))
					must(current.Update(t.Context(), now.Version, settings.Changes{"writing.staging_gb": size, "writing.stage_below_mb_s": below}, nil))
				}
				change(100, 0)
				g, _ := r.fill(20, 20, 20, 20)
				const tapeSize = 45e9 / small
				r.kind.capacity, r.capacity = tapeSize, tapeSize
				r.insert(must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: tapeSize})))
				id := r.queue(g)
				r.until(id, job.StepWrite)
				r.wait(5 * time.Minute) // the first file is still coming from the share
				if r.get(id).State != job.Running || len(seen) != 1 {
					t.Fatalf("before the change: %s, options %+v", summary(r.get(id)), seen)
				}
				change(10, 100)
				r.wait(time.Minute) // the same file is still coming after the setting changed
				if len(seen) != 1 || seen[0] != (values{100e9, 0}) {
					t.Fatalf("the current tape changed its options: %+v", seen)
				}
				switch boundary {
				case "next tape":
					r.untilNext(id)
					if len(seen) != 1 || r.stored(id).Staged != 0 {
						t.Fatalf("the first tape changed its options: %+v", seen)
					}
					r.insert(must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: tapeSize})))
					r.follow(id, func(j *job.Job) bool { return !asksForBlank(j) })
				case "pause":
					must(r.engine.Pause(t.Context(), id))
					r.until(id, "paused")
					if f := r.stored(id); f.Staged != 0 {
						t.Errorf("the old session used the new buffer: %+v", f)
					}
					must(r.engine.Resume(t.Context(), id))
				case "restart":
					r.start(r.cutPower())
				}
				for range 4 {
					if j := r.untilNext(id); j.State == job.Done {
						break
					}
					r.insert(must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: tapeSize})))
					r.follow(id, func(j *job.Job) bool { return !asksForBlank(j) })
				}
				if j := r.get(id); j.State != job.Done {
					t.Fatal(summary(j))
				}
				if len(seen) < 2 {
					t.Fatalf("no new writing session: %+v", seen)
				}
				for _, v := range seen[1:] {
					if v != (values{10e9, 100e6}) {
						t.Errorf("next session uses %+v, want the changed settings", v)
					}
				}
				if f := r.stored(id); f.Staged == 0 {
					t.Errorf("the next session did not use the buffer: %+v", f)
				}
				for name, on := range r.compare(g) {
					if len(on.unknown) > 0 {
						t.Errorf("%s: %+v", name, on)
					}
				}
				if waiting := r.waiting(g); len(waiting) > 0 {
					t.Errorf("files still wait: %+v", waiting)
				}
			})
		})
	}
}
