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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Snapshots(ctx context.Context, collection string) (app.Snapshots, error)
	TakeSnapshot(ctx context.Context, collection string) (*job.Job, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	Places(ctx context.Context) ([]library.Place, error)
}

// changedID is an empty element. The stream sends the same to every page, but this one
// depends on the collection in its address. So it sends this element when something has
// changed, and the page then loads itself again.
const changedID = "snapshots-changed"

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragment of the page.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.SnapshotTaken{}, events.CollectionUpdated{}, events.TapeUpdated{}, events.QueueChanged{}, events.PlacesChanged{})
	return &Handler{render: rd, live: live, app: a, now: now}
}

// Page shows one collection. as_of in the address is the time of the snapshot that the
// form for a restore begins with.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm, err := h.load(r.Context(), r.PathValue("id"), r.URL.Query().Get("as_of"))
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

func (h *Handler) load(ctx context.Context, id, asOf string) (PageVM, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return PageVM{}, err
	}
	all, err := h.app.Snapshots(ctx, id)
	if err != nil {
		return PageVM{}, err
	}
	tapes, err := h.app.Tapes(ctx)
	if err != nil {
		return PageVM{}, err
	}
	places, err := h.app.Places(ctx)
	if err != nil {
		return PageVM{}, err
	}
	return newPage(c, all, tapes, places, asOf, h.now()), nil
}
