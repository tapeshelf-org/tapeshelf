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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs. Only fixture.App has the last three yet.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	Places(ctx context.Context) ([]library.Place, error)
	Catalog(ctx context.Context) (app.CatalogStatus, error)

	PhotoMonths(ctx context.Context, collection string, filter app.PhotoFilter) ([]app.PhotoMonth, error)
	Photos(ctx context.Context, collection string, filter app.PhotoFilter, page paging.Request) (paging.Page[app.Photo], error)
	Preview(ctx context.Context, file int64, pixels int) (app.PreviewImage, error)
}

// changedID is an empty element. When it comes, app.js tells the grid to count the months
// again. It is also the target of the buttons, so their errors are above the grid.
const changedID = "photos-changed"

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragment of the page.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.CollectionUpdated{}, events.TapeUpdated{})
	return &Handler{render: rd, live: live, app: a, now: now}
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
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	d, err := h.load(r.Context(), r.PathValue("id"))
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	vm := newPage(d, r.URL.Query(), h.now())
	vm.Changed = live.Fragment(changedID)
	vm.Shell = live.Shell(d.collection.Name, layout.Collections)
	h.render.OK(w, r, Page(vm))
}

func (h *Handler) load(ctx context.Context, id string) (d data, err error) {
	if d.collection, err = h.app.Collection(ctx, id); err != nil {
		return d, err
	}
	if d.months, err = h.app.PhotoMonths(ctx, id, app.PhotoFilter{}); err != nil {
		return d, err
	}
	if d.tapes, err = h.app.Tapes(ctx); err != nil {
		return d, err
	}
	if d.places, err = h.app.Places(ctx); err != nil {
		return d, err
	}
	d.catalog, err = h.app.Catalog(ctx)
	return d, err
}

func filter(q url.Values) app.PhotoFilter {
	return app.PhotoFilter{Month: q.Get("month"), Tape: q.Get(fieldTape), Text: strings.TrimSpace(q.Get(fieldText))}
}

// Months answers the grid with the number of photos in each month.
func (h *Handler) Months(w http.ResponseWriter, r *http.Request) {
	months, err := h.app.PhotoMonths(r.Context(), r.PathValue("id"), filter(r.URL.Query()))
	h.render.JSON(w, r, newBuckets(months), err)
}

// Files answers the grid with a page of photos.
func (h *Handler) Files(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	page := paging.Request{Limit: min(max(cmp.Or(limit, paging.DefaultLimit), 1), paging.MaxLimit), Cursor: q.Get("cursor")}
	photos, err := h.app.Photos(r.Context(), r.PathValue("id"), filter(q), page)
	h.render.JSON(w, r, newFiles(photos), err)
}

// Preview answers with a picture. The address of one that has changed stays the same, so
// the browser keeps it only for a while.
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	file, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // no file has the number 0
	pixels, _ := strconv.Atoi(r.URL.Query().Get("px"))
	picture, err := h.app.Preview(r.Context(), file, pixels)
	if err != nil {
		h.render.JSON(w, r, nil, err)
		return
	}
	w.Header().Set("Content-Type", picture.Type)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(picture.Content) // fails only when the browser is gone
}
