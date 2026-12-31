package archiving

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Previews makes the previews of the photos, which a tape with photos gets too. The only real
// one is *preview.Service.
type Previews interface {
	// Missing counts the photos and videos of a collection whose preview can still be made.
	Missing(ctx context.Context, collection string) (int64, error)
	// Hurry lets it make them now, although the job with this number runs, until that calls
	// the result. What is on the list of the job and what the tape has already come first. The
	// tape is known by its number in the catalog.
	Hurry(job int64, collection string, tape int64) (end func())
	// Left says how many are left, and whether it works on them.
	Left() (left int64, working bool)
	// OnTape records that a zip file with these previews was read back from a tape, which is
	// known by its volume.
	OnTape(ctx context.Context, collection, volume string, zip int64, previews []catalog.SHA256) error
}

const (
	// previewsTake is how long a job waits for previews before it writes a volume. Usually
	// they are made right after the scan that has found the photos. It must not be longer,
	// because the drive waits too, and the next job for the tape adds what is missing.
	previewsTake = time.Hour
	// previewsLook is how often the job looks whether they are there.
	previewsLook = 2 * time.Second
)

// waitForPreviews gives the previews of a collection of photos some time before the tape
// begins. Later nobody makes any, because that would slow the drive down. A job never fails
// because of them, and never waits for one that cannot come: if the programs for them, the
// share or a file do not work, or the files are in a cloud, nobody works on it.
//
// ready is false if the user wants a pause.
func (w *work) waitForPreviews(ctx context.Context) (out job.Outcome, ready bool, err error) {
	if w.Previews == nil || w.c.Listed || w.c.Previewed {
		return job.Outcome{}, true, nil
	}
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil || c.Kind != collection.Photos {
		return job.Outcome{}, true, err
	}
	missing, err := w.Previews.Missing(ctx, c.ID)
	if err != nil && ctx.Err() == nil {
		w.Log.WarnContext(ctx, "cannot count the previews that are missing", "job", w.run.ID, "err", err)
		return job.Outcome{}, true, nil
	}
	if missing == 0 || err != nil {
		return job.Outcome{}, true, err
	}
	if w.c.PreviewsUntil.IsZero() {
		// Stored, so that a restart does not begin the time anew.
		w.c.PreviewsUntil = time.Now().Add(previewsTake)
		if err := w.save(nil); err != nil {
			return job.Outcome{}, false, err
		}
	}
	if err := w.planForPreviews(ctx); err != nil && ctx.Err() == nil {
		w.Log.WarnContext(ctx, "cannot plan again for the previews, so their order follows the first plan", "job", w.run.ID, "err", err)
	}
	end := w.Previews.Hurry(w.run.ID, c.ID, w.c.Row)
	defer end()
	for {
		left, working := w.Previews.Left()
		if left > 0 {
			missing = left
		}
		rest := time.Until(w.c.PreviewsUntil)
		if !working || rest <= 0 {
			break
		}
		w.run.Detail(fmt.Sprintf("Waiting for the previews of %s, which go on the tape too. The job goes on without them in %s at the latest.",
			words.Count(missing, "photo"), words.Count(max(int64(rest.Round(time.Minute)/time.Minute), 1), "minute")))
		if w.run.PauseRequested() {
			return job.Pause(), false, nil
		}
		select {
		case <-ctx.Done():
			return job.Outcome{}, false, ctx.Err()
		case <-time.After(previewsLook):
		}
	}
	w.c.Previewed = true
	if missing, err = w.Previews.Missing(ctx, c.ID); err == nil && missing > 0 {
		err = w.log("%s of %s have no preview yet. The job goes on without them.", words.Count(missing, "photo"), c.Name)
	}
	if err != nil && ctx.Err() == nil {
		w.Log.WarnContext(ctx, "cannot say which previews are missing", "job", w.run.ID, "err", err)
	}
	return job.Outcome{}, true, w.save(nil)
}

// planForPreviews stores what the volume gets by the plan of this moment, because the previews of
// that come first. The step plan did not know yet how much room a new tape has, and since then the
// job may have waited for weeks for a blank one. The list is not fixed before list makes it.
func (w *work) planForPreviews(ctx context.Context) error {
	tapes := w.tapesHere(nil)
	tapes.Leave = w.c.Leave
	planned, err := w.Collections.Plan(ctx, w.p.Collection, tapes, true)
	if err != nil {
		return err
	}
	for _, v := range planned.Plan.Volumes {
		if v.Number == w.c.Volume {
			return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
				return nil, w.run.SetItems(ctx, q, itemsOf(planned, &v), false)
			})
		}
	}
	return nil
}

// logPreviews says what the page with the photos on the tape has.
func (w *work) logPreviews(p *ontape.PhotoCount) error {
	if p == nil {
		return nil
	}
	without := p.Files - p.Previews
	if without == 0 {
		return w.log("The page /_tapeshelf/index.html on %s shows %s.", w.c.Tape, words.Count(p.Files, "photo"))
	}
	return w.log("The page /_tapeshelf/index.html on %s shows %s, %d of them without a preview.", w.c.Tape, words.Count(p.Files, "photo"), without)
}

// recordPreviews lets tapeshelf delete the previews in some zip files, which are on the tape
// for certain now. Without it they only take room, so an error ends nothing.
func (w *work) recordPreviews(ctx context.Context, folder *ontape.Folder, zips map[int64][]catalog.SHA256) {
	if w.Previews == nil {
		return
	}
	for _, zip := range slices.Sorted(maps.Keys(zips)) {
		if err := w.Previews.OnTape(ctx, folder.Collection.ID, folder.VolumeUUID, zip, zips[zip]); err != nil {
			if ctx.Err() == nil {
				w.Log.WarnContext(ctx, "cannot store which previews are on a tape, so they all stay here", "job", w.run.ID, "tape", w.c.Tape, "err", err)
			}
			return
		}
	}
}
