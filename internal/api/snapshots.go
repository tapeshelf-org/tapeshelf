package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
)

// Snapshot is the folders of a collection at one time, in JSON.
type Snapshot struct {
	ID         int64     `json:"id"`
	Collection string    `json:"collection"`
	Tape       string    `json:"tape"`
	Chain      string    `json:"chain"` // the tape with which the chain begins
	Needs      []string  `json:"needs"` // the other tapes with files of the snapshot
	TakenAt    time.Time `json:"taken_at"`
	Kind       string    `json:"kind"` // full or changes
	SizeBytes  int64     `json:"size_bytes"`
	Files      int64     `json:"files"`
	New        int64     `json:"new"`
	Changed    int64     `json:"changed"`
	Deleted    int64     `json:"deleted"`
	LeftOut    int64     `json:"left_out"`
	// Copies are the same snapshot on the other chains of the collection.
	Copies []SnapshotCopy `json:"copies"`
}

// SnapshotCopy is a snapshot on copy 2 or 3 of its collection, in JSON.
type SnapshotCopy struct {
	Copy      int      `json:"copy"`
	Tape      string   `json:"tape"`
	Chain     string   `json:"chain"`
	Needs     []string `json:"needs"`
	Kind      string   `json:"kind"` // full or changes
	SizeBytes int64    `json:"size_bytes"`
	Lacks     int64    `json:"lacks"`
}

func kindOf(full bool) string {
	if full {
		return "full"
	}
	return "changes"
}

func toSnapshot(collection string, s app.Snapshot) Snapshot {
	return Snapshot{
		ID: s.ID, Collection: collection, Tape: s.Tape, Chain: s.Chain, Needs: append([]string{}, s.Needs...), TakenAt: s.TakenAt.UTC(), Kind: kindOf(s.Full), SizeBytes: s.SizeBytes,
		Files: s.Files, New: s.New, Changed: s.Changed, Deleted: s.Deleted, LeftOut: s.LeftOut,
		Copies: each(s.Copies, func(c app.SnapshotCopy) SnapshotCopy {
			return SnapshotCopy{c.Copy, c.Tape, c.Chain, append([]string{}, c.Needs...), kindOf(c.Full), c.SizeBytes, c.Lacks}
		}),
	}
}

func (a *API) listSnapshots(r *http.Request) (*response, error) {
	id := r.PathValue("id")
	all, err := a.app.Snapshots(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(each(all.Taken, func(s app.Snapshot) Snapshot { return toSnapshot(id, s) }))
}

func (a *API) takeSnapshot(r *http.Request) (*response, error) {
	return acceptedJob(a.app.TakeSnapshot(r.Context(), r.PathValue("id")))
}
