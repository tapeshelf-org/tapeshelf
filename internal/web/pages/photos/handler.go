// Package photos is the page with the photos of a collection by month. The server makes
// the frame, and static/photogrid.js the grid in it, from the two lists here that are
// JSON.
//
// What the filter says, the size of the grid and the month at the top of the window are
// in the address of the page. The server only fills in the form with them; the script
// does the rest and keeps the address current.
package photos

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	Places(ctx context.Context) ([]library.Place, error)
	Previews(ctx context.Context) (app.PreviewsStatus, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	NotQueued(ctx context.Context) ([]collection.NotQueued, error)

	PhotoMonths(ctx context.Context, collection string, filter app.PhotoFilter, cursor string) (paging.Page[app.PhotoMonth], error)
	Photos(ctx context.Context, collection string, filter app.PhotoFilter, page paging.Request) (paging.Page[app.Photo], error)
	Preview(ctx context.Context, file int64, pixels int) (app.PreviewImage, error)

	LoadPreviews(ctx context.Context, collection, tape string) (*job.Job, error)
	PreviewsToDelete(ctx context.Context, collection string) (app.PreviewsToDelete, error)
	DeletePreviews(ctx context.Context, collection string) error
}

const (
	// changedID is an empty element. When it comes, app.js tells the grid to look for what
	// has changed. It is also the target of the buttons, so their errors are above the grid.
	changedID = "photos-changed"
	// progressID says how far the previews are, while some are missing.
	progressID = "photos-progress"
	// headID and previewsID are the text above the grid and the box about the previews, once
	// for each collection.
	headID     = "photos-head"
	previewsID = "photos-previews"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the page.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.CollectionUpdated{}, events.TapeUpdated{}, events.PreviewsProgress{})
	live.Add(progressID, access.Read, func(ctx context.Context) (templ.Component, error) {
		status, err := a.Previews(ctx)
		return Progress(newProgress(status.Progress)), err
	}, events.PreviewsProgress{})
	h := &Handler{render: rd, live: live, app: a, now: now}
	// While previews are made, the second one comes every second. It asks only for sums.
	live.AddFor(headID, access.Read, h.part(func(vm PageVM) templ.Component { return Head(vm) }), events.CollectionUpdated{}, events.TapeUpdated{})
	live.AddFor(previewsID, access.Read, h.part(func(vm PageVM) templ.Component { return Previews(vm) }),
		events.CollectionUpdated{}, events.TapeUpdated{}, events.PreviewsProgress{})
	live.AddFor(deleteID, access.Read, func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.app.PreviewsToDelete(ctx, id)
		return DeletePreviews(newDelete(id, d)), err
	})
	return h
}

// part returns what loads a part of the page for a collection.
func (h *Handler) part(show func(PageVM) templ.Component) sse.LoadFor {
	return func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.loadOnce(ctx, id)
		if err != nil {
			return nil, err
		}
		return show(newPage(d, nil, h.now())), nil
	}
}

// onceKey is the key of what Page adds to a context.
type onceKey struct{}

// loadOnce returns what Page has loaded, so that all parts of a page say the same, or loads it
// for a fragment that comes alone.
func (h *Handler) loadOnce(ctx context.Context, id string) (data, error) {
	if d, ok := ctx.Value(onceKey{}).(data); ok && d.collection.ID == id {
		return d, nil
	}
	return h.load(ctx, id)
}

// The names of the fields of the filter, which are also in the address. at is the month
// at the top of the window, which only the script knows.
const (
	fieldAt   = "at"
	fieldTape = "tape"
	fieldText = "q"
	fieldSize = "size"
)

// Page is the frame around the grid.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) { h.page(w, r, nil) }

// page has a dialog over it, or nil.
func (h *Handler) page(w http.ResponseWriter, r *http.Request, dialog *DeleteVM) {
	d, err := h.load(r.Context(), r.PathValue("id"))
	if err == nil {
		d.waits, err = h.waits(r.Context(), *d.collection)
	}
	if err != nil {
		h.live.Page(r).Fail(w, layout.Collections, err)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), onceKey{}, d))
	live := h.live.Page(r)
	vm := newPage(d, r.URL.Query(), h.now())
	vm.Dialog = dialog
	vm.Changed, vm.Progress = live.Fragment(changedID), live.Fragment(progressID)
	vm.Head, vm.PreviewsBox = live.Fragment(sse.ID(headID, d.collection.ID)), live.Fragment(sse.ID(previewsID, d.collection.ID))
	vm.Shell = live.Shell(d.collection.Name, layout.Collections)
	h.render.OK(w, r, Page(vm))
}

func (h *Handler) load(ctx context.Context, id string) (d data, err error) {
	if d.collection, err = h.app.Collection(ctx, id); err != nil {
		return d, err
	}
	months, err := h.app.PhotoMonths(ctx, id, app.PhotoFilter{}, "")
	if err != nil {
		return d, err
	}
	d.months = months.Items
	d.tapes = fetch.Get(ctx, &err, h.app.Tapes)
	d.places = fetch.Get(ctx, &err, h.app.Places)
	if err != nil {
		return d, err
	}
	d.previews, err = h.app.Previews(ctx)
	return d, err
}

// waits says what What changed says about the same collection.
func (h *Handler) waits(ctx context.Context, c collection.Collection) (string, error) {
	list, err := h.app.Jobs(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return "", err
	}
	reasons, err := h.app.NotQueued(ctx)
	return jobs.Known{Jobs: list.Items, Waits: reasons, Now: h.now()}.GoesOnTape(c), err
}

func filter(q url.Values) app.PhotoFilter {
	return app.PhotoFilter{Month: q.Get("month"), Tape: q.Get(fieldTape), Text: strings.TrimSpace(q.Get(fieldText))}
}

// Months answers the grid with the number of photos in each month.
func (h *Handler) Months(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	months, err := h.app.PhotoMonths(r.Context(), r.PathValue("id"), filter(q), q.Get("cursor"))
	h.render.JSON(w, r, listOf(months, newBucket), err)
}

// Files answers the grid with a page of photos.
func (h *Handler) Files(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	page := paging.Request{Limit: min(max(cmp.Or(limit, paging.DefaultLimit), 1), paging.MaxLimit), Cursor: q.Get("cursor")}
	photos, err := h.app.Photos(r.Context(), r.PathValue("id"), filter(q), page)
	h.render.JSON(w, r, listOf(photos, newPhoto), err)
}

// The actions. Each has a twin in the API that calls the same method of app.

// Load adds a job that reads previews from a tape. They appear in the grid by themselves.
func (h *Handler) Load(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.LoadPreviews(r.Context(), r.PathValue("id"), r.FormValue("tape"))
	h.live.Answer(w, r, changedID, err)
}

// Delete deletes the previews that a tape has too.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, changedID, h.app.DeletePreviews(r.Context(), r.PathValue("id")))
}

// Preview answers with a picture.
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	file, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // no file has the number 0
	pixels, _ := strconv.Atoi(r.URL.Query().Get("px"))
	picture, err := h.app.Preview(r.Context(), file, pixels)
	if err != nil {
		h.render.JSON(w, r, nil, err)
		return
	}
	h.render.Picture(w, r, picture)
}
