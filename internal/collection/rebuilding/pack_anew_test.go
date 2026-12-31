package rebuilding

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// The settings cannot be read for a moment while a pack is made anew. That says nothing about the
// staging folder, so the job stops, and "Resume" goes on without reading the tape again.
func TestTheCatalogFailsWhileAPackIsMadeAnew(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.tape("T001").Corrupt("b/pack-0001.tar", 40_000))
		r.deletes("b/two") // so nothing comes from the NAS
		r.mark("T101", library.Destroyed)
		r.suspect("T001")
		works := r.kind.Settings
		var asked atomic.Bool
		r.kind.Settings = func(ctx context.Context) (config.Settings, error) {
			if asked.CompareAndSwap(false, true) {
				return config.Settings{}, errors.New("the database is locked")
			}
			return works(ctx)
		}
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.insert(r.tape("T001"))
		r.until(id, func(j *job.Job) bool {
			return j.State == job.Stopped || j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape
		})
		r.wantSays(id, "tapeshelf could not store how far the job is")
		_, err = r.engine.Resume(t.Context(), id)
		r.must(err)
		r.done(id)
		r.wantOn("T002", "b/two")
		if says := r.says(id); strings.Contains(says, "all of it is read again") {
			t.Error(says)
		}
	})
}
