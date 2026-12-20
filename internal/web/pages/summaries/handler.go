// Package summaries is the page Summary of a collection: a frame with the view of the summary,
// and around it what tapeshelf says about it.
//
// The view is the page of tapeshelf in static/summaryview, or one that the exporter has
// brought. Both run in the same frame, which can do nothing but show itself; "Summaries" in
// AGENTS.md says what that takes. The only thing that comes out of it is a message with the
// path of an entry, which app.js believes as little as anything else from there.
package summaries

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Summary(ctx context.Context, id string) (*describing.Summary, error)
	SummaryView(ctx context.Context, id string) (*app.SummaryView, error)
	SummaryFile(ctx context.Context, id, key, name string) (*app.SummaryFile, error)
	SummaryEntry(ctx context.Context, id, path string) (*catalog.SummaryEntry, error)
}

// The fragments of the page, each once for a collection.
const (
	// headID is the title, the buttons, and what went wrong.
	headID = "summary-head"
	// bodyID is the frame, or what is there without a summary. The address in the frame
	// changes only when the data does, so the view stays as it is until then.
	bodyID = "summary-body"
)

// maxPath is how long the path in a message can be.
const maxPath = 4096

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
	files  map[string][]byte // the view of tapeshelf
}

// DefaultView has the files of the page that tapeshelf shows for an exporter without a page of
// its own. A tape gets the same.
func DefaultView() map[string][]byte { return static.SummaryView() }

// New registers the fragments of the page.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now, files: DefaultView()}
	live.AddFor(headID, access.Read, h.head, events.SummaryUpdated{}, events.CollectionUpdated{}, events.TapeUpdated{})
	live.AddFor(bodyID, access.Read, h.body, events.SummaryUpdated{})
	return h
}

// pagePolicy keeps the view in its frame from leading that to another server. Nothing else
// can: the frame may go where it wants, except where the page around it forbids it.
const pagePolicy = "frame-src 'self'"

// Page is everything around the frame.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	live := h.live.Page(r)
	c, err := h.app.Collection(r.Context(), id)
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	vm := PageVM{
		Head: live.Fragment(sse.ID(headID, id)),
		Body: live.Fragment(sse.ID(bodyID, id)),
	}
	vm.Shell = live.Shell(c.Name, layout.Collections)
	w.Header().Set("Content-Security-Policy", pagePolicy)
	h.render.OK(w, r, Page(vm))
}

func (h *Handler) head(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Summary(ctx, id)
	if err != nil {
		return nil, err
	}
	return Head(newHead(*c, *s, h.now())), nil
}

func (h *Handler) body(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Summary(ctx, id)
	if err != nil {
		return nil, err
	}
	v, err := h.app.SummaryView(ctx, id)
	if err != nil {
		return nil, err
	}
	return Body(newBody(*c, *s, v)), nil
}

// Entry answers with the path of the entry that somebody has chosen in the frame. The path
// is whatever the view has sent, so only one that has an entry is shown.
func (h *Handler) Entry(w http.ResponseWriter, r *http.Request) {
	id, path := r.PathValue("id"), r.FormValue("path")
	vm := ChosenVM{ID: sse.ID(chosenID, id)}
	if path != "" && len(path) <= maxPath && utf8.ValidString(path) && !strings.ContainsRune(path, 0) {
		e, err := h.app.SummaryEntry(r.Context(), id, path)
		if err != nil {
			h.render.FailLoad(w, r, vm.ID, err)
			return
		}
		if e != nil {
			vm.Title, vm.Path, vm.RestoreURL = e.Title, e.Path, routes.RestorePath(e.Path)
		}
	}
	h.render.OK(w, r, Chosen(vm))
}

// File answers the frame. Nobody is signed in here, because the browser sends no cookie from
// a frame that can do nothing: the key in the address says that the caller has seen the page.
func (h *Handler) File(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), cmp.Or(r.PathValue("path"), summary.ViewIndex)
	header := w.Header()
	header.Set("Content-Security-Policy", summary.ViewPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "SAMEORIGIN") // and not DENY, as for every other page
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cache-Control", "no-store")
	if r.Header.Get("Sec-Fetch-Dest") == "document" {
		// Without the frame, the address of tapeshelf would stand above a foreign page.
		http.Redirect(w, r, routes.CollectionSummary(id), http.StatusSeeOther)
		return
	}
	file, err := h.app.SummaryFile(r.Context(), id, r.PathValue("key"), name)
	if err != nil {
		h.render.FailFile(w, r, err, false)
		return
	}
	write := file.Write
	if write == nil {
		content := file.Content
		if content == nil {
			content = h.files[name]
		}
		if content == nil {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}
		write = func(out io.Writer) error { _, err := out.Write(content); return err }
	}
	out := &begun{w: w, kind: summary.ViewType(name)}
	if err := write(out); err != nil {
		h.render.FailFile(w, r, err, out.yes)
	}
}

// begun remembers whether anything was sent, because until then there can be another answer.
type begun struct {
	w    http.ResponseWriter
	kind string
	yes  bool
}

func (b *begun) Write(p []byte) (int, error) {
	if !b.yes {
		b.yes = true
		b.w.Header().Set("Content-Type", b.kind)
	}
	return b.w.Write(p)
}
