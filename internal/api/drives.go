package api

import (
	"context"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

// Drive is a tape drive in JSON.
type Drive struct {
	ID         string       `json:"id"`
	Vendor     string       `json:"vendor"`
	Model      string       `json:"model"`
	Generation string       `json:"generation"`
	Device     string       `json:"device"`
	Firmware   string       `json:"firmware"`
	Role       drives.Role  `json:"role"`
	Version    int64        `json:"version"`
	State      drives.State `json:"state"`
	Loaded     *LoadedTape  `json:"loaded"`
	Job        *int64       `json:"job"`
	Cleaning   bool         `json:"cleaning"`
	// What the drive does not say is null.
	TapeAlerts    []string   `json:"tape_alerts"`
	PowerOnHours  *int       `json:"power_on_hours"`
	Loads         *int       `json:"loads"`
	LastCleanedAt *time.Time `json:"last_cleaned_at"`
	AddedAt       *time.Time `json:"added_at"`
	TapesWritten  int        `json:"tapes_written"`
	// Reads is null if no job had a tape in the drive yet.
	Reads *DriveReads `json:"reads"`
	// CalibratingSince is when tapeshelf noticed that the drive measures a new tape.
	CalibratingSince *time.Time `json:"calibrating_since"`
	// Refusal says why tapeshelf cannot use the drive. Its State is stateUnusable then.
	Refusal string `json:"refusal"`
}

// DriveReads is how well a drive has read in the last 90 days, in JSON.
type DriveReads struct {
	CountedSince time.Time `json:"counted_since"`
	Uses         int       `json:"uses"`
	Corrected    *int64    `json:"corrected"`
	Failed       int64     `json:"failed"`
}

// stateUnusable is for the drives that the registry leaves out.
const stateUnusable drives.State = "unusable"

// LoadedTape is the tape in a drive in JSON.
type LoadedTape struct {
	Tape           string `json:"tape"`
	Blank          bool   `json:"blank"`
	WriteProtected bool   `json:"write_protected"`
	LTFS           bool   `json:"ltfs"`
	Foreign        bool   `json:"foreign"`
	// Refusal says why tapeshelf never writes to this kind of tape in this drive.
	Refusal string `json:"refusal"`
	// Stay is another one as soon as it may be another tape.
	Stay string `json:"stay"`
	// EjectsAt is when the tape comes out by itself if no job needs it until then, or null.
	EjectsAt *time.Time `json:"ejects_at"`
	// Kept is after KeepTape, and Stuck after the drive did not give the tape out.
	Kept  bool `json:"kept"`
	Stuck bool `json:"stuck"`
}

func toDrive(d drives.Drive, h app.DriveHistory) Drive {
	result := Drive{
		ID: d.Serial, Vendor: d.Vendor, Model: d.Model, Generation: generation(d.Generation), Device: d.Device, Firmware: d.Firmware,
		Role: d.Role, Version: d.Version, State: d.State, PowerOnHours: d.PowerOnHours, Loads: d.Loads,
		Cleaning: d.Cleaning, TapesWritten: h.TapesWritten,
	}
	if !d.AddedAt.IsZero() {
		result.AddedAt = new(d.AddedAt.UTC())
	}
	if d.AlertsKnown {
		// The names are in the package scsi, because the standard defines them.
		result.TapeAlerts = each(d.Alerts, func(a tape.Alert) string { return scsi.TapeAlert(a).String() })
	}
	if r := h.Reads; r != nil {
		result.Reads = &DriveReads{CountedSince: r.Since.UTC(), Uses: r.Uses, Corrected: r.Corrected, Failed: r.Failed}
	}
	if l := d.Loaded; l != nil {
		result.Loaded = &LoadedTape{Tape: l.Tape, Blank: l.Blank, WriteProtected: l.WriteProtected, LTFS: l.LTFS, Foreign: l.Foreign, Refusal: d.Refusal(), Stay: l.Stay, Kept: l.Leaving.Kept, Stuck: l.Leaving.Stuck}
		if at := l.Leaving.At; !at.IsZero() {
			result.Loaded.EjectsAt = new(at.UTC())
		}
	}
	if d.Job != 0 {
		result.Job = &d.Job
	}
	if !d.CleanedAt.IsZero() {
		result.LastCleanedAt = new(d.CleanedAt.UTC())
	}
	if !d.Calibrating.IsZero() {
		result.CalibratingSince = new(d.Calibrating.UTC())
	}
	return result
}

// generation returns a generation as in "lto5", or "" if it is not known.
func generation(g tape.Generation) string {
	if g == 0 {
		return ""
	}
	return g.String()
}

func (a *API) listDrives(r *http.Request) (*response, error) {
	list := []Drive{}
	for _, d := range a.app.ListDrives() {
		one, err := a.listedDrive(r.Context(), d)
		if err != nil {
			return nil, err
		}
		list = append(list, one)
	}
	return ok(list)
}

// driveResource adds what the catalog knows about the drive.
func (a *API) driveResource(ctx context.Context, d drives.Drive) (Drive, error) {
	h, err := a.app.DriveHistory(ctx, d.Serial)
	return toDrive(d, h), err
}

// listedDrive is driveResource, also for a drive that cannot be used. That one has no history.
func (a *API) listedDrive(ctx context.Context, d app.ListedDrive) (Drive, error) {
	if d.Refusal == "" {
		return a.driveResource(ctx, d.Drive)
	}
	result := toDrive(d.Drive, app.DriveHistory{})
	result.State, result.Refusal = stateUnusable, d.Refusal
	return result, nil
}

func (a *API) getDrive(r *http.Request) (*response, error) {
	d, err := a.app.ListedDrive(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	one, err := a.listedDrive(r.Context(), d)
	if err != nil {
		return nil, err
	}
	return ok(one)
}

func (a *API) ejectDrive(r *http.Request) (*response, error) {
	stay, err := stayOf(r)
	if err != nil {
		return nil, err
	}
	if err := a.app.EjectDrive(r.Context(), r.PathValue("id"), stay); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) keepTape(r *http.Request) (*response, error) {
	stay, err := stayOf(r)
	if err != nil {
		return nil, err
	}
	if err := a.app.KeepTape(r.Context(), r.PathValue("id"), stay); err != nil {
		return nil, err
	}
	return done()
}

// stayOf returns which tape the caller has seen in the drive, or "".
func stayOf(r *http.Request) (string, error) {
	var body struct {
		Stay string `json:"stay"`
	}
	err := readBody(r, &body)
	return body.Stay, err
}

func (a *API) testDrive(r *http.Request) (*response, error) {
	return acceptedJob(a.app.TestDrive(r.Context(), r.PathValue("id")))
}

func (a *API) cleanDrive(r *http.Request) (*response, error) {
	return acceptedJob(a.app.CleanDrive(r.Context(), r.PathValue("id")))
}

// DriveChange is what is different when a drive gets the jobs, in JSON.
type DriveChange struct {
	// Replaces are serial numbers. The lists of tapes have their numbers.
	Replaces    []string `json:"replaces"`
	Writes      []string `json:"writes"`
	OnlyReads   []string `json:"only_reads"`
	CannotRead  []string `json:"cannot_read"`
	Closes      []string `json:"closes"`
	CountsBlank bool     `json:"count_blank_tapes"`
}

func readMode(r *http.Request) (app.AdoptMode, error) {
	var body struct {
		Mode app.AdoptMode `json:"mode"`
	}
	err := readBody(r, &body)
	return body.Mode, err
}

func (a *API) adoptDrive(r *http.Request) (*response, error) {
	mode, err := readMode(r)
	if err != nil {
		return nil, err
	}
	d, err := a.app.AdoptDrive(r.Context(), r.PathValue("id"), mode)
	if err != nil {
		return nil, err
	}
	one, err := a.driveResource(r.Context(), d)
	if err != nil {
		return nil, err
	}
	return ok(one)
}

func (a *API) planDrive(r *http.Request) (*response, error) {
	mode, err := readMode(r)
	if err != nil {
		return nil, err
	}
	c, err := a.app.TryAdoptDrive(r.Context(), r.PathValue("id"), mode)
	if err != nil {
		return nil, err
	}
	list := func(ids []string) []string { return append([]string{}, ids...) }
	return ok(DriveChange{
		Replaces: each(c.From, func(d drives.Drive) string { return d.Serial }), Writes: list(c.Tapes.Writes), OnlyReads: list(c.Tapes.ReadsOnly),
		CannotRead: list(c.Tapes.Unreadable), Closes: list(c.Tapes.Closes), CountsBlank: c.CountBlank,
	})
}
