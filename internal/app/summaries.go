package app

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// UseSummaries sets what asks the exporters of the collections. Call it before anything else.
func (a *App) UseSummaries(s *describing.Service) { a.summaries = s }

// Summary says what is known about the summary of a collection, and whether its exporter is
// being asked.
func (a *App) Summary(ctx context.Context, id string) (*describing.Summary, error) {
	return a.summaries.Summary(ctx, id)
}

// UpdateSummary asks the exporter of a collection. It returns when that has begun.
func (a *App) UpdateSummary(ctx context.Context, id string) (*describing.Summary, error) {
	return a.summaries.Update(ctx, id)
}

// TestExporter asks who answers at an address, or for nil at the one of the collection.
func (a *App) TestExporter(ctx context.Context, id string, address *string) (*describing.Tested, error) {
	return a.summaries.Test(ctx, id, address)
}

// SummaryView is the page in the frame that shows the last good summary of a collection.
type SummaryView struct {
	// Key belongs into the address of everything that the frame loads; see describing.View.
	Key string
}

// SummaryView returns nil if there is no entry to show.
func (a *App) SummaryView(ctx context.Context, id string) (*SummaryView, error) {
	v, err := a.summaries.View(ctx, id)
	if v == nil || err != nil {
		return nil, err
	}
	return &SummaryView{v.Key}, nil
}

// SummaryFile is a file that a view has loaded. If both fields are nil, it belongs to the view
// of tapeshelf, and the user interface has it.
type SummaryFile struct {
	Content []byte
	// Write is for a file that is made anew, of any size. After an error, the part that was
	// written is of no use.
	Write func(io.Writer) error
}

// SummaryFile returns a file of the view with a key. It needs no scope: the key says that
// somebody may read the collection. The scripts in a frame come without a cookie, so the
// sign-in does not know them.
func (a *App) SummaryFile(ctx context.Context, id, key, name string) (*SummaryFile, error) {
	v, err := a.summaries.OpenView(ctx, id, key)
	if err != nil {
		return nil, err
	}
	switch {
	case name == summary.ViewData:
		tapes, err := a.library.Tapes(ctx)
		if err != nil {
			return nil, err
		}
		names := map[int64]summary.Named{}
		for _, t := range tapes {
			if t.Condition == library.OK || t.Condition == library.Damaged {
				names[t.Row] = summary.Named{ID: t.ID, Name: t.Name}
			}
		}
		return &SummaryFile{Write: func(w io.Writer) error { return v.WriteData(ctx, w, names) }}, nil
	case strings.HasPrefix(name, "pictures-"):
		return &SummaryFile{Write: func(w io.Writer) error { return v.WritePictures(ctx, w, name) }}, nil
	case !v.Own:
		return &SummaryFile{}, nil
	}
	content, err := v.File(name)
	return &SummaryFile{Content: content}, err
}

// SummaryEntry returns the entry for a path as a view tells it, or nil. It can be any text.
func (a *App) SummaryEntry(ctx context.Context, id, path string) (*catalog.SummaryEntry, error) {
	return a.summaries.Entry(ctx, id, path)
}

// exporterChanged follows a change of the exporter of a collection: in what is stored, and in
// the steps of a write job that has not begun.
func (a *App) exporterChanged(ctx context.Context, id string) error {
	if a.summaries != nil {
		a.summaries.Settle(ctx, id)
	}
	if a.jobs == nil {
		return nil
	}
	queued, err := a.collections.QueuedWrites(ctx, id)
	for _, j := range queued {
		// A refusal only means that nobody can say now what the job would write, such as
		// without a drive. It looks again when it begins.
		if _, failed := a.jobs.Follow(ctx, j); !errors.As(failed, new(*fault.Error)) {
			err = errors.Join(err, failed)
		}
	}
	return err
}
