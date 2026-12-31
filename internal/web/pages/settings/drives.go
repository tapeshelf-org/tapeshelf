package settings

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// DrivesApp is what the page Drives needs.
type DrivesApp interface {
	Drives() []drives.Drive
	RefusedDrives() []drives.Refused
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	DriveHistories(ctx context.Context) ([]app.DriveHistory, error)
	DriveDevice() string
	DriveWork(ctx context.Context) (app.DriveWork, error)
	Settings(ctx context.Context) (config.Settings, error)
	TryAdoptDrive(ctx context.Context, serial string, mode app.AdoptMode) (app.DriveChange, error)
	AdoptDrive(ctx context.Context, serial string, mode app.AdoptMode) (drives.Drive, error)
	SetDriveRole(ctx context.Context, serial string, version int64, role drives.Role) (drives.Drive, error)
	CheckDrive(ctx context.Context, serial string, tapes []string) (*job.Job, error)
	DriveAgents() remote.HubState
	Versions() app.Versions
	Away(ctx context.Context) (app.Away, error)
	ComputerStatus(token string) switchoff.Status
	PowerOffComputer(ctx context.Context, token string) error
	DrivesUsed()
}

// The fragments. They are the ids of their elements.
const (
	summaryID = "settings-drives-summary"
	drivesID  = "settings-drives-list"
	tapesID   = "settings-drives-tapes"
	ejectID   = "settings-drives-eject"
)

// The fields of the form. The first one is only on the page: without its tick, the setting is 0.
const (
	fieldEject      = "eject"
	fieldEjectAfter = "drives.eject_after_minutes"
)

type DrivesHandler struct {
	render render.Renderer
	live   *sse.Live
	app    DrivesApp
	now    func() time.Time
}

// NewDrives registers the fragments of the page. now is time.Now, except in tests.
func NewDrives(rd render.Renderer, live *sse.Live, a DrivesApp, now func() time.Time) *DrivesHandler {
	h := &DrivesHandler{render: rd, live: live, app: a, now: now}
	live.Add(summaryID, access.Read, h.summary, events.DriveUpdated{})
	live.Add(drivesID, access.Read, h.list, events.DriveUpdated{}, events.JobUpdated{}, events.TapeUpdated{}, events.QueueChanged{})
	live.Add(ejectID, access.Read, func(ctx context.Context) (templ.Component, error) {
		s, err := h.app.Settings(ctx)
		if err != nil {
			return nil, err
		}
		return EjectForm(newEject(s, entry{})), nil
	}, events.SettingsUpdated{})
	live.Add(writingID, access.Read, func(ctx context.Context) (templ.Component, error) {
		s, err := h.app.Settings(ctx)
		if err != nil {
			return nil, err
		}
		return WritingForm(newWriting(s, entry{})), nil
	}, events.SettingsUpdated{})
	live.Add(tapesID, access.Read, h.tapes, events.DriveUpdated{}, events.TapeUpdated{})
	// The drives of other computers are below the cards of these, and the progress of a job says how
	// much waits in a spool.
	live.Add(computersID, access.Read, func(ctx context.Context) (templ.Component, error) { return h.computers(ctx, entry{}) }, events.DriveUpdated{}, events.JobUpdated{}, events.JobProgress{}, events.TapeUpdated{}, events.QueueChanged{}, events.SettingsUpdated{})
	return h
}

func (h *DrivesHandler) Page(w http.ResponseWriter, r *http.Request) {
	h.app.DrivesUsed() // a person looks at the drives now
	live := h.live.Page(r)
	vm := DrivesPageVM{
		Knocks: live.Fragment(elsewhere.KnocksID), Computers: live.Fragment(computersID), Drives: live.Fragment(drivesID), Tapes: live.Fragment(tapesID), Eject: live.Fragment(ejectID), Writing: live.Fragment(writingID), Device: deviceOf(h.app.Drives()),
		Finds: h.app.DriveDevice() == config.AnyDrive,
	}
	vm.Status = live.Fragment(summaryID)
	vm.Shell = live.Shell(copy.Drives, layout.Drives)
	vm.Buy = ui.BtnProps{Label: copy.SettingsDriveBuy, Href: routes.Migration(), Size: ui.Size40}
	h.render.OK(w, r, DrivesPage(vm))
}

func (h *DrivesHandler) formID() string { return ejectID }

func (h *DrivesHandler) answer(_ context.Context, s config.Settings, e entry) (templ.Component, error) {
	return EjectForm(newEject(s, e)), nil
}

