// Package overview is the first page: what is on tape and what waits, what every
// collection is doing, the drives, and what somebody has to do next.
//
// It has three states. Two are here: everyday use, which also gets along with a library
// that has nothing yet, and the banner for a new drive, a fragment that is hidden
// without one. The state of the first day after the setup comes with tapeshelf-ndq.4;
// page.templ says where.
package overview

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs. It changes nothing: every button of the page belongs to a
// collection, a tape or a drive.
type App interface {
	Overview(ctx context.Context) (app.Overview, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Drives() []drives.Drive
	Scan(ctx context.Context) (scan.Status, error)
}

// The fragments. They are the ids of their elements.
const (
	statusID      = "overview-status"
	newDrivesID   = "overview-new-drives"
	tilesID       = "overview-tiles"
	collectionsID = "overview-collections"
	undecidedID   = "overview-undecided"
	drivesID      = "overview-drives"
	nextID        = "overview-next"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the page. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	live.Add(statusID, access.Read, h.status, events.TapeUpdated{}, events.CollectionUpdated{}, events.ScanDone{})
	live.Add(newDrivesID, access.Read, h.newDrives, events.DriveUpdated{})
	live.Add(tilesID, access.Read, h.tiles, events.TapeUpdated{}, events.TripUpdated{}, events.CollectionUpdated{}, events.ScanDone{}, events.QueueChanged{}, events.JobUpdated{})
	live.Add(undecidedID, access.Read, h.undecided, events.CollectionUpdated{}, events.ScanDone{})

	// These three show how far a job is, so they are loaded every second while one
	// runs. They must not need anything that takes long.
	live.Add(collectionsID, access.Read, h.collections, events.JobProgress{}, events.JobUpdated{}, events.QueueChanged{},
		events.CollectionUpdated{}, events.ScanDone{}, events.TapeUpdated{}, events.DriveUpdated{})
	live.Add(drivesID, access.Read, h.drives, events.JobProgress{}, events.JobUpdated{}, events.DriveUpdated{})
	live.Add(nextID, access.Read, h.next, events.JobProgress{}, events.JobUpdated{}, events.QueueChanged{},
		events.TapeUpdated{}, events.TripUpdated{}, events.CollectionUpdated{})
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		Status:      live.Fragment(statusID),
		NewDrives:   live.Fragment(newDrivesID),
		Tiles:       live.Fragment(tilesID),
		Collections: live.Fragment(collectionsID),
		Undecided:   live.Fragment(undecidedID),
		Drives:      live.Fragment(drivesID),
		Next:        live.Fragment(nextID),
		Shell:       live.Shell(copy.Overview, layout.Overview),
	}))
}

// What the fragments load.

var (
	underWay = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped}
	notEnded = append([]job.State{job.Queued, job.Scheduled}, underWay...)
)

func (h *Handler) jobs(ctx context.Context, states []job.State) ([]job.Job, error) {
	page, err := h.app.Jobs(ctx, states, paging.Request{Limit: paging.MaxLimit})
	return page.Items, err
}

func (h *Handler) status(ctx context.Context) (templ.Component, error) {
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	return Status(newStatus(o, len(all), last, h.now())), nil
}

// fromOverview loads a fragment that needs nothing else.
func (h *Handler) fromOverview(ctx context.Context, show func(app.Overview) templ.Component) (templ.Component, error) {
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return show(o), nil
}

func (h *Handler) newDrives(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return NewDrives(newNewDrives(o.NewDrives)) })
}

func (h *Handler) tiles(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return Tiles(newTiles(o)) })
}

func (h *Handler) undecided(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return Undecided(newUndecided(o)) })
}

func (h *Handler) next(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return Next(newNext(o, h.now())) })
}

func (h *Handler) collections(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.jobs(ctx, notEnded)
	if err != nil {
		return nil, err
	}
	return Collections(newCollections(all, jobs, h.app.Drives(), h.now())), nil
}

func (h *Handler) drives(ctx context.Context) (templ.Component, error) {
	jobs, err := h.jobs(ctx, underWay)
	if err != nil {
		return nil, err
	}
	return Drives(newDrives(h.app.Drives(), jobs)), nil
}
