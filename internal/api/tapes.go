package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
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
	NoEnd         bool          `json:"no_end"` // of data, after a power cut; it never counts again
	Version       int64         `json:"version"`
	Place         string        `json:"place"`
	Trip          *int64        `json:"trip"`
	UsedBytes     int64         `json:"used_bytes"`
	CapacityBytes int64         `json:"capacity_bytes"`
	OwnBytes      *int64        `json:"own_bytes"` // of the files in /_tapeshelf/; null if it is not known
	WrittenAt     *time.Time    `json:"written_at"`
	LastCheckAt   *time.Time    `json:"last_check_at"`
	FailedCheckAt *time.Time    `json:"failed_check_at"` // null unless a check has failed after last_check_at
	NextCheckAt   *time.Time    `json:"next_check_at"`
	LabelPrinted  bool          `json:"label_printed"`
	ReplacedBy    string        `json:"replaced_by"`
	FirstVolume   *int          `json:"first_volume"`  // of several, up to volume
	OlderCopyOf   string        `json:"older_copy_of"` // the newer tape of which this one is an older copy
	Mark          *Mark         `json:"mark"`          // null for a tape that needs no note
	MissingFiles  int64         `json:"missing_files"`
	Note          string        `json:"note"`
}

// Mark is the note on an old tape that says what has become of it, in JSON.
type Mark struct {
	State   library.MarkState `json:"state"`
	Text    string            `json:"text"`
	Missing []string          `json:"missing"` // what could not be written
	At      time.Time         `json:"at"`
}

// Volume is a volume of a collection in JSON.
type Volume struct {
	Collection    string              `json:"collection"`
	Number        int                 `json:"number"`
	FirstVolume   *int                `json:"first_volume"` // of several on its tape, up to number
	State         library.VolumeState `json:"state"`
	UsedBytes     int64               `json:"used_bytes"`
	CapacityBytes int64               `json:"capacity_bytes"`
	PlannedBytes  *int64              `json:"planned_bytes"` // null where nobody makes a plan
	MissingBytes  *int64              `json:"missing_bytes"` // null where nobody makes a plan
	Copies        []Copy              `json:"copies"`
	OlderCopies   []Copy              `json:"older_copies"` // tapes with a part of the volume
}

// Copy is a copy of a volume in JSON.
type Copy struct {
	Number int               `json:"number"`
	Tape   string            `json:"tape"`
	Place  string            `json:"place"`
	State  library.CopyState `json:"state"`
	// Complete is false for a copy that protects nothing yet, also if it is "written".
	Complete bool `json:"complete"`
}

func toTape(t library.Tape) Tape {
	result := Tape{
		ID: t.ID, Barcode: t.Barcode, Generation: generation(t.Generation), Collection: t.Collection, Volume: t.Volume, CopyNumber: t.Copy,
		State: t.State, Suspect: t.Suspect, NoEnd: t.NoEndAt != nil, Version: t.Version, Place: t.Place, UsedBytes: t.Usage.Used(), CapacityBytes: t.Usage.Capacity,
		OwnBytes: t.OwnBytes, WrittenAt: utc(t.WrittenAt), LastCheckAt: utc(t.CheckedAt), FailedCheckAt: utc(t.CheckFailedAt), NextCheckAt: utc(t.NextCheckAt),
		LabelPrinted: t.LabelPrinted, ReplacedBy: t.ReplacedBy, MissingFiles: t.Missing, Note: t.Note,
	}
	if t.Trip != 0 {
		result.Trip = &t.Trip
	}
	if t.FirstVolume != 0 {
		result.FirstVolume = &t.FirstVolume
	}
	result.OlderCopyOf = t.PartOf
	if m := t.Mark; m != nil {
		result.Mark = &Mark{m.State, t.MarkText(), append([]string{}, m.Missing...), m.At.UTC()}
	}
	return result
}

func toVolume(v library.Volume) Volume {
	toCopy := func(c library.Copy) Copy { return Copy{c.Number, c.Tape, c.Place, c.State, c.Complete()} }
	result := Volume{
		Collection: v.Collection, Number: v.Number, State: v.State, UsedBytes: v.Usage.Used(), CapacityBytes: v.Usage.Capacity,
		Copies: each(v.Copies, toCopy), OlderCopies: each(v.Older, func(c library.OlderCopy) Copy { return toCopy(c.Copy) }),
	}
	if v.First != 0 {
		result.FirstVolume = &v.First
	}
	return result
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
