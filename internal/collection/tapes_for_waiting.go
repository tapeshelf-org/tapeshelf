package collection

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// TapesForWaiting says how many blank tapes it takes to write what waits, besides those that
// jobs have been promised already. A job has one number at a time, also if its collection
// needs three tapes, so the promises alone are too few. The blank tapes are from the same
// moment, so that a tape never counts as blank and as written.
//
// The number comes from the same plan as the jobs. What nobody is going to write needs no
// tape: what waits below the threshold of a collection, what is kept for later, and what
// belongs to a collection that is stopped or for later.
//
// Overview asks every second while a job writes, so the plan of a collection is kept; see
// waitingKey.
func (c *Collections) TapesForWaiting(ctx context.Context, tapes Tapes) (needed int, blank library.Blank, err error) {
	type waiting struct {
		row      catalog.Collection
		rules    ItemRules
		in       plan.Input
		open     map[int64]int
		key      string
		promised int // to jobs that write a new volume of it
	}
	var all []waiting
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		l, err := s.looking(tapes)
		if err != nil {
			return err
		}
		if blank, err = library.BlankTapes(ctx, q); err != nil {
			return err
		}
		for _, row := range s.rows {
			// A chain that leaves its tape begins another one also if nothing has changed.
			if State(row.State) != Active || row.Statistics.WaitingBytes == 0 && !(Kind(row.Kind) == Snapshot && s.leaves(row)) {
				continue
			}
			w := waiting{row: row}
			if Kind(row.Kind) == Snapshot {
				tapes, err := l.tapesForSnapshot(row, tapes)
				if err != nil {
					return err
				}
				needed += tapes
				continue
			}
			for _, v := range s.volumes {
				if v.Collection == row.Slug && v.State == library.VolumePlanned {
					w.promised++
				}
			}
			settings, err := decode(Kind(row.Kind), row.Settings)
			if err != nil {
				return err
			}
			if w.in, w.open, err = s.planInput(row, tapes); err != nil {
				return err
			}
			if !startsNow(row, tapes) && row.Statistics.WaitingBytes < cmp.Or(settings.Archive, defaults(Archive).Archive).StartVolumeAt {
				continue
			}
			w.rules = settings.Items()
			if w.key, err = l.waitingKey(row, w.in); err != nil {
				return err
			}
			if recent := c.due.recent(row.ID, dueRules(row, w.in)); l.scanning && recent != "" {
				w.key = recent
			}
			all = append(all, w)
		}
		return nil
	})
	if err != nil {
		return 0, blank, err
	}
	for _, w := range all {
		p, err := c.due.plan(w.row.ID, w.key, func() (duePlan, error) {
			if err := c.itemsToPlan(ctx, w.row.ID, w.rules, w.open, nil, &w.in); err != nil {
				return duePlan{}, err
			}
			return toDue(plan.Make(w.in)), nil
		})
		if err != nil {
			return 0, blank, err
		}
		needed += max(0, p.newTapes-w.promised)
	}
	return needed, blank, nil
}

// leaves says whether nothing new goes on an open volume of a collection any more.
func (s *state) leaves(row catalog.Collection) bool {
	return slices.ContainsFunc(s.volumes, func(v library.Volume) bool { return v.Collection == row.Slug && v.CanGetMore() && v.Leaving })
}

// waitingKey is dueKey, except while a job writes. Then the space on the tape and the numbers
// of the collection change all the time, and the plan for the tapes after this one does not:
// what the job writes was in it before. So the key has only what somebody or a scan changes,
// and which volumes there are.
func (l *looking) waitingKey(row catalog.Collection, in plan.Input) (string, error) {
	jobs, err := job.OfCollection(l.ctx, l.q, row.Slug)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(jobs, func(j job.Unfinished) bool { return j.Kind == WriteJob && j.Started })
	if i < 0 {
		return dueKey(row, l.scan, in), nil
	}
	s := row.Statistics
	return fmt.Sprint(dueRules(row, in), "job ", jobs[i].ID, s.Files, s.Bytes, s.Items, s.LaterFiles, s.LaterBytes, s.LaterItems, l.scan, in.Taken), nil
}

// tapesForSnapshot is for what a collection of snapshots has that no tape has. It has no items
// and waits for no threshold. Its changes go to the last tape of each copy, if there is room and its chain
// goes on there. Otherwise a copy needs a new one, for the changes or for a full copy. What copy 2 and 3 lack of the newest snapshot is not in it:
// see ChainsDue.
func (l *looking) tapesForSnapshot(row catalog.Collection, tapes Tapes) (needed int, err error) {
	in, _, err := l.planInput(row, tapes)
	if err != nil || in.Capacity == 0 || in.TapesFor(row.Statistics.WaitingBytes) == 0 && !l.leaves(row) {
		return 0, err
	}
	jobs, err := job.OfCollection(l.ctx, l.q, row.Slug)
	if err != nil {
		return 0, err
	}
	due, err := l.chainsOf(row)
	if err != nil {
		return 0, err
	}
	for n := 1; n <= row.Copies; n++ {
		if n > 1 && (slices.ContainsFunc(due, func(d ChainDue) bool { return d.Copy == n }) ||
			slices.ContainsFunc(jobs, func(j job.Unfinished) bool { return j.Kind == SnapshotCopyJob })) {
			continue
		}
		own, err := l.tapesOfCopy(row, n)
		if err != nil {
			return 0, err
		}
		chain, err := l.newestChain(row, tapes, own)
		if err != nil {
			return 0, err
		}
		if len(own) > 0 && chain.whole {
			last := own[len(own)-1]
			if last.GetsMore() && row.Statistics.WaitingBytes <= last.Usage.Free {
				continue
			}
		}
		promised := slices.ContainsFunc(l.volumes, func(v library.Volume) bool {
			return v.Collection == row.Slug && slices.ContainsFunc(v.Copies, func(one library.Copy) bool { return one.Number == n && one.State == library.CopyQueued })
		})
		if !promised {
			needed++ // what is written for a snapshot never goes on two
		}
	}
	return needed, nil
}
