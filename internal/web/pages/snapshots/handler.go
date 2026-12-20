// Package snapshots is the page about a collection of the kind snapshot: what is on its
// tapes, when the next one comes, and the form to restore the folders as of a day.
package snapshots

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/files"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Snapshots(ctx context.Context, collection string) (app.Snapshots, error)
	TakeSnapshot(ctx context.Context, collection string) (*job.Job, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	RestoreFolders() app.RestoreFolders
	files.PlanApp
}

// changedID is an empty element. The stream sends the same to every page, but this one
// depends on the collection in its address. So it sends this element when something has
// changed, and the page then loads itself again.
const changedID = "snapshots-changed"

// planID is what comes back from the snapshot that somebody has chosen. Only the form and the
// first load of the page ask for it, because it goes through all files of the snapshot.
const planID = "snapshots-plan"

// choiceID is the form that asks for it.
const choiceID = "snapshots-choice"

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragment of the page.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.SnapshotTaken{}, events.CollectionUpdated{}, events.TapeUpdated{}, events.QueueChanged{}, events.PlacesChanged{},
		events.JobUpdated{}, events.ScanDone{}, events.TripUpdated{})
	return &Handler{render: rd, live: live, app: a, now: now}
}

// wanted is what the address says about the form: the time of a snapshot and a folder.
type wanted struct{ asOf, folder string }

func wantedIn(r *http.Request) wanted {
	q := r.URL.Query()
	return wanted{q.Get("as_of"), files.FolderOf(q.Get("path"))}
}

// Page shows one collection. With as_of in the address, the form begins with that snapshot and
// with what comes back from it.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm, err := h.load(r.Context(), r.PathValue("id"), wantedIn(r))
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	vm.Changed = live.Fragment(changedID)
	vm.Shell = live.Shell(vm.Name, layout.Collections)
	h.render.OK(w, r, Page(vm))
}

// Take is "Take a snapshot now", and "Snapshot now" on Overview.
func (h *Handler) Take(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.TakeSnapshot(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, changedID, err)
}

// Restore answers with what comes back from the snapshot that the form has sent. Then the address
// of the page follows, so that a reload shows the same. When the page has asked by itself, it has
// that address already.
func (h *Handler) Restore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	vm, err := h.plan(r.Context(), r.PathValue("id"), wantedIn(r))
	if err != nil {
		h.render.FailLoad(w, r, planID, err)
		return
	}
	if r.Header.Get("HX-Source") == "form#"+choiceID {
		w.Header().Set("HX-Replace-Url", vm.PageURL)
	}
	h.render.OK(w, r, Plan(vm))
}

func (h *Handler) plan(ctx context.Context, id string, want wanted) (PlanVM, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return PlanVM{}, err
	}
	all, err := h.app.Snapshots(ctx, id)
	if err != nil {
		return PlanVM{}, err
	}
	now, root := h.now(), h.app.RestoreFolders().Original
	at := now // without a time, the newest one
	if want.asOf != "" {
		if at, err = time.Parse(time.RFC3339, want.asOf); err != nil {
			return PlanVM{}, fault.Invalid("as_of", "must be a time such as 2026-09-30T00:00:00Z.")
		}
	}
	if want.folder == "" {
		want.folder = root
	}
	// The time that the user has seen, exactly, also if there are newer ones by now.
	if i := countsAt(all.Taken, at); i >= 0 {
		at = all.Taken[i].TakenAt
	}
	plan, err := files.PlanAsOf(ctx, h.app, planID+"-needs", c.ID, want.folder, at, now)
	if err != nil {
		return PlanVM{}, err
	}
	return newPlan(c, all.Taken, plan, want.folder, root, at, now), nil
}

func (h *Handler) load(ctx context.Context, id string, want wanted) (PageVM, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return PageVM{}, err
	}
	d := pageData{collection: c, root: h.app.RestoreFolders().Original, want: want, now: h.now()}
	if d.all, err = h.app.Snapshots(ctx, id); err != nil {
		return PageVM{}, err
	}
	if d.tapes, err = h.app.Tapes(ctx); err != nil {
		return PageVM{}, err
	}
	if d.places, err = h.app.Places(ctx); err != nil {
		return PageVM{}, err
	}
	if d.trips, err = h.app.Trips(ctx); err != nil {
		return PageVM{}, err
	}
	return newPage(d), nil
}
