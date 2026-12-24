package app

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// Snapshots is what the page Snapshots shows about a collection of the kind snapshot.
type Snapshots struct {
	Taken []Snapshot // the newest first
	// Next is nil if nothing is scheduled; see collection.Collection.NextSnapshot.
	Next *NextSnapshot
	// EachBytes is about how large the next ones are, or 0 if nobody can know yet. Room is
	// how many more of these fit on the newest tape, and RoomInChain counts the tapes too that
	// its chain may still take.
	EachBytes         int64
	Room, RoomInChain int
	// GoesOn means that a new tape can be the next one of the newest chain. Otherwise a new tape begins a
	// new chain with a full copy.
	GoesOn bool
	// Job takes a snapshot or is in the queue for one, so that no other can be taken now. It is
	// nil if there is none, or if it is only scheduled.
	Job *job.Job
	// Skipped is the last turn of the schedule, if it has passed without a snapshot or if
	// somebody has taken it out of the queue. Then it can be a day to come. Otherwise it is zero.
	Skipped time.Time
	// First says why no job takes the first snapshot yet. It is nil if there is one, if the
	// collection has a snapshot, or if it cannot get one; see collection.Collections.ToQueue.
	First *collection.NotQueued
	// Copies is why other chains do not have the newest snapshot, and CopyJob is the job that
	// writes it there, or nil.
	Copies  []ChainDue
	CopyJob *job.Job
}

// Snapshot is the folders of a collection at one time. The snapshots with the same Chain are a
// chain: the first one is a full copy, and the later ones have what changed since the one
// before.
type Snapshot struct {
	ID   int64
	Tape string // that lists the snapshot
	InChain
	TakenAt   time.Time
	Full      bool
	SizeBytes int64 // written for it
	Files     int64 // in the folders at that time, without LeftOut
	// What is different from the snapshot before, also in a full copy that begins a new chain.
	// The first snapshot of a collection has everything new.
	Changed, New, Deleted int64
	// LeftOut are files that changed or could not be read while the snapshot was written. It
	// does not have them.
	LeftOut int64
	// Copies are the tapes of the other chains that have it, also those that do not count any
	// more. Tape is the one of the first chain, which decides what the snapshot is.
	Copies []SnapshotCopy
}

// InChain says where a snapshot is in a chain that can go over several tapes.
type InChain struct {
	Chain string // the tape with which the chain begins
	// Needs are the other tapes that have files of the snapshot, the earliest first. The numbers are from the time when
	// it was taken. So a restore can need fewer, because tapes of other chains have the same files.
	Needs []string
	// FilesFrom is how many files of the snapshot are on each of Needs. It is nil if the catalog does not say that.
	FilesFrom []int64
}

// SnapshotCopy is a snapshot on copy 2 or 3 of its collection, a chain of its own.
type SnapshotCopy struct {
	Copy int
	Tape string
	InChain
	Full      bool
	SizeBytes int64
	// Lacks is how many files of the snapshot this tape does not have, because they had changed
	// before they were written there.
	Lacks int64
}

// NextSnapshot is the one that is scheduled, with the size that it would have now.
type NextSnapshot struct {
	At        time.Time
	SizeBytes int64
}