func (h *DrivesHandler) changes(before config.Settings, sent url.Values) changes {
	set, after := changes{}, before.Drives.EjectAfterMinutes
	switch on, ok := ticked(sent, fieldEject); {
	case !ok:
	case on:
		set.number(sent, fieldEjectAfter, after)
	case after.Value != 0:
		set.put(fieldEjectAfter, 0)
	}
	return set
}

func (h *DrivesHandler) places() map[string]place { return ejectPlaces }

var ejectPlaces = map[string]place{fieldEjectAfter: {fieldEjectAfter, copy.SettingsEjectAfter}}

// Adopt gives the jobs to a drive. The setup has the same button.
func (h *DrivesHandler) Adopt(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.AdoptDrive(r.Context(), r.PathValue("id"), app.AdoptMode(r.FormValue("mode")))
	h.live.Answer(w, r, drivesID, err)
}

// SetRole changes the role of a drive.
func (h *DrivesHandler) SetRole(w http.ResponseWriter, r *http.Request) {
	version, _ := strconv.ParseInt(r.FormValue("version"), 10, 64) // 0 is refused like a missing one
	_, err := h.app.SetDriveRole(r.Context(), r.PathValue("id"), version, drives.Role(r.FormValue("role")))
	if app.IsStale(err) {
		h.live.AnswerStale(w, r, drivesID, fault.New(fault.Conflict, copy.SettingsDriveStale)) // nothing is typed in this form
		return
	}
	h.live.Answer(w, r, drivesID, err)
}

// Check queues the compatibility check with every tape that the drive has not read yet.
func (h *DrivesHandler) Check(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CheckDrive(r.Context(), r.PathValue("id"), nil)
	h.live.Answer(w, r, drivesID, err)
}

func (h *DrivesHandler) summary(context.Context) (templ.Component, error) {
	return Summary(newSummary(h.app.DriveAgents(), h.app.Drives(), len(h.app.RefusedDrives()))), nil
}

// begun are the states of a job that can have a drive.
var begun = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped}

func (h *DrivesHandler) list(ctx context.Context) (templ.Component, error) {
	hub, list := h.app.DriveAgents(), h.app.Drives()
	elsewhere := onComputers(hub, list)
	d, err := h.load(ctx, hub, list, func(one drives.Drive) bool { _, ok := elsewhere[one.Serial]; return !ok })
	if err != nil {
		return nil, err
	}
	vm := newDriveList(d, h.now())
	vm.How = howToConnect(h.app.DriveDevice())
	vm.Refused = newRefused(h.app.RefusedDrives())
	return DriveList(vm), nil
}

// load gets what the cards of the drives need. Only those that show says can get a question about
// what they are for, because that costs a dry run of the change.
func (h *DrivesHandler) load(ctx context.Context, hub remote.HubState, list []drives.Drive, show func(drives.Drive) bool) (driveData, error) {
	jobs, err := h.app.Jobs(ctx, begun, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return driveData{}, err
	}
	histories := fetch.Get(ctx, &err, h.app.DriveHistories)
	tapes := fetch.Get(ctx, &err, h.app.Tapes)
	work := fetch.Get(ctx, &err, h.app.DriveWork)
	if err != nil {
		return driveData{}, err
	}
	d := driveData{hub: hub, list: list, histories: histories, jobs: jobs.Items, tapes: len(tapes), work: work, decide: map[string]decision{}, version: h.app.Versions().Tapeshelf}
	for _, one := range list {
		if one.Chosen() || one.State == drives.StateGone || !show(one) {
			continue
		}
		instead, err := h.app.TryAdoptDrive(ctx, one.Serial, app.AdoptReplace)
		busy, _ := errors.AsType[*fault.Error](err)
		if err == nil || busy != nil && busy.Code == fault.DriveBusy {
			var together app.DriveChange
			if together, err = h.app.TryAdoptDrive(ctx, one.Serial, app.AdoptAdd); err == nil {
				d.decide[one.Serial] = decision{instead, together, busy, app.HasPlan(one.Generation, list, tapes)}
			}
		}
		if err != nil && !errors.Is(err, tape.ErrDriveGone) { // since a moment ago, and an event follows
			return driveData{}, err
		}
	}
	return d, nil
}

func (h *DrivesHandler) tapes(ctx context.Context) (templ.Component, error) {
	tapes, err := h.app.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	return TapeTable(newTapeTable(h.app.Drives(), tapes)), nil
}
