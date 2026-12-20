package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

// Drive is a tape drive in JSON.
type Drive struct {
	ID            string       `json:"id"`
	Vendor        string       `json:"vendor"`
	Model         string       `json:"model"`
	Generation    string       `json:"generation"`
	Device        string       `json:"device"`
	Firmware      string       `json:"firmware"`
	Role          drives.Role  `json:"role"`
	Version       int64        `json:"version"`
	State         drives.State `json:"state"`
	Loaded        *LoadedTape  `json:"loaded"`
	Job           *int64       `json:"job"`
	TapeAlerts    []string     `json:"tape_alerts"`
	PowerOnHours  int          `json:"power_on_hours"`
	Loads         int          `json:"loads"`
	LastCleanedAt *time.Time   `json:"last_cleaned_at"`
	// CalibratingSince is when tapeshelf noticed that the drive measures a new tape.
	CalibratingSince *time.Time `json:"calibrating_since"`
	// Refusal says why tapeshelf cannot use the drive. Its State is stateUnusable then.
	Refusal string `json:"refusal"`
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
}

func toDrive(d drives.Drive) Drive {
	result := Drive{
		ID: d.Serial, Vendor: d.Vendor, Model: d.Model, Generation: generation(d.Generation), Device: d.Device, Firmware: d.Firmware,
		Role: d.Role, Version: d.Version, State: d.State, PowerOnHours: d.PowerOnHours, Loads: d.Loads,
		// The names are in the package scsi, because the standard defines them.
		TapeAlerts: each(d.Alerts, func(a tape.Alert) string { return scsi.TapeAlert(a).String() }),
	}
	if l := d.Loaded; l != nil {
		result.Loaded = &LoadedTape{Tape: l.Tape, Blank: l.Blank, WriteProtected: l.WriteProtected, LTFS: l.LTFS, Foreign: l.Foreign, Refusal: d.Refusal()}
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

func toListedDrive(d app.ListedDrive) Drive {
	result := toDrive(d.Drive)
	if result.Refusal = d.Refusal; d.Refusal != "" {
		result.State = stateUnusable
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

func (a *API) listDrives(*http.Request) (*response, error) {
	return ok(each(a.app.ListDrives(), toListedDrive))
}

func (a *API) getDrive(r *http.Request) (*response, error) {
	d, err := a.app.ListedDrive(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return ok(toListedDrive(d))
}

func (a *API) ejectDrive(r *http.Request) (*response, error) {
	if err := a.app.EjectDrive(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) testDrive(r *http.Request) (*response, error) {
	return acceptedJob(a.app.TestDrive(r.Context(), r.PathValue("id")))
}

func (a *API) cleanDrive(r *http.Request) (*response, error) {
	return acceptedJob(a.app.CleanDrive(r.Context(), r.PathValue("id")))
}
