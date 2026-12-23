package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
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
	// OnlyDamaged is what only tapes have that are marked as damaged.
	OnlyDamaged RestoreDamaged `json:"only_damaged"`
	// The rest is only for a restore with as_of.
	AsOf         *time.Time `json:"as_of"`
	LeftOut      int64      `json:"left_out"`
	LeftOutFiles []string   `json:"left_out_files"`
	OnNoTape     int64      `json:"on_no_tape"`
}

// RestoreTape is a tape that a restore reads, in JSON.
type RestoreTape struct {
	ID         string `json:"id"`
	Place      string `json:"place"`
	InDrive    bool   `json:"in_drive"`
	CannotRead bool   `json:"cannot_read"` // no drive here can
	Damaged    bool   `json:"damaged"`
	Files      int64  `json:"files"`
	Bytes      int64  `json:"bytes"`
}

// RestoreDamaged is a part of a restore, in JSON.
type RestoreDamaged struct {
	Files     int64    `json:"files"`
	Bytes     int64    `json:"bytes"`
	Estimated bool     `json:"estimated"`
	Tapes     []string `json:"tapes"`
}

func toRestorePlan(p *restoring.Plan) RestorePlan {
	var asOf *time.Time
	if p.AsOf != nil {
		asOf = new(p.AsOf.UTC())
	}
	return RestorePlan{
		Title: p.Title, To: p.To, OnConflict: p.OnConflict, Files: p.Files, Bytes: p.Bytes, Estimated: p.About, Missing: p.Missing, FreeBytes: p.Free,
		Tapes: each(p.Tapes, func(t collection.OnTapes) RestoreTape {
			return RestoreTape{
				ID: t.Tape.ID, Place: t.Tape.Place, InDrive: slices.Contains(p.InDrive, t.Tape.ID),
				CannotRead: slices.Contains(p.CannotRead, t.Tape.ID), Damaged: t.Tape.Condition == library.Damaged, Files: t.Files, Bytes: t.Bytes,
			}
		}),
		Seconds: int64(p.Takes.Seconds()), Own: p.Own, Original: p.Original,
		OnlyDamaged: RestoreDamaged{p.Rest.Files, p.Rest.Bytes, p.Rest.About, append([]string{}, p.Rest.Damaged()...)},
		AsOf:        asOf, LeftOut: p.LeftOut, LeftOutFiles: append([]string{}, p.LeftOutFiles...), OnNoTape: p.OnNoTape,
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
