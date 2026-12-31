package archiving

import (
	"context"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape that was formatted for what waits and has no room for any of it. Nobody
// knows before the format how much room a tape has: it can be smaller than its generation says, or
// have bad spots. The next tape can be the same, so no job takes it without asking.

// emptyOnes returns the numbers of the open volumes whose tape, the one that this job can write to,
// is as good as new.
func (w *work) emptyOnes(ctx context.Context, planned *collection.Planned) (map[int]bool, error) {
	files, err := w.Catalog.FilesOnTapes(ctx)
	if err != nil {
		return nil, storeError{err}
	}
	empty := map[int]bool{}
	for _, v := range planned.Plan.Volumes {
		if v.New {
			continue
		}
		t, err := w.Library.Tape(ctx, tapeOf(planned, v.Number, w.p.chain()))
		if err != nil {
			return nil, storeError{err}
		}
		if plan.Empty(t.Usage.Capacity, t.Usage.Free, files[t.Row]) {
			empty[v.Number] = true
		}
	}
	return empty, nil
}

// passesOver stops the job if it is going to begin a new tape although the collection has an empty
// one, unless the user has agreed to that before. Then the empty one only gets what fits later.
func (w *work) passesOver(ctx context.Context, planned *collection.Planned, next *plan.Volume) (*job.Outcome, error) {
	if !next.New || next.Part != nil && next.Part.From > 0 {
		return nil, nil // the rest of a large file has to come after its beginning
	}
	empty, err := w.emptyOnes(ctx, planned)
	if err != nil {
		return nil, err
	}
	for _, v := range planned.Plan.Volumes {
		if v.New || v.Used() || !empty[v.Number] {
			continue
		}
		number := tapeOf(planned, v.Number, w.p.chain())
		agreed := false
		err := w.save(func(ctx context.Context, q *gen.Queries) (_ func(), err error) {
			agreed, err = problem.WasAnswered(ctx, q, problem.TapeTooSmall, number, problem.UseBlankTape)
			return nil, err
		})
		if err != nil {
			return nil, err
		}
		if agreed {
			if w.run.Wait != nil && w.run.Wait.Answer == problem.UseBlankTape { // a moment ago
				known, err := w.Library.Tape(ctx, number)
				if err != nil {
					return nil, storeError{err}
				}
				w.putAside(ctx, known.Cartridge)
			}
			continue
		}
		text := fmt.Sprintf("%s is empty and has room for only %s, so nothing of what waits in %s fits on it.", number, words.Size(max(v.Free-v.Keeps, 0)), planned.Collection.Name)
		if v.Capacity < next.Capacity {
			text += fmt.Sprintf(" A new tape should hold %s.", words.Size(next.Capacity))
		}
		text += " The job can go on with another blank tape, and " + number + " gets what fits later."
		if !w.p.snapshot {
			text += " Or cancel the job and make smaller items, with a larger item depth or with a .tapeshelf-item file in the folders inside."
		}
		p := problem.New{Kind: problem.TapeTooSmall, Tape: number, Drive: w.drive.Info().Serial, Message: text, Facts: struct{}{}}
		return new(job.Stop(p.Message, 0).Opening(p)), nil
	}
	return nil, nil
}

// noRoom lets the job plan again, because nothing fits on its tape, which is empty. The plan has
// thought that something would, so it learns from the tape how much room there is.
func (w *work) noRoom(usage tape.Usage) error {
	w.c.Dropped = w.c.Volume // once is enough, whatever the plan says then
	number := w.c.Tape
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error { return tx.Measured(number, usage) })
	})
}
