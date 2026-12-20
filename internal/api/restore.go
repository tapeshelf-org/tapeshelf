package api

import (
	"net/http"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// RestorePlan is what a job would restore, in JSON.
type RestorePlan struct {
	Title      string           `json:"title"`
	To         string           `json:"to"`
	OnConflict storage.Conflict `json:"on_conflict"`
	Files      int64            `json:"files"`
	Bytes      int64            `json:"bytes"`
	Estimated  bool             `json:"estimated"`
	Missing    int              `json:"missing"`
	FreeBytes  *int64           `json:"free_bytes"` // null if the files go to several disks
	Tapes      []RestoreTape    `json:"tapes"`
	Seconds    int64            `json:"seconds"`
	Own        string           `json:"own_folder"`
	Original   string           `json:"original_folder"`
}

// RestoreTape is a tape that a restore reads, in JSON.
type RestoreTape struct {
	ID      string `json:"id"`
	Place   string `json:"place"`
	InDrive bool   `json:"in_drive"`
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"`
}

func toRestorePlan(p *restoring.Plan) RestorePlan {
	return RestorePlan{
		Title: p.Title, To: p.To, OnConflict: p.OnConflict, Files: p.Files, Bytes: p.Bytes, Estimated: p.About, Missing: p.Missing, FreeBytes: p.Free,
		Tapes: each(p.Tapes, func(t collection.OnTapes) RestoreTape {
			return RestoreTape{ID: t.Tape.ID, Place: t.Tape.Place, InDrive: slices.Contains(p.InDrive, t.Tape.ID), Files: t.Files, Bytes: t.Bytes}
		}),
		Seconds: int64(p.Takes.Seconds()), Own: p.Own, Original: p.Original,
	}
}

func (a *API) planJob(r *http.Request) (*response, error) {
	spec, err := readSpec(r)
	if err != nil {
		return nil, err
	}
	p, err := a.app.DryRunJob(r.Context(), spec.Kind, spec.Params)
	if err != nil {
		return nil, err
	}
	return ok(toRestorePlan(p))
}
