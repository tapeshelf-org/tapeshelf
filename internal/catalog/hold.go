package catalog

import "github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"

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

// LastScan returns the newest scan, or nil if there was none.
func (t Tx) LastScan() (*ScanRecord, error) {
	rows, err := t.q.ListLastScans(t.ctx, 1)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return new(toScanRecord(rows[0])), nil
}
