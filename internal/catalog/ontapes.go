package catalog

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Contents is what the catalog can say about everything on one tape without looking at its
// files. Each number comes from a sum that the catalog keeps anyway, so a list of hundreds of
// tapes costs nothing, whatever is on them.
type Contents struct {
	Files int64
	// Snapshots are those on a tape of a snapshot collection, without the one in the making.
	Snapshots int
	// Oldest and Newest are the first days of the months from which the photos are. They are
	// nil for a tape without photos, and for the second copy of them: the catalog counts each
	// photo on the first tape that has it. Nobody has added up the dates of other files.
	Oldest, Newest *time.Time
}

// OnTapes returns what is on the tapes, by their numbers in the catalog. A tape from which
// nothing can be read any more is missing.
func (c *Catalog) OnTapes(ctx context.Context) (map[int64]Contents, error) {
	all := map[int64]Contents{}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		files, err := In(ctx, q).FilesOnTapes()
		if err != nil {
			return err
		}
		for tape, n := range files {
			all[tape] = Contents{Files: n}
		}
		snapshots, err := q.CountSnapshotsOnTapes(ctx)
		if err != nil {
			return err
		}
		for _, r := range snapshots {
			if r.Snapshots > 0 {
				one := all[r.ID]
				one.Snapshots = int(r.Snapshots)
				all[r.ID] = one
			}
		}
		months, err := q.ListMonthsOnTapes(ctx)
		for _, r := range months {
			one := all[r.TapeID]
			one.Oldest, one.Newest = new(firstDay(r.Oldest)), new(firstDay(r.Newest))
			all[r.TapeID] = one
		}
		return err
	})
	return all, err
}

// firstDay is for a month such as 201912.
func firstDay(month int64) time.Time {
	return time.Date(int(month/100), time.Month(month%100), 1, 0, 0, 0, 0, time.Local)
}
