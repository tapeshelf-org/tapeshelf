package collection

import (
	"context"
	"fmt"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about copy 2 and 3 of a collection of snapshots. Each of them has chains of
// its own, written from the NAS. "The second copy of snapshots" in docs/product.md has the rules.
//
//   - A snapshot is taken once, and copy 1 alone decides what it has and when it counts. The
//     others get the same files afterwards, as far as they have not changed since.
//   - Only the newest snapshot goes to another copy, and only if the collection kept the copy
//     when it was taken. So neither the choice of a second copy nor the loss of its tape writes
//     anything at once: the new chain begins with the next snapshot, as one of copy 1 does.
//   - The chains of each copy go from tape to tape by themselves.

// SnapshotCopyJob is the kind of the jobs that write a snapshot to copy 2 or 3.
const SnapshotCopyJob = "snapshot_copy"

// tapesOfCopy returns the tapes of a copy of a collection of snapshots that were ever formatted, the
// first volume first. That is all its chains, see catalog.Tx.Chains.
func (s *state) tapesOfCopy(row catalog.Collection, copy int) ([]library.Tape, error) {
	all, err := library.Tapes(s.ctx, s.q)
	all = slices.DeleteFunc(all, func(t library.Tape) bool { return t.Collection != row.Slug || t.Copy != copy })
	slices.SortStableFunc(all, func(a, b library.Tape) int { return a.Volume - b.Volume })
	return all, err
}

// lastVolume returns the number of the last volume of a copy, or 0.
func lastVolume(own []library.Tape) int {
	if len(own) == 0 {
		return 0
	}
	return own[len(own)-1].Volume
}

// newestChain is the last chain of one copy of a collection. The ones before it have ended, whatever the
// settings are now.
type newestChain struct {
	tapes []int64 // by their numbers in the catalog, the first one first. There are none before the first chain
	may   int     // how many tapes it may take
	// good means that every tape before the last one counts, is not suspect and has not failed its check.
	good bool
	// whole means that a snapshot may still need all of its tapes. So if the last one takes more, the
	// next snapshot can go there.
	whole bool
	// complete means that it has as many tapes as it may take, and nothing else keeps it from going on.
	complete bool
	// goesOn means that a new tape can be the next one of the chain.
	goesOn bool
}

// newestChain returns that of the copy to which the tapes in own belong, all of tapesOfCopy, for a job
// that writes with tapes. A chain ends when it has as many tapes as it may take, when one of them does not
// count any more, is suspect or has failed its check, and when its last tape is of another generation than
// the next one, or gets nothing more by the choice of the user. It does not go on either if the catalog
// lacks the name of a file on one of its tapes, as from before the catalog had these names, because the
// next tape could not say where that file is. That the last one is full ends nothing. Where the tapes are
// does not matter, because nothing is read from them.
func (s *state) newestChain(row catalog.Collection, tapes Tapes, own []library.Tape) (newestChain, error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return newestChain{}, err
	}
	n := newestChain{may: settings.Snapshot.ChainTapes, good: true, whole: true}
	if len(own) == 0 {
		return n, nil
	}
	chains, err := s.tx.Chains(row.ID, own[0].Copy)
	if err != nil || len(chains) == 0 {
		return n, err
	}
	n.tapes = chains[len(chains)-1].Tapes
	good := func(id int64) *library.Tape {
		i := slices.IndexFunc(own, func(t library.Tape) bool { return t.Row == id })
		if i < 0 || own[i].Condition != library.OK || own[i].Suspect || own[i].CheckFailedAt != nil {
			return nil
		}
		return &own[i]
	}
	n.good = !slices.ContainsFunc(n.tapes[:len(n.tapes)-1], func(id int64) bool { return good(id) == nil })
	n.whole = n.good && len(n.tapes) <= n.may
	if last := good(n.tapes[len(n.tapes)-1]); n.whole && last != nil {
		n.complete = len(n.tapes) == n.may && !last.Leaving
		n.goesOn = !n.complete && !last.Leaving && last.Generation == tapes.New && tapes.Append != nil && tapes.Append(last.Generation)
		if n.goesOn {
			n.goesOn, err = s.tx.KnowsNames(chains[len(chains)-1])
		}
	}
	return n, err
}

