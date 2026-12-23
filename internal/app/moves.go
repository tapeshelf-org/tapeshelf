package app

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// UnreadForMove is UnreadForRebuild for a move of a collection to a generation, as MigrationPlan shows it.
func (a *App) UnreadForMove(ctx context.Context, collection string, to tape.Generation) ([]rebuilding.Unread, error) {
	if a.moves == nil { // as in a test without jobs
		return nil, nil
	}
	return a.moves.UnreadForMove(ctx, collection, to)
}

// LeftByMove returns the damaged older copies with files that a move of a collection to a generation leaves behind.
func (a *App) LeftByMove(ctx context.Context, collection string, to tape.Generation) ([]rebuilding.Unread, error) {
	if a.moves == nil { // as in a test without jobs
		return nil, nil
	}
	return a.moves.LeftByMove(ctx, collection, to)
}

// ReplaceTapes lets the new tapes that a job of MoveCollection has made count instead of the old ones. It
// happens at once for all new tapes of the collection, or not at all. missing is how many files the user
// knows about that are on none of them, because nobody had them. With keepOld, old tapes go on counting
// if the collection wants more copies than it has then. It returns the new tapes and the old ones.
func (a *App) ReplaceTapes(ctx context.Context, job, missing int64, keepOld bool) ([]library.Tape, error) {
	return a.moves.Replace(ctx, job, rebuilding.Replacement{Missing: missing, KeepNone: !keepOld})
}
