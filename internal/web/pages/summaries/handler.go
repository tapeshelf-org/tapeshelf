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
	"net/url"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/files"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Summary(ctx context.Context, id string) (*describing.Summary, error)
	SummaryView(ctx context.Context, id, tape string) (*app.SummaryView, error)
	SummaryTapes(ctx context.Context, id string) ([]library.Tape, error)
	SummaryOfTape(ctx context.Context, id, tape string) (*describing.OfTape, error)
	SummaryFile(ctx context.Context, id, key, name string) (*app.SummaryFile, error)
	SummaryEntry(ctx context.Context, id, path string) (*app.EntryDetails, error)
	RestoreReads(ctx context.Context, s collection.Selection) (*restoring.Reading, error)
	EntryPicture(ctx context.Context, id, hash string) (app.PreviewImage, error)
	Places(ctx context.Context) ([]library.Place, error)
	Trips(ctx context.Context) ([]library.Trip, error)
}

// The fragments of the page. The argument of each is the collection with the chosen tape, as in
// "retro-games?tape=T007", so a change on the page never loses the choice.
const (
	// headID is the title, the buttons, what went wrong, the menu with the tapes, and what there
	// is to say about the chosen one.
	headID = "summary-head"
	// bodyID is the frame, or what is there without a summary. The address in the frame
	// changes only when the data does, so the view stays as it is until then.
	bodyID = "summary-body"
	// changedID is an empty element. When it comes, app.js asks for the open entry again: its tape
	// can have gone somewhere else, and a new summary may not have it any more.
	changedID = "summary-changed"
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
	live.AddFor(headID, access.Read, h.head, events.SummaryUpdated{}, events.CollectionUpdated{}, events.TapeUpdated{}, events.TripUpdated{}, events.PlacesChanged{}, events.JobUpdated{})
	// A job that writes to the chosen tape changes what the tape has. The frame follows when the
	// job goes on to its next step or ends, and not with every file.
	live.AddFor(bodyID, access.Read, h.body, events.SummaryUpdated{}, events.JobUpdated{})
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.SummaryUpdated{}, events.CollectionUpdated{}, events.TapeUpdated{}, events.TripUpdated{}, events.PlacesChanged{}, events.JobUpdated{}, events.DriveUpdated{})
	return h
}

// argument and fromArgument are the argument of a fragment. tape is "" for all tapes.
func argument(id, tape string) string {
	if tape == "" {
		return url.PathEscape(id)
	}
	return url.PathEscape(id) + "?tape=" + url.QueryEscape(tape)
}

func fromArgument(argument string) (id, tape string) {
	id, rest, _ := strings.Cut(argument, "?")
	id, _ = url.PathUnescape(id) // what cannot be read does not exist
	query, _ := url.ParseQuery(rest)
	return id, query.Get("tape")
}

// pagePolicy keeps the view in its frame from leading that to another server. Nothing else
// can: the frame may go where it wants, except where the page around it forbids it.
const pagePolicy = "frame-src 'self'"

// Page is everything around the frame.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	id, tape := r.PathValue("id"), r.FormValue("tape")
	live := h.live.Page(r)
	c, err := h.app.Collection(r.Context(), id)
	if err == nil && tape != "" {
		_, err = h.app.SummaryOfTape(r.Context(), id, tape)
	}
	var side *SideVM
	if err == nil {
		side, err = h.side(r.Context(), asked{collection: id, tape: tape, open: r.FormValue("entry"), picks: changes{Picks: files.ReadPicks(r.URL.Query())}})
	}
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	arg := searching(argument(id, tape), r.FormValue("q"))
	vm := PageVM{
		Head:    live.Fragment(sse.ID(headID, arg)),
		Body:    live.Fragment(sse.ID(bodyID, arg)),
		Changed: live.Fragment(changedID),
		Side:    *side, EntryURL: routes.CollectionSummaryEntry(id), Tape: tape,
	}
	vm.Shell = live.Shell(c.Name, layout.Collections)
	w.Header().Set("Content-Security-Policy", pagePolicy)
	h.render.OK(w, r, Page(vm))
}

// data is what both fragments show. Its parts are read one after the other, and everything can
// change in between. Whatever does so sends an event, and the fragment is drawn again.
type data struct {
	arg        string // of the fragments
	collection collection.Collection
	summary    describing.Summary
	tape       *describing.OfTape // nil for all tapes
}

func (h *Handler) load(ctx context.Context, arg string) (d data, err error) {
	id, tape := fromArgument(arg)
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return d, err
	}
	s, err := h.app.Summary(ctx, id)
	if err != nil {
		return d, err
	}
	d = data{arg: arg, collection: *c, summary: *s}
	if tape != "" {
		d.tape, err = h.app.SummaryOfTape(ctx, id, tape)
	}
	return d, err
}

// good returns the last good summary, or nil.
func (d data) good() *catalog.Summary {
	if last := d.summary.Last; last != nil && last.Run != 0 {
		return last
	}
	return nil
}

func (h *Handler) head(ctx context.Context, arg string) (templ.Component, error) {
	d, err := h.load(ctx, arg)
	if err != nil {
		return nil, err
	}
	vm := newHead(d, h.now())
	if d.good() == nil {
		return Head(vm), nil
	}
	tapes, err := h.app.SummaryTapes(ctx, d.collection.ID)
	if err != nil {
		return nil, err
	}
	places, err := h.app.Places(ctx)
	if err != nil {
		return nil, err
	}
	trips, err := h.app.Trips(ctx)
	if err != nil {
		return nil, err
	}
	vm.Tapes = newTapes(d, tapes, places, trips, h.now())
	return Head(vm), nil
}

func (h *Handler) body(ctx context.Context, arg string) (templ.Component, error) {
	d, err := h.load(ctx, arg)
	if err != nil {
		return nil, err
	}
	_, tape := fromArgument(arg)
	v, err := h.app.SummaryView(ctx, d.collection.ID, tape)
	if err != nil {
		return nil, err
	}
	return Body(newBody(d, v)), nil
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
