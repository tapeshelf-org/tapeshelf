package collection

import (
	"context"
	"maps"
	"math"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// SnapshotJob is the kind of the jobs that take a snapshot of a collection.
const SnapshotJob = "snapshot"

// SnapshotFull is the SnapshotSettings.Mode in which every snapshot is a full copy.
const SnapshotFull = "full"

// SnapshotWork is what a job that takes a snapshot asks Plan for.
type SnapshotWork struct {
	// Copy is the chain that gets the snapshot. 0 is the first one, like 1.
	Copy int
	// ID is the snapshot once its files are frozen. Before that, the plan is an estimate from
	// what waits in the collection.
	ID int64
	// Full means that the job writes everything again, also on a tape with older snapshots.
	// Before the files are frozen, the settings say that.
	Full bool
	// Job is its number. What it has written already is not written again.
	Job int64
	// Not is a volume that has turned out to have no room, or 0.
	Not int
}

// PlannedSnapshot is what a snapshot needs on its volume.
type PlannedSnapshot struct {
	ID int64 // SnapshotWork.ID
	// Items are those with files that have to be written. It is nil in an estimate.
	Items []int64
	catalog.Amount
	// First means that it is the first snapshot on its tape, so a full copy.
	First bool
}

// planSnapshot says where a snapshot goes: on the newest volume of its chain if everything that this one
// lacks fits there, and otherwise as a full copy on a new one. So a chain never spans two tapes.
// For the plan, all that has to be written is one item, because only that is never divided. So
// the room on a tape is judged as for every other collection.
func (c *Collections) planSnapshot(ctx context.Context, all catalog.Statistics, rules ItemRules, work SnapshotWork, in plan.Input, open map[int64]int) (*PlannedSnapshot, plan.Plan, error) {
	in.Rules = plan.Rules{FillGaps: true}
	var chain int64
	spaces := in.Open
	in.Open = nil
	for tape, number := range open {
		if number != work.Not {
			chain = tape
			in.Open = []plan.Open{spaces[slices.IndexFunc(spaces, func(o plan.Open) bool { return o.Number == number })]}
		}
	}
	s := &PlannedSnapshot{ID: work.ID}
	if chain != 0 {
		taken, err := catalog.In(ctx, c.store.Read()).SnapshotsOnTape(chain)
		if err != nil {
			return nil, plan.Plan{}, err
		}
		s.First = len(taken) == 0
		job := int64(0)
		if work.Full {
			job = work.Job
		}
		estimate := catalog.Amount{Files: all.WaitingFiles, Bytes: all.WaitingBytes}
		if work.Full || s.First {
			estimate = catalog.Amount{Files: all.Files, Bytes: all.Bytes}
		}
		p, err := c.placeSnapshot(ctx, s, estimate, rules, work.ID, chain, job, in)
		if err != nil || p.Volumes[0].Used() {
			return s, p, err
		}
	}
	in.Open, s.First = nil, true
	p, err := c.placeSnapshot(ctx, s, catalog.Amount{Files: all.Files, Bytes: all.Bytes}, rules, work.ID, 0, 0, in)
	for _, o := range slices.Backward(spaces) {
		// A new chain begins, so nothing is added to the old ones.
		p.Volumes = slices.Insert(p.Volumes, 0, plan.Volume{Number: o.Number, Capacity: o.Capacity, Free: o.Free, Closes: true})
	}
	return s, p, err
}

// placeSnapshot makes the plan for what a tape lacks, or for everything if it is 0.
func (c *Collections) placeSnapshot(ctx context.Context, s *PlannedSnapshot, estimate catalog.Amount, rules ItemRules, snapshot, tape, job int64, in plan.Input) (plan.Plan, error) {
	s.Items, s.Amount = nil, estimate
	all := []plan.Item{rules.asOne(estimate)}
	if snapshot != 0 {
		all = nil
		var items []catalog.SnapshotItem
		err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
			items, err = catalog.In(ctx, q).SnapshotItems(snapshot, tape, job)
			return err
		})
		if err != nil {
			return plan.Plan{}, err
		}
		s.Amount = catalog.Amount{}
		for _, i := range items {
			s.Items = append(s.Items, i.ID)
			s.Add(i.Amount)
			extra, entries := rules.onTape(i.Files, i.Bytes, i.Single)
			all = append(all, plan.Item{Bytes: i.Bytes, Extra: extra, Files: int32(i.Files), Entries: int32(entries)})
		}
	}
	in.Items = []plan.Item{together(all)}
	return plan.Make(in), nil
}