// ChainNow is what a job that writes to the newest chain of a copy asks while it does that.
type ChainNow struct {
	// Good means that all tapes before the last one still count, so that what they have need not be
	// written again.
	Good bool
	// Whole means that the chain also has no more tapes than it may take now.
	Whole bool
	// GoesOn means that a new tape can be the next one of it.
	GoesOn bool
}

// ChainNow returns that of a copy of a collection of snapshots.
func (c *Collections) ChainNow(ctx context.Context, id string, copy int, tapes Tapes) (now ChainNow, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		now, err = c.ChainNowIn(ctx, q, id, copy, tapes)
		return err
	})
	return now, err
}

// ChainNowIn is ChainNow in a transaction of the caller.
func (c *Collections) ChainNowIn(ctx context.Context, q *gen.Queries, id string, copy int, tapes Tapes) (ChainNow, error) {
	s, row, err := c.one(ctx, q, id)
	if err != nil || Kind(row.Kind) != Snapshot {
		return ChainNow{}, err
	}
	own, err := s.tapesOfCopy(row, copy)
	if err != nil {
		return ChainNow{}, err
	}
	chain, err := s.newestChain(row, tapes, own)
	return ChainNow{Good: chain.good, Whole: chain.whole, GoesOn: chain.goesOn}, err
}

// copy is the number of the copy to which the job writes, 1 for a plan without a job.
func (w *SnapshotWork) copy() int {
	if w == nil {
		return 1
	}
	return max(1, w.Copy)
}

// WorkOnCopy is what a job asks Plan for that is going to write a snapshot to another chain.
func WorkOnCopy(snapshot int64, copy int, set Settings) *SnapshotWork {
	// With the mode full, nothing that is on the tape counts. No job has the number -1.
	return &SnapshotWork{ID: snapshot, Copy: copy, Full: set.Snapshot.Mode == SnapshotFull, Job: -1}
}

// ChainDue is a copy of the newest snapshot of a collection that does not exist, and that no job
// is going to write.
type ChainDue struct {
	Collection string // slug
	Name       string
	// Copy is the number of the missing one, and Keeps how many the collection wants.
	Copy, Keeps int
	Place       string // the id of the place where it belongs, or ""
	Snapshot    catalog.Snapshot
	// From is the tape of the first chain with the snapshot.
	From library.Tape
	// To is the tape of the chain that gets the snapshot, or nil for a new one, and Volume the
	// number of its volume.
	To     *library.Tape
	Volume int
	// Reason is one of ChainWhyNots.
	Reason WhyNot
	Job    int64 // that has ended, for NotCancelled and NotFailed. It can be gone

	version int64
}

// NotHere means that the tape of the chain is at another place, or on its way.
const NotHere WhyNot = "away"

// ChainWhyNots has all reasons that a ChainDue can have.
var ChainWhyNots = []WhyNot{NotYet, NotStopped, NotCancelled, NotFailed, NotBegun, NotSeen, NotBlank, NotDrivable, NotTapeSized, NotHere}

// CanQueue says whether somebody can add the job by hand all the same.
func (d *ChainDue) CanQueue() bool {
	return slices.Contains([]WhyNot{NotYet, NotCancelled, NotFailed, NotBegun, NotBlank, NotHere}, d.Reason)
}