// Snapshots returns the snapshots of a collection that are whole. One that a job is writing
// appears when it was read back.
func (a *App) Snapshots(ctx context.Context, id string) (Snapshots, error) {
	c, err := a.collections.Get(ctx, id)
	if err != nil {
		return Snapshots{}, err
	}
	if c.Kind != collection.Snapshot {
		return Snapshots{}, fault.New(fault.NotFound, "%s is not a collection of snapshots.", c.Name)
	}
	taken, err := a.collections.Snapshots(ctx, id)
	if err != nil {
		return Snapshots{}, err
	}
	tapes := map[int]string{}
	for _, v := range c.Volumes {
		for _, one := range v.Copies {
			if one.Number == 1 {
				tapes[v.Number] = one.Tape
			}
		}
		tapes[v.Number] += "" // also a volume without copy 1
	}
	if err := a.oldTapes(ctx, id, tapes); err != nil {
		return Snapshots{}, err
	}
	var all Snapshots
	if err := a.whyNoSnapshot(ctx, c, len(taken) > 0, &all); err != nil {
		return Snapshots{}, err
	}
	known, err := a.library.Tapes(ctx)
	if err != nil {
		return Snapshots{}, err
	}
	for _, s := range taken {
		on := tapes[s.Volume]
		all.Taken = append(all.Taken, Snapshot{
			Copies: otherCopies(s, known), InChain: inChain(s, on, known),
			ID: s.ID, Tape: on, TakenAt: s.TakenAt, Full: s.Full, SizeBytes: s.Bytes, Files: s.Files,
			Changed: s.Changed, New: s.New, Deleted: s.Deleted, LeftOut: s.LeftOut,
		})
	}
	each := eachSnapshot(*c, taken)
	if all.EachBytes = each.Bytes; each.Bytes > 0 {
		if all.Room, err = a.collections.RoomForSnapshots(ctx, id, each); err != nil {
			return Snapshots{}, err
		}
	}
	if all.RoomInChain, all.GoesOn, err = a.collections.RoomInChain(ctx, id, each); err != nil {
		return Snapshots{}, err
	}
	if c.NextSnapshot.IsZero() {
		return all, nil
	}
	tapesNow := collection.TapesFor(a.drives.List())
	tapesNow.Snapshot = &collection.SnapshotWork{}
	planned, err := a.collections.Plan(ctx, id, tapesNow, false)
	if err != nil {
		return Snapshots{}, err
	}
	all.Next = &NextSnapshot{At: c.NextSnapshot}
	if planned.Snapshot != nil { // somebody may have stopped the collection in the meantime
		all.Next.SizeBytes = planned.Snapshot.Bytes
	}
	return all, nil
}

// otherCopies returns on which tapes of the other chains a snapshot is.
func otherCopies(s catalog.Snapshot, tapes []library.Tape) (all []SnapshotCopy) {
	for _, on := range s.Tapes {
		i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.Row == on.Tape })
		if i < 0 || tapes[i].Copy < 2 {
			continue
		}
		all = append(all, SnapshotCopy{tapes[i].Copy, tapes[i].ID, inChain(s, tapes[i].ID, tapes), on.Full, on.Bytes, on.Lacks})
	}
	slices.SortStableFunc(all, func(a, b SnapshotCopy) int { return a.Copy - b.Copy })
	return all
}

// inChain says with which tape the chain of one that has a snapshot begins, and which others the snapshot needs. If
// the catalog does not say that, it names every earlier tape of the chain.
func inChain(s catalog.Snapshot, id string, tapes []library.Tape) (in InChain) {
	i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		return InChain{Chain: id}
	}
	tape := tapes[i]
	in.Chain = cmp.Or(tape.Chain, id)
	var needs, files []int64
	if at := slices.IndexFunc(s.Tapes, func(on catalog.SnapshotTape) bool { return on.Tape == tape.Row }); at >= 0 {
		needs, files = s.Tapes[at].Needs, s.Tapes[at].FilesFrom
	}
	var others []library.Tape
	for _, t := range tapes {
		if t.ID != id && (slices.Contains(needs, t.Row) || needs == nil && t.Chain != "" && t.Chain == tape.Chain && t.Volume < tape.Volume) {
			others = append(others, t)
		}
	}
	slices.SortStableFunc(others, func(a, b library.Tape) int { return cmp.Compare(a.Volume, b.Volume) })
	for _, t := range others {
		in.Needs = append(in.Needs, t.ID)
		if at := slices.Index(needs, t.Row); at >= 0 && at < len(files) {
			in.FilesFrom = append(in.FilesFrom, files[at])
		}
	}
	return in
}

