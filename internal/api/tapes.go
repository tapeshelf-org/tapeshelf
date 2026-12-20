package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// Tape is a tape in JSON.
type Tape struct {
	ID            string        `json:"id"`
	Barcode       string        `json:"barcode"`
	Generation    string        `json:"generation"`
	Collection    string        `json:"collection"`
	Volume        int           `json:"volume"`
	CopyNumber    int           `json:"copy_number"`
	State         library.State `json:"state"`
	Suspect       bool          `json:"suspect"`
	Version       int64         `json:"version"`
	Place         string        `json:"place"`
	Trip          *int64        `json:"trip"`
	UsedBytes     int64         `json:"used_bytes"`
	CapacityBytes int64         `json:"capacity_bytes"`
	WrittenAt     *time.Time    `json:"written_at"`
	LastCheckAt   *time.Time    `json:"last_check_at"`
	NextCheckAt   *time.Time    `json:"next_check_at"`
	LabelPrinted  bool          `json:"label_printed"`
	ReplacedBy    string        `json:"replaced_by"`
	MissingFiles  int64         `json:"missing_files"`
	Note          string        `json:"note"`
}

// Volume is a volume of a collection in JSON.
type Volume struct {
	Collection    string              `json:"collection"`
	Number        int                 `json:"number"`
	State         library.VolumeState `json:"state"`
	UsedBytes     int64               `json:"used_bytes"`
	CapacityBytes int64               `json:"capacity_bytes"`
	PlannedBytes  *int64              `json:"planned_bytes"` // null where nobody makes a plan
	MissingBytes  *int64              `json:"missing_bytes"` // null where nobody makes a plan
	Copies        []Copy              `json:"copies"`
}

// Copy is a copy of a volume in JSON.
type Copy struct {
	Number int               `json:"number"`
	Tape   string            `json:"tape"`
	Place  string            `json:"place"`
	State  library.CopyState `json:"state"`
}

func toTape(t library.Tape) Tape {
	result := Tape{
		ID: t.ID, Barcode: t.Barcode, Generation: generation(t.Generation), Collection: t.Collection, Volume: t.Volume, CopyNumber: t.Copy,
		State: t.State, Suspect: t.Suspect, Version: t.Version, Place: t.Place, UsedBytes: t.Usage.Used(), CapacityBytes: t.Usage.Capacity,
		WrittenAt: utc(t.WrittenAt), LastCheckAt: utc(t.CheckedAt), NextCheckAt: utc(t.NextCheckAt),
		LabelPrinted: t.LabelPrinted, ReplacedBy: t.ReplacedBy, MissingFiles: t.Missing, Note: t.Note,
	}
	if t.Trip != 0 {
		result.Trip = &t.Trip
	}
	return result
}

func toVolume(v library.Volume) Volume {
	return Volume{
		Collection: v.Collection, Number: v.Number, State: v.State, UsedBytes: v.Usage.Used(), CapacityBytes: v.Usage.Capacity,
		Copies: each(v.Copies, func(c library.Copy) Copy { return Copy{c.Number, c.Tape, c.Place, c.State} }),
	}
}

func toPlannedVolume(v collection.PlannedVolume) Volume {
	result := toVolume(v.Volume)
	result.PlannedBytes, result.MissingBytes = &v.Adds, &v.Missing
	return result
}

func (a *API) listTapes(r *http.Request) (*response, error) {
	tapes, err := a.app.Tapes(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(tapes, toTape))
}

func (a *API) getTape(r *http.Request) (*response, error) {
	t, err := a.app.Tape(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) updateTape(r *http.Request) (*response, error) {
	var body struct {
		Version int64   `json:"version"`
		Place   *string `json:"place"`
		Note    *string `json:"note"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.EditTape(r.Context(), r.PathValue("id"), body.Version, library.Changes{Place: body.Place, Note: body.Note})
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) listVolumes(r *http.Request) (*response, error) {
	volumes, err := a.app.Volumes(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return ok(each(volumes, toPlannedVolume))
}