// asOne is an item with files of which nobody knows more.
func (r ItemRules) asOne(a catalog.Amount) plan.Item {
	extra, entries := r.onTape(a.Files, a.Bytes, false)
	return plan.Item{Bytes: a.Bytes, Extra: extra, Files: int32(min(a.Files, math.MaxInt32)), Entries: int32(min(entries, math.MaxInt32))}
}

// together makes one item of several, which then go on one volume or on none.
func together(items []plan.Item) (one plan.Item) {
	for _, i := range items {
		one.Bytes, one.Extra = one.Bytes+i.Bytes, one.Extra+i.Extra
		one.Files = int32(min(int64(one.Files)+int64(i.Files), math.MaxInt32))
		one.Entries = int32(min(int64(one.Entries)+int64(i.Entries), math.MaxInt32))
	}
	return one
}

// SnapshotTaken tells everybody that a collection has a new snapshot.
func (c *Collections) SnapshotTaken(id string) { c.bus.Publish(events.SnapshotTaken{Collection: id}) }

// Snapshots returns the complete snapshots of a collection, the newest first.
func (c *Collections) Snapshots(ctx context.Context, id string) (all []catalog.Snapshot, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		all, err = s.tx.Snapshots(row.ID)
		return err
	})
	return all, err
}

// FoldersWithFiles returns the folders of a collection in which the NAS had files at the last
// scan, as paths below the storage folder.
func (c *Collections) FoldersWithFiles(ctx context.Context, id string) (folders []string, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		for _, source := range s.sources {
			if source.Collection != row.ID {
				continue
			}
			totals, err := s.tx.FolderTotals(row.ID, source.Path)
			if err != nil {
				return err
			}
			if totals.Files > 0 {
				folders = append(folders, source.Path)
			}
		}
		return nil
	})
	return folders, err
}

// UnseenFolder returns a folder of a collection whose files no scan has found since the catalog
// came back from the tapes, as a path below the storage folder. ok is false if there is none.
func (c *Collections) UnseenFolder(ctx context.Context, id string) (folder string, ok bool, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		folder, ok = "", false
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		for _, source := range s.sources {
			if source.Collection == row.ID && source.Unseen {
				folder, ok = source.Path, true
			}
		}
		return nil
	})
	return folder, ok, err
}

// RoomForSnapshots returns how many more snapshots fit on the newest tape of a collection if
// each of them is as large as each. It looks at no drive, so it is an estimate from what the
// library knows about the tape.
func (c *Collections) RoomForSnapshots(ctx context.Context, id string, each catalog.Amount) (int, error) {
	var in plan.Input
	var open map[int64]int
	var rules ItemRules
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		settings, err := decode(Kind(row.Kind), row.Settings)
		if err != nil {
			return err
		}
		rules = settings.Items()
		in, open, err = s.planInput(row, Tapes{Append: func(tape.Generation) bool { return true }})
		return err
	})
	in.Open = slices.DeleteFunc(in.Open, func(o plan.Open) bool { return !slices.Contains(slices.Collect(maps.Values(open)), o.Number) })
	if err != nil || len(in.Open) == 0 {
		return 0, err
	}
	in.Rules, in.Items = plan.Rules{FillGaps: true}, []plan.Item{rules.asOne(each)}
	v := plan.Make(in).Volumes[0]
	if !v.Used() {
		return 0, nil
	}
	return 1 + int(max(v.Free-v.Keeps, 0)/max(v.Size, 1)), nil
}
