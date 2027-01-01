// Package overview is the first page: what is on tape and what waits, what every
// collection is doing, the drives, and what somebody has to do next.
//
// It has three states: everyday use, which also gets along with a library that has nothing
// yet; the banner for a new drive, a fragment that is hidden without one; and the first day
// after the setup, in first_day.go, as long as app.Overview.FirstDay is there.
package overview

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/askbuffer"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page needs. All other buttons of the page belong to a collection, a tape
// or a drive.
type App interface {
	Overview(ctx context.Context) (app.Overview, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	NotQueued(ctx context.Context) ([]collection.NotQueued, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	TapeRequest(ctx context.Context, id int64) (app.TapeRequest, error)
	TapesWithoutEnd(ctx context.Context) ([]app.Problem, error)
	Drives() []drives.Drive
	DriveAgents() remote.HubState
	Scan(ctx context.Context) (scan.Status, error)
	PreviewProgress(ctx context.Context) (*preview.Status, error)
	TapeContents(ctx context.Context) (map[string]app.TapeContents, error)
	jobs.CopiesApp
	HideChecklist(ctx context.Context) error
	DismissDrive(ctx context.Context, serial string) (drives.Drive, error)
	askbuffer.App
	elsewhere.App
}

// The fragments. They are the ids of their elements.
const (
	statusID      = "overview-status"
	decisionID    = "overview-decision"
	newDrivesID   = "overview-new-drives"
	firstDayID    = "overview-first-day"
	tilesID       = "overview-tiles"
	collectionsID = "overview-collections"
	undecidedID   = "overview-undecided"
	drivesID      = "overview-drives"
	nextID        = "overview-next"
	bufferID      = "overview-buffer"
	awayID        = "overview-away"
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
	live.Add(statusID, access.Read, h.status, events.TapeUpdated{}, events.CollectionUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.SetupUpdated{})
	live.Add(decisionID, access.Read, h.decisions, events.JobUpdated{}, events.DriveUpdated{}, events.ProblemOpened{}, events.ProblemResolved{}, events.TapeUpdated{})
	live.Add(newDrivesID, access.Read, h.newDrives, events.DriveUpdated{}, events.TapeUpdated{})
	live.Add(tilesID, access.Read, h.tiles, events.TapeUpdated{}, events.TripUpdated{}, events.CollectionUpdated{}, events.ScanDone{}, events.QueueChanged{}, events.JobUpdated{},
		events.SetupUpdated{}, events.BlankTapesChanged{}, events.DriveUpdated{})
	live.Add(firstDayID, access.Read, h.firstDay, events.JobUpdated{}, events.QueueChanged{}, events.TapeUpdated{}, events.DriveUpdated{}, events.CollectionUpdated{},
		events.ScanDone{}, events.SetupUpdated{}, events.BlankTapesChanged{})
	askbuffer.Add(live, bufferID, a)
	elsewhere.Add(live, awayID, a, now)
	live.Add(undecidedID, access.Read, h.undecided, events.CollectionUpdated{}, events.ScanDone{})

	// These three show how far a job is, and the first one what a scan has found, so they are
	// loaded every second while one runs. They must not need anything that takes long.
	live.Add(collectionsID, access.Read, h.collections, events.JobProgress{}, events.JobUpdated{}, events.QueueChanged{},
		events.CollectionUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.TapeUpdated{}, events.DriveUpdated{}, events.SetupUpdated{}, events.BlankTapesChanged{},
		events.PreviewsProgress{})
	live.Add(drivesID, access.Read, h.drives, events.JobProgress{}, events.JobUpdated{}, events.DriveUpdated{}, events.TapeUpdated{}, events.SetupUpdated{})
	live.Add(nextID, access.Read, h.next, events.JobProgress{}, events.JobUpdated{}, events.QueueChanged{},
		events.TapeUpdated{}, events.TripUpdated{}, events.CollectionUpdated{}, events.ScanDone{}, events.DriveUpdated{}, events.SetupUpdated{}, events.BlankTapesChanged{})
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(h.once(r.Context()))
	live := h.live.Page(r)
	vm := PageVM{
		Status:      live.Fragment(statusID),
		Decisions:   live.Fragment(decisionID),
		NewDrives:   live.Fragment(newDrivesID),
		Buffer:      live.Fragment(bufferID),
		Away:        live.Fragment(awayID),
		Tiles:       live.Fragment(tilesID),
		Collections: live.Fragment(collectionsID),
		Undecided:   live.Fragment(undecidedID),
		Drives:      live.Fragment(drivesID),
		Next:        live.Fragment(nextID),
	}
	// Nobody sees the end of the setup on this page, so on all other days the page does not
	// need the card, also not a hidden one.
	if _, is := h.onFirstDay(r.Context()); is {
		vm.FirstDay = live.Fragment(firstDayID)
	}
	vm.Shell = live.Shell(copy.Overview, layout.Overview)
	h.render.OK(w, r, Page(vm))
}

// onceKey is the key of what once adds to a context.
type onceKey struct{}

// once lets all fragments of a page share one answer of app.Overview, which takes several
// queries. So their numbers also fit together.
func (h *Handler) once(ctx context.Context) context.Context {
	return context.WithValue(ctx, onceKey{}, sync.OnceValues(func() (app.Overview, error) { return h.app.Overview(ctx) }))
}

// overview returns the answer of the page, or a new one for a fragment that is loaded alone.
func (h *Handler) overview(ctx context.Context) (app.Overview, error) {
	if shared, ok := ctx.Value(onceKey{}).(func() (app.Overview, error)); ok {
		return shared()
	}
	return h.app.Overview(ctx)
}

// HideChecklist closes the card "Setup is done" for good.
func (h *Handler) HideChecklist(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, firstDayID, h.app.HideChecklist(r.Context()))
}

// DismissDrive hides the banner of a new drive.
func (h *Handler) DismissDrive(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.DismissDrive(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, newDrivesID, err)
}

// What the fragments load.

var underWay = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped}

