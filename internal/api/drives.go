package api

import (
	"context"
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// Drive is a tape drive in JSON.
type Drive struct {
	ID         string `json:"id"`
	Vendor     string `json:"vendor"`
	Model      string `json:"model"`
	Generation string `json:"generation"`
	Device     string `json:"device"`
	// Computer is another computer that has the drive, see GET /drive-agents, or empty.
	Computer  string       `json:"computer"`
	Firmware  string       `json:"firmware"`
	Role      drives.Role  `json:"role"`
	Version   int64        `json:"version"`
	Dismissed bool         `json:"dismissed"`
	State     drives.State `json:"state"`
	Loaded    *LoadedTape  `json:"loaded"`
	Job       *int64       `json:"job"`
	Cleaning  bool         `json:"cleaning"`
	// What the drive does not say is null.
	TapeAlerts    []string          `json:"tape_alerts"`
	PowerOnHours  *int              `json:"power_on_hours"`
	Loads         *int              `json:"loads"`
	Temperature   *DriveTemperature `json:"temperature"`
	LastCleanedAt *time.Time        `json:"last_cleaned_at"`
	AddedAt       *time.Time        `json:"added_at"`
	TapesWritten  int               `json:"tapes_written"`
	// Reads is null if no job had a tape in the drive yet.
	Reads *DriveReads `json:"reads"`
	// Check is null if the drive has checked no tape and no job is going to.
	Check *DriveCheck `json:"check"`
	// CalibratingSince is when tapeshelf noticed that the drive measures a new tape.
	CalibratingSince *time.Time `json:"calibrating_since"`
	// SwitchedOffAt is when tapeshelf has switched off the computer of a drive that is gone since.
	SwitchedOffAt *time.Time `json:"switched_off_at"`
	// Refusal says why tapeshelf cannot use the drive. Its State is stateUnusable then.
	Refusal string `json:"refusal"`
}

// DriveTemperature is what a drive has said about its temperature, in JSON.
type DriveTemperature struct {
	Celsius int `json:"celsius"`
	// LimitCelsius is the one that the drive names itself.
	LimitCelsius *int      `json:"limit_celsius"`
	ReadAt       time.Time `json:"read_at"`
}

// DriveReads is how well a drive has read in the last 90 days, in JSON.
type DriveReads struct {
	CountedSince time.Time `json:"counted_since"`
	Uses         int       `json:"uses"`
	Corrected    *int64    `json:"corrected"`
	Failed       int64     `json:"failed"`
}

// DriveCheck is whether a drive can read the tapes that others have written, in JSON.
type DriveCheck struct {
	FilesPerTape int           `json:"files_per_tape"`
	Job          *int64        `json:"job"`
	Next         string        `json:"next"`
	Checked      []CheckedTape `json:"checked"`
	Left         []string      `json:"left"`
}

// CheckedTape is what came of one tape in JSON.
type CheckedTape struct {
	Tape       string    `json:"tape"`
	Readable   bool      `json:"readable"`
	Files      int       `json:"files"`
	Unreadable int       `json:"unreadable"`
	CheckedAt  time.Time `json:"checked_at"`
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
	// Used means that a job has worked with the tape since it was inserted, or may have.
	Used bool `json:"used"`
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
		ID: d.Serial, Vendor: d.Vendor, Model: d.Model, Generation: generation(d.Generation), Device: d.Device, Computer: d.Computer, Firmware: d.Firmware,
		Role: d.Role, Version: d.Version, Dismissed: d.Dismissed, State: d.State, PowerOnHours: d.PowerOnHours, Loads: d.Loads,
		Cleaning: d.Cleaning, TapesWritten: h.TapesWritten,
	}
	if t := d.Temperature; t != nil {
		result.Temperature = &DriveTemperature{Celsius: t.Celsius, LimitCelsius: t.Limit, ReadAt: t.ReadAt.UTC()}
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
	if c := h.Check; c != nil {
		result.Check = &DriveCheck{FilesPerTape: c.Files, Next: c.Next, Left: append([]string{}, c.Left...), Checked: each(c.Checked, func(t app.CheckedTape) CheckedTape {
			return CheckedTape{Tape: t.Tape, Readable: t.Readable, Files: t.Files, Unreadable: t.Unreadable, CheckedAt: t.At.UTC()}
		})}
		if c.Job != 0 {
			result.Check.Job = &c.Job
		}
	}
	if l := d.Loaded; l != nil {
		result.Loaded = &LoadedTape{Tape: l.Tape, Blank: l.Blank, WriteProtected: l.WriteProtected, LTFS: l.LTFS, Foreign: l.Foreign, Used: l.Used, Refusal: d.Refusal(), Stay: l.Stay, Kept: l.Leaving.Kept, Stuck: l.Leaving.Stuck}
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
	if !d.OffSince.IsZero() {
		result.SwitchedOffAt = new(d.OffSince.UTC())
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

func (a *API) checkDrive(r *http.Request) (*response, error) {
	var body struct {
		Tapes []string `json:"tapes"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return acceptedJob(a.app.CheckDrive(r.Context(), r.PathValue("id"), body.Tapes))
}

// DriveChange is what is different when a drive gets the jobs, in JSON.
type DriveChange struct {
	// Replaces are serial numbers. The lists of tapes have their numbers.
	Replaces []string `json:"replaces"`
	// Roles are those that change, without the drives in Replaces.
	Roles       []DriveRole `json:"roles"`
	Writes      []string    `json:"writes"`
	OnlyReads   []string    `json:"only_reads"`
	CannotRead  []string    `json:"cannot_read"`
	Closes      []string    `json:"closes"`
	CountsBlank bool        `json:"count_blank_tapes"`
}

// DriveRole is the role that a drive gets, in JSON.
type DriveRole struct {
	Drive string      `json:"drive"`
	Role  drives.Role `json:"role"`
}

func readMode(r *http.Request) (app.AdoptMode, error) {
	var body struct {
		Mode app.AdoptMode `json:"mode"`
	}
	err := readBody(r, &body)
	return body.Mode, err
}

func (a *API) changeDrive(r *http.Request) (*response, error) {
	var body struct {
		Version int64       `json:"version"`
		Role    drives.Role `json:"role"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	d, err := a.app.SetDriveRole(r.Context(), r.PathValue("id"), body.Version, body.Role)
	return a.changedDrive(r, d, err)
}

func (a *API) dismissDrive(r *http.Request) (*response, error) {
	d, err := a.app.DismissDrive(r.Context(), r.PathValue("id"))
	return a.changedDrive(r, d, err)
}

func (a *API) changedDrive(r *http.Request, d drives.Drive, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	one, err := a.driveResource(r.Context(), d)
	if err != nil {
		return nil, err
	}
	return ok(one)
}

func (a *API) adoptDrive(r *http.Request) (*response, error) {
	mode, err := readMode(r)
	if err != nil {
		return nil, err
	}
	d, err := a.app.AdoptDrive(r.Context(), r.PathValue("id"), mode)
	return a.changedDrive(r, d, err)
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
		Replaces: each(c.From, func(d drives.Drive) string { return d.Serial }), Roles: each(c.Roles, func(r drives.RoleOf) DriveRole { return DriveRole{r.Serial, r.Role} }), Writes: list(c.Tapes.Writes), OnlyReads: list(c.Tapes.ReadsOnly),
		CannotRead: list(c.Tapes.Unreadable), Closes: list(c.Tapes.Closes), CountsBlank: c.CountBlank,
	})
}
