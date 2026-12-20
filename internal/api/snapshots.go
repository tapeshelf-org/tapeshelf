package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

// Snapshot is the folders of a collection at one time, in JSON.
type Snapshot struct {
	ID         int64     `json:"id"`
	Collection string    `json:"collection"`
	Tape       string    `json:"tape"`
	TakenAt    time.Time `json:"taken_at"`
	Kind       string    `json:"kind"` // full or changes
	SizeBytes  int64     `json:"size_bytes"`
	Files      int64     `json:"files"`
	New        int64     `json:"new"`
	Changed    int64     `json:"changed"`
	Deleted    int64     `json:"deleted"`
	LeftOut    int64     `json:"left_out"`
}

func toSnapshot(collection string, s app.Snapshot) Snapshot {
	kind := "changes"
	if s.Full {
		kind = "full"
	}
	return Snapshot{
		ID: s.ID, Collection: collection, Tape: s.Tape, TakenAt: s.TakenAt.UTC(), Kind: kind, SizeBytes: s.SizeBytes,
		Files: s.Files, New: s.New, Changed: s.Changed, Deleted: s.Deleted, LeftOut: s.LeftOut,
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
