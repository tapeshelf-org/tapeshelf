package catalog

import (
	"math"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Hold keeps tapeshelf from writing a collection by itself after a job that has left
// something behind. The catalog drops it when the state or the settings of the collection change.
type Hold struct {
	Collection int64 // its number
	Job        int64
	Reason     HoldReason
	Waiting    int64 // bytes that waited in the collection when the job ended
}

// HoldReason says how the job has ended.
type HoldReason string

const (
	HoldCancelled      HoldReason = "cancelled"
	HoldFailed         HoldReason = "failed"
	HoldNothingWritten HoldReason = "nothing_written"
	// HoldUnreachable is for a job that the user has finished without the files that it could
	// not reach.
	HoldUnreachable HoldReason = "unreachable"
)

// Holds returns all of them by the number of their collections.
func (t Tx) Holds() (map[int64]Hold, error) {
	rows, err := t.q.ListWriteHolds(t.ctx)
	holds := make(map[int64]Hold, len(rows))
	for _, r := range rows {
		holds[r.CollectionID] = Hold{Collection: r.CollectionID, Job: r.Job, Reason: HoldReason(r.Reason), Waiting: r.WaitingBytes}
	}
	return holds, err
}

// SetHold takes the place of the hold that the collection has.
func (t Tx) SetHold(h Hold) error {
	return t.q.SetWriteHold(t.ctx, gen.SetWriteHoldParams{CollectionID: h.Collection, Job: h.Job, Reason: string(h.Reason), WaitingBytes: h.Waiting})
}

// DropHold does nothing if the collection has none.
func (t Tx) DropHold(collection int64) error { return t.q.DeleteWriteHold(t.ctx, collection) }

// SnapshotTurns returns when each collection had its last turn for a snapshot, by its number:
// the newest complete snapshot, or the last turn that has passed without one. What can only be
// from a clock that was wrong does not count, or it would keep the next one away for years.
func (t Tx) SnapshotTurns(now time.Time) (map[int64]time.Time, error) {
	taken, err := t.q.ListLastSnapshots(t.ctx, now.AddDate(0, 0, 1).Unix())
	if err != nil {
		return nil, err
	}
	// The user can remove one turn after the other that is still to come.
	skips, err := t.q.ListSnapshotSkips(t.ctx, now.AddDate(5, 0, 0).Unix())
	turns := map[int64]time.Time{}
	for _, r := range taken {
		turns[r.CollectionID] = time.Unix(r.TakenAt, 0)
	}
	for _, r := range skips {
		if at := time.Unix(r.SkippedAt, 0); at.After(turns[r.CollectionID]) {
			turns[r.CollectionID] = at
		}
	}
	return turns, err
}

// SkippedSnapshot returns the turn that SkipSnapshot has recorded for a collection, or zero if
// there is none or if there was a complete snapshot since.
func (t Tx) SkippedSnapshot(collection int64) (time.Time, error) {
	skips, err := t.q.ListSnapshotSkips(t.ctx, math.MaxInt64)
	i := slices.IndexFunc(skips, func(s gen.SnapshotSkip) bool { return s.CollectionID == collection })
	if err != nil || i < 0 {
		return time.Time{}, err
	}
	at := time.Unix(skips[i].SkippedAt, 0)
	taken, err := t.Snapshots(collection)
	if slices.ContainsFunc(taken, func(s Snapshot) bool { return !s.TakenAt.Before(at) }) {
		return time.Time{}, err
	}
	return at, err
}

// SkipSnapshot records a turn of a collection that has passed without a snapshot, or that is not
// going to have one.
func (t Tx) SkipSnapshot(collection int64, at time.Time) error {
	return t.q.SetSnapshotSkip(t.ctx, gen.SetSnapshotSkipParams{CollectionID: collection, SkippedAt: at.Unix()})
}

// LastScan returns the newest scan, or nil if there was none.
func (t Tx) LastScan() (*ScanRecord, error) {
	rows, err := t.q.ListLastScans(t.ctx, 1)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return new(toScanRecord(rows[0])), nil
}