func (h *Handler) jobs(ctx context.Context, states []job.State) ([]job.Job, error) {
	page, err := h.app.Jobs(ctx, states, paging.Request{Limit: paging.MaxLimit})
	return page.Items, err
}

func (h *Handler) status(ctx context.Context) (templ.Component, error) {
	o, err := h.overview(ctx)
	if err != nil {
		return nil, err
	}
	if o.FirstDay != nil {
		return Status(newFirstStatus(o.FirstDay.Plan, o.Collections)), nil
	}
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	return Status(newStatus(o, last, h.now())), nil
}

// ofCollections leaves out jobs such as a drive test, which say nothing about the first tape.
func ofCollections(jobs []job.Job) (all []job.Job) {
	for _, j := range jobs {
		if j.Collection != "" {
			all = append(all, j)
		}
	}
	return all
}

// fromOverview loads a fragment that needs nothing else.
func (h *Handler) fromOverview(ctx context.Context, show func(app.Overview) templ.Component) (templ.Component, error) {
	o, err := h.overview(ctx)
	if err != nil {
		return nil, err
	}
	return show(o), nil
}

// decisions has the jobs that wait until somebody has said what becomes of the tape in the drive, and the tapes
// without an end of data.
func (h *Handler) decisions(ctx context.Context) (templ.Component, error) {
	waiting, err := h.jobs(ctx, []job.State{job.Waiting})
	if err != nil {
		return nil, err
	}
	var asked []app.TapeRequest
	for _, j := range waiting {
		if !jobs.AsksAboutTape(j) {
			continue
		}
		r, err := h.app.TapeRequest(ctx, j.ID)
		if err != nil {
			return nil, err
		}
		asked = append(asked, r)
	}
	noEnds, err := h.app.TapesWithoutEnd(ctx)
	if err != nil {
		return nil, err
	}
	return Decisions(newDecisions(asked, noEnds, h.now())), nil
}

func (h *Handler) newDrives(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return NewDrives(newNewDrives(o.NewDrives)) })
}

func (h *Handler) tiles(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component {
		if o.FirstDay != nil {
			return Tiles(newFirstTiles(o))
		}
		return Tiles(newTiles(o))
	})
}

func (h *Handler) undecided(ctx context.Context) (templ.Component, error) {
	return h.fromOverview(ctx, func(o app.Overview) templ.Component { return Undecided(newUndecided(o)) })
}

func (h *Handler) next(ctx context.Context) (templ.Component, error) {
	o, err := h.overview(ctx)
	if err != nil {
		return nil, err
	}
	if o.FirstDay == nil {
		return Next(newNext(o, h.now())), nil
	}
	jobs, err := h.jobs(ctx, underWay)
	if err != nil {
		return nil, err
	}
	return Next(newFirstNext(o, ofCollections(jobs))), nil
}

// onFirstDay returns nothing on all other days, and also if nobody can say. The fragments
// that need the rest of Overview have the error then, and these show what they can.
func (h *Handler) onFirstDay(ctx context.Context) (o app.Overview, is bool) {
	o, err := h.overview(ctx)
	if err != nil || o.FirstDay == nil {
		return app.Overview{}, false
	}
	return o, true
}

func (h *Handler) firstDay(ctx context.Context) (templ.Component, error) {
	o, err := h.overview(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.jobs(ctx, underWay)
	if err != nil {
		return nil, err
	}
	return FirstDay(newFirstDay(o.FirstDay, h.app.Drives(), ofCollections(jobs))), nil
}

func (h *Handler) collections(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	queue, err := h.jobs(ctx, job.NotEnded)
	if err != nil {
		return nil, err
	}
	waits := fetch.Get(ctx, &err, h.app.NotQueued)
	previews := fetch.Get(ctx, &err, h.app.PreviewProgress)
	last := fetch.Get(ctx, &err, h.app.Scan)
	if err != nil {
		return nil, err
	}
	d := rowData{known: jobs.Known{All: all, Jobs: queue, Waits: waits, Now: h.now(), Scanning: last.State != scan.Idle}, drives: h.app.Drives(), previews: previews}
	if d.snapshots, err = h.snapshots(ctx, all); err != nil {
		return nil, err
	}
	if err = d.known.WhyNoCopies(ctx, h.app); err != nil {
		return nil, err
	}
	if o, is := h.onFirstDay(ctx); is {
		return Collections(newFirstCollections(o, d)), nil
	}
	return Collections(newCollections(d)), nil
}

// snapshots returns how many each tape has, but only if a collection of snapshots has a volume:
// it is loaded every second while a job runs.
func (h *Handler) snapshots(ctx context.Context, all []collection.Collection) (map[string]int, error) {
	if !slices.ContainsFunc(all, func(c collection.Collection) bool { return c.Kind == collection.Snapshot && len(c.Volumes) > 0 }) {
		return nil, nil
	}
	contents, err := h.app.TapeContents(ctx)
	n := map[string]int{}
	for tape, c := range contents {
		n[tape] = c.Snapshots
	}
	return n, err
}

func (h *Handler) drives(ctx context.Context) (templ.Component, error) {
	jobs, err := h.jobs(ctx, underWay)
	if err != nil {
		return nil, err
	}
	vm := newDrives(slices.DeleteFunc(h.app.Drives(), drives.Drive.Forgotten), h.app.DriveAgents(), jobs, h.now())
	if o, is := h.onFirstDay(ctx); is {
		vm.Insert = insertTape(o.FirstDay, h.app.Drives(), ofCollections(jobs))
	}
	return Drives(vm), nil
}
