package app

import (
	"context"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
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