// oldTapes adds the tape to each volume that has none in use any more, such as one that was
// retired. What is on it is still history.
func (a *App) oldTapes(ctx context.Context, id string, tapes map[int]string) error {
	if !slices.Contains(slices.Collect(maps.Values(tapes)), "") {
		return nil
	}
	all, err := a.library.Tapes(ctx)
	for _, t := range all {
		if number, ok := tapes[t.Volume]; ok && number == "" && t.Collection == id && t.Copy == 1 && t.UUID != "" {
			tapes[t.Volume] = t.ID
		}
	}
	return err
}

// whyNoSnapshot fills in Job, Skipped and First.
func (a *App) whyNoSnapshot(ctx context.Context, c *collection.Collection, has bool, all *Snapshots) error {
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return err
	}
	all.Job = snapshotJob(page.Items, c.ID)
	if i := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind == collection.SnapshotCopyJob && j.Collection == c.ID }); i >= 0 {
		all.CopyJob = &page.Items[i]
	}
	if c.Copies > 1 {
		if all.Copies, err = a.ChainsNotQueued(ctx); err != nil {
			return err
		}
		all.Copies = slices.DeleteFunc(all.Copies, func(d ChainDue) bool { return d.Collection != c.ID })
	}
	if all.Skipped, err = a.collections.SkippedSnapshot(ctx, c.ID); err != nil {
		return err
	}
	if has || all.Job != nil || c.State != collection.Active || !all.Skipped.IsZero() {
		return nil
	}
	// This also looks at the other collections, because they may need the last blank tape.
	due, err := a.collections.Due(ctx, collection.TapesFor(a.drives.List()))
	if i := slices.IndexFunc(due, func(n collection.NotQueued) bool { return n.Snapshot && n.Collection == c.ID }); i >= 0 {
		all.First = &due[i]
	}
	return err
}

// snapshotJob returns the job of a collection that takes a snapshot and is not only scheduled,
// or nil. There is one at most.
func snapshotJob(jobs []job.Job, id string) *job.Job {
	i := slices.IndexFunc(jobs, func(j job.Job) bool {
		return j.Kind == collection.SnapshotJob && j.Collection == id && j.State != job.Scheduled
	})
	if i < 0 {
		return nil
	}
	return &jobs[i]
}

// TakeSnapshot is "Snapshot now". If the next snapshot of the collection is scheduled, its job
// begins now, before the rest of the queue. Either way, the schedule is counted from this
// snapshot on.
func (a *App) TakeSnapshot(ctx context.Context, id string) (*job.Job, error) {
	if _, err := a.collections.Get(ctx, id); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, archiving.SnapshotSpec(id))
}

// snapshotNow adds a job that takes a snapshot for somebody. A collection has one job at a time,
// so the one that is scheduled for another day takes its place.
func (a *App) snapshotNow(ctx context.Context, spec job.Spec) (*job.Job, error) {
	j, err := a.jobs.Queue(ctx, spec)
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || !a.isScheduled(ctx, f) {
		return j, err
	}
	return a.jobs.RunNow(ctx, f.Details["job"].(int64))
}

// isScheduled says whether a job was refused only because of one that waits for its day.
func (a *App) isScheduled(ctx context.Context, refused *fault.Error) bool {
	id, ok := refused.Details["job"].(int64)
	if !ok || refused.Code != fault.Conflict {
		return false
	}
	other, err := a.jobs.Get(ctx, id)
	return err == nil && other.State == job.Scheduled
}

// eachSnapshot estimates the next snapshots: as large as everything if each one is a full copy,
// and otherwise like the last ones with changes.
func eachSnapshot(c collection.Collection, taken []catalog.Snapshot) (each catalog.Amount) {
	if c.Settings.Snapshot.Mode == collection.SnapshotFull {
		return catalog.Amount{Files: c.Statistics.Files, Bytes: c.Statistics.Bytes}
	}
	if lately := collection.Lately(taken); lately != nil {
		return *lately
	}
	return catalog.Amount{}
}
