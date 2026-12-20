package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/rebuilding"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// UseMoves sets the kind of the jobs that move a collection to tapes of a newer generation.
func (a *App) UseMoves(k *rebuilding.Mover) { a.moves = k }

// MoveCollection adds a job that copies a collection from its old tapes to new ones and reads these
// back. Until something replaces the old tapes, they are the ones that count.
func (a *App) MoveCollection(ctx context.Context, collection string) (*job.Job, error) {
	p, err := a.moves.Plan(ctx, collection)
	if err != nil {
		return nil, err
	}
	if err := p.Refused(); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, rebuilding.MoveRequest{Collection: collection}.Spec())
}
