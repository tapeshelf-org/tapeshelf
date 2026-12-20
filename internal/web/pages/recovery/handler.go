// Package recovery has the pages for losses: say that a tape is lost, rebuild a tape, and
// rebuild the catalog from the tapes.
//
// Somebody who opens them is worried. So each page says first what is safe and what is
// not, with numbers, and then what to do next. What tapeshelf cannot know, such as what
// still reads on a damaged tape, it calls unknown.
package recovery

import (
	"bufio"
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the two pages about one tape need. app.App has all of it.
type App interface {
	RecoveryPlan(ctx context.Context, id string) (app.RecoveryPlan, error)
	OnlyOnTape(ctx context.Context, id string) ([]catalog.NowhereElse, error)
	UnreadableFiles(ctx context.Context, id string, lost bool, page paging.Request) (paging.Page[app.UnreadableFile], error)
	MissingFiles(ctx context.Context, id string, page paging.Request) (paging.Page[app.UnreadableFile], error)
	RebuildTape(ctx context.Context, id string, waitForCopy bool) (*job.Job, error)
	MarkTape(ctx context.Context, id string, reason library.Condition) (library.Tape, error)
	FindTape(ctx context.Context, id string) (library.Tape, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Places(ctx context.Context) ([]library.Place, error)
}

// The fragments. The argument of both is the number of the tape. Each is everything on
// its page below the title, because all of it comes from one look at every file of the tape.
const (
	lostID    = "recovery-lost"
	rebuildID = "recovery-rebuild"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of both pages. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	on := []events.Event{events.TapeUpdated{}, events.CollectionUpdated{}, events.QueueChanged{}, events.DriveUpdated{}, events.PlacesChanged{}, events.ScanDone{}}
	live.AddFor(lostID, access.Read, h.part(func(d data) templ.Component { return Lost(newLost(d, h.now())) }), on...)
	live.AddFor(rebuildID, access.Read, h.part(func(d data) templ.Component { return Rebuild(newRebuild(d, h.now())) }), append(on, events.BlankTapesChanged{})...)
	return h
}

// part returns the function that loads a fragment for a tape.
func (h *Handler) part(show func(data) templ.Component) sse.LoadFor {
	return func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.load(ctx, id)
		if err != nil {
			return nil, err
		}
		return show(d), nil
	}
}

func (h *Handler) load(ctx context.Context, id string) (d data, err error) {
	if d.plan, err = h.app.RecoveryPlan(ctx, id); err != nil {
		return d, err
	}
	if d.places, err = h.app.Places(ctx); err != nil {
		return d, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return d, err
	}
	slug := d.plan.Tape.Collection
	d.collection = collection.Collection{ID: slug, Name: slug, Copies: 1}
	for _, c := range all {
		if c.ID == slug {
			d.collection = c
		}
	}
	return d, nil
}

// LostPage is the page "Mark a tape as lost or damaged".
func (h *Handler) LostPage(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, lostID, copy.TapeLost)
}

// RebuildPage is the page "Rebuild a damaged tape".
func (h *Handler) RebuildPage(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, rebuildID, copy.TapeRebuild)
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request, fragment, title string) {
	live, id := h.live.Page(r), r.PathValue("id")
	d, err := h.load(r.Context(), id)
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	name := sse.ID(fragment, id)
	live.Inside(name)
	var content templ.Component
	if fragment == lostID {
		content = Lost(newLost(d, h.now()))
	} else {
		content = Rebuild(newRebuild(d, h.now()))
	}
	h.render.OK(w, r, Page(PageVM{Shell: live.Shell(title, layout.Tapes), Header: newHeader(d, fragment), ID: name, Content: content}))
}

// Mark records what happened to a tape. With "rebuild" in the address it leads to the plan
// for a new one.
func (h *Handler) Mark(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.MarkTape(r.Context(), id, library.Condition(r.FormValue(fieldReason)))
	if err == nil && r.URL.Query().Has(routes.AndRebuild) {
		w.Header().Set("HX-Redirect", routes.TapeRebuild(id))
		return
	}
	h.live.Answer(w, r, sse.ID(lostID, id), err)
}

// Find records that a lost tape has turned up.
func (h *Handler) Find(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.FindTape(r.Context(), id)
	h.live.Answer(w, r, sse.ID(lostID, id), err)
}

// Rebuild adds the job that makes a new tape, or that looks for what a rebuilt one lacks.
func (h *Handler) Rebuild(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.RebuildTape(r.Context(), id, r.FormValue(fieldWait) == "true")
	h.live.Answer(w, r, sse.ID(rebuildID, id), err)
}

// Files answers with the files that only one tape has, as text: one in each line, with its
// size in bytes and a tab before the path. There can be hundreds of thousands.
func (h *Handler) Files(w http.ResponseWriter, r *http.Request) {
	files, err := h.app.OnlyOnTape(r.Context(), r.PathValue("id"))
	if err != nil {
		h.live.Page(r).Fail(w, layout.Tapes, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	text := bufio.NewWriter(w)
	for _, f := range files {
		text.WriteString(strconv.FormatInt(f.Size, 10))
		text.WriteByte('\t')
		text.WriteString(f.Path)
		text.WriteByte('\n')
	}
	text.Flush() // fails only when the browser is gone
}