// ChainsDue returns what is missing on copy 2 and 3 of the collections of snapshots, and why no
// job writes it. It reads no files, except to make a plan that is kept until something changes.
func (c *Collections) ChainsDue(ctx context.Context, tapes Tapes) ([]ChainDue, error) {
	type found struct {
		ChainDue
		row   catalog.Collection
		rules ItemRules
		work  *SnapshotWork
		in    plan.Input
		open  map[int64]int
		chain newestChain
		own   []library.Tape // of the copy
		scan  int64
	}
	var all []found
	var free *int
	var home string
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		all = nil
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		l, err := s.looking(tapes)
		if err != nil {
			return err
		}
		free = l.blank
		if home, err = library.Home(ctx, q); err != nil {
			return err
		}
		for _, row := range s.rows {
			due, err := l.chainsOf(row)
			if err != nil {
				return err
			}
			for _, d := range due {
				f := found{ChainDue: d, row: row, scan: l.scan}
				if f.own, err = s.tapesOfCopy(row, d.Copy); err != nil {
					return err
				}
				settings, err := decode(Kind(row.Kind), row.Settings)
				if err != nil {
					return err
				}
				f.rules = settings.Items()
				f.work = WorkOnCopy(d.Snapshot.ID, d.Copy, settings)
				on := tapes
				on.Snapshot = f.work
				if f.in, f.open, err = s.planInput(row, on); err != nil {
					return err
				}
				if f.chain, err = s.newestChain(row, on, f.own); err != nil {
					return err
				}
				all = append(all, f)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var due []ChainDue
	for _, f := range all {
		p, err := c.chains.plan(f.row.ID*library.MaxCopies+int64(f.Copy-1), fmt.Sprint(f.row.ID, f.row.Version, f.scan, *f.work, dueRules(f.row, f.in), f.in.Open, f.chain), func() (duePlan, error) {
			_, p, err := c.planSnapshot(ctx, f.row.Statistics, f.rules, *f.work, f.in, f.open, f.chain)
			d := toDue(p)
			for _, v := range p.Volumes {
				if v.Starts && v.Used() {
					d.volume = v.Number
				}
			}
			return d, err
		})
		if err != nil {
			return nil, err
		}
		f.Volume = p.volume
		if i := slices.IndexFunc(f.own, func(t library.Tape) bool { return t.Volume == p.volume }); i >= 0 && !p.newTape {
			f.To = &f.own[i]
		}
		switch {
		case f.Reason != NotYet:
		case p.reason != NotYet:
			f.Reason = p.reason
		case p.newTape && free != nil && *free < 1:
			f.Reason = NotBlank
		case f.To != nil && (f.To.Trip != 0 || f.To.Place != home):
			f.Reason = NotHere
		case p.newTape && free != nil:
			free = new(*free - 1) // the job is going to reserve it
		}
		due = append(due, f.ChainDue)
	}
	return due, nil
}

// chainsOf returns the copies of the newest snapshot of a collection that are missing. NotYet means
// that only the plan and the place of the tape can still find a reason.
func (l *looking) chainsOf(row catalog.Collection) (due []ChainDue, err error) {
	if Kind(row.Kind) != Snapshot || row.Copies < 2 {
		return nil, nil
	}
	jobs, err := job.OfCollection(l.ctx, l.q, row.Slug)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		// After a snapshot that is on its way, another one is the newest.
		if j.Kind == SnapshotCopyJob || j.Kind == SnapshotJob && j.Scheduled == nil {
			return nil, nil
		}
	}
	all, err := l.tx.Snapshots(row.ID)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	holds, err := l.tx.SnapshotHolds()
	if err != nil {
		return nil, err
	}
	tapes, err := library.Tapes(l.ctx, l.q)
	if err != nil {
		return nil, err
	}
	newest := all[0]
	on := map[int]library.Tape{} // by the number of the copy, whatever has become of the tape
	for _, t := range newest.Tapes {
		if i := slices.IndexFunc(tapes, func(known library.Tape) bool { return known.Row == t.Tape }); i >= 0 {
			on[tapes[i].Copy] = tapes[i]
		}
	}
	for n := 2; n <= min(newest.Copies, row.Copies); n++ {
		if _, there := on[n]; there {
			continue
		}
		d := ChainDue{Collection: row.Slug, Name: row.Name, Copy: n, Keeps: row.Copies, Snapshot: newest, From: on[1], version: row.Version}
		if places := l.copyPlaces[row.ID]; n-2 < len(places) {
			d.Place = places[n-2]
		}
		hold, held := holds[catalog.SnapshotCopy{Snapshot: newest.ID, Copy: n}]
		switch {
		case State(row.State) == Stopped:
			d.Reason = NotStopped
		case !l.mayBegin:
			d.Reason = NotBegun
		case held && hold.Failed:
			d.Reason, d.Job = NotFailed, hold.Job
		case held:
			d.Reason, d.Job = NotCancelled, hold.Job
		case l.unseen(row):
			d.Reason = NotSeen
		default:
			d.Reason = NotYet
		}
		due = append(due, d)
	}
	return due, nil
}

// StillDueOnChain returns what a transaction that adds the job for d asks first: whether nothing
// is in the way yet.
func (c *Collections) StillDueOnChain(d ChainDue, tapes Tapes) func(context.Context, *gen.Queries) error {
	return func(ctx context.Context, q *gen.Queries) error {
		s, row, err := c.one(ctx, q, d.Collection)
		if err != nil {
			return err
		}
		l, err := s.looking(tapes)
		if err != nil {
			return err
		}
		all, err := l.chainsOf(row)
		if err != nil {
			return err
		}
		still := slices.ContainsFunc(all, func(now ChainDue) bool {
			return now.Copy == d.Copy && now.Reason == NotYet && now.Snapshot.ID == d.Snapshot.ID && now.version == d.version
		})
		if !still || d.To == nil && l.blank != nil && *l.blank < 1 {
			return fault.New(fault.Conflict, "%s has changed in the meantime.", row.Name)
		}
		return nil
	}
}

// SnapshotForCopy returns the snapshot that a job for another chain writes, the newest one, and the
// tape of the chain that counts and has it already, or "". The error says why a collection has
// nothing to write to this copy.
func (c *Collections) SnapshotForCopy(ctx context.Context, id string, copy int) (newest catalog.Snapshot, on string, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		newest, on = catalog.Snapshot{}, ""
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		switch {
		case Kind(row.Kind) != Snapshot:
			return fault.New(fault.Conflict, "%s is not a collection of snapshots. Its other copies are made from its tapes.", row.Name)
		case copy > row.Copies:
			return fault.New(fault.Conflict, "%s keeps %d of each snapshot, so there is no copy %d.", row.Name, row.Copies, copy)
		}
		all, err := s.tx.Snapshots(row.ID)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return fault.New(fault.Conflict, "%s has no snapshot yet, so there is nothing to write to another chain.", row.Name)
		}
		newest = all[0]
		own, err := s.tapesOfCopy(row, copy)
		for _, t := range own {
			has := slices.ContainsFunc(newest.Tapes, func(on catalog.SnapshotTape) bool { return on.Tape == t.Row })
			if has && t.Condition == library.OK {
				on = t.ID
			}
		}
		return err
	})
	return newest, on, err
}

// SnapshotCopyEnded is for the transaction in which a job ends that was to write a snapshot to
// another chain. Unless it has done that, no other job comes by itself for the newest snapshot,
// also if that is a later one than the job has begun with.
func (c *Collections) SnapshotCopyEnded(ctx context.Context, q *gen.Queries, id string, copy int, ended int64, state job.State, done bool) error {
	s, row, err := c.one(ctx, q, id)
	if notFound(err) || done {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := s.tx.Snapshots(row.ID)
	if err != nil || len(all) == 0 {
		return err
	}
	return s.tx.HoldSnapshotCopy(catalog.SnapshotCopy{Snapshot: all[0].ID, Copy: copy}, &catalog.SnapshotHold{Job: ended, Failed: state != job.Cancelled})
}
