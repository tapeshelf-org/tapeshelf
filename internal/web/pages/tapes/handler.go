// Package tapes is the page Tapes: the list of all tapes, and next to it everything
// about one of them.
//
// Which tape that is, and the filter of the list, are in the address of the page:
// /tapes?tape=T007&place=home. So a reload, the way back and a link show the same, and
// the server remembers nothing. They are also in the names of the fragments, as their
// argument, so the event stream sends each page its own list. /tapes/T007 is another
// page, internal/web/pages/tapecase, because that address is printed on the cases.
package tapes

import (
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
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page needs. app.App has it, and fixture.App has it with the sample data.
type App interface {
	Tapes(ctx context.Context) ([]library.Tape, error)
	Tape(ctx context.Context, id string) (library.Tape, error)
	TapeContents(ctx context.Context) (map[string]app.TapeContents, error)
	BlankShelf(ctx context.Context) (library.Blank, error)
	Overview(ctx context.Context) (app.Overview, error)
	CopiesNotQueued(ctx context.Context) ([]app.CopyDue, error)
	ChainsNotQueued(ctx context.Context) ([]app.ChainDue, error)
	SecondCopies(ctx context.Context, collection string) (app.SecondCopies, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Places(ctx context.Context) ([]library.Place, error)
	Trips(ctx context.Context) ([]library.Trip, error)
	Drives() []drives.Drive
	CannotRead(t library.Tape) bool
	UnreadForRebuild(ctx context.Context, id string, gone bool) ([]rebuilding.Unread, error)
	TapeHasSummary(ctx context.Context, t library.Tape) (bool, error)

	MayGiveUp(ctx context.Context, id string) (library.GivingUp, error)
	BeforeGivingUp(ctx context.Context, id string) (app.GivingUp, error)

	EditTape(ctx context.Context, id string, version int64, set library.Changes) (library.Tape, error)
	GiveUpTape(ctx context.Context, id string, missing, version int64) (library.Tape, error)
	RetireTape(ctx context.Context, id string, d library.Disposition, known library.Discarded) (library.Tape, error)
}

// The fragments. Those of the second group have an argument: the list the address of the
// page, and the others the number of a tape.
const (
	summaryID = "tapes-summary"
	blankID   = "tapes-blank"

	listID  = "tapes-list"
	panelID = "tapes-panel"
	editID  = "tapes-edit"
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
	live.Add(summaryID, access.Read, h.summary, events.TapeUpdated{}, events.CollectionUpdated{})
	live.Add(blankID, access.Read, h.blank, events.BlankTapesChanged{}, events.QueueChanged{}, events.JobUpdated{}, events.TapeUpdated{}, events.CollectionUpdated{},
		events.DriveUpdated{})

	// The state of the copies comes from the queue, and where a tape is from the trips
	// and the drives.
	live.AddFor(listID, access.Read, h.list, events.TapeUpdated{}, events.CollectionUpdated{}, events.TripUpdated{}, events.PlacesChanged{},
		events.DriveUpdated{}, events.QueueChanged{}, events.JobUpdated{}, events.BlankTapesChanged{})
	live.AddFor(panelID, access.Read, h.panel, events.TapeUpdated{}, events.CollectionUpdated{}, events.TripUpdated{}, events.SummaryUpdated{}, events.PlacesChanged{},
		events.DriveUpdated{}, events.QueueChanged{}, events.JobUpdated{}, events.BlankTapesChanged{})
	live.AddFor(editID, access.Read, h.edit) // a form, so without events
	// Nothing changes the question while somebody reads it. The answer is refused if it is not right any more.
	live.AddFor(questionID, access.Manage, h.question)
	return h
}

// view reads the query of the page. Nothing in it is wrong: what does not exist finds no
// tape.
func view(q url.Values) routes.TapesView {
	return routes.TapesView{Tape: q.Get("tape"), Text: strings.TrimSpace(q.Get("q")), Collection: q.Get("collection"), Place: q.Get("place"), State: q.Get("state")}
}

// listOf returns the name of the list for a view. Its argument is the query.
func listOf(v routes.TapesView) string {
	return sse.ID(listID, strings.TrimPrefix(strings.TrimPrefix(routes.TapesWith(v), routes.Tapes()), "?"))
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, h.live.Page(r), view(r.URL.Query()), nil)
}

// page has a dialog over it, or nil.
func (h *Handler) page(w http.ResponseWriter, r *http.Request, live *sse.Page, v routes.TapesView, dialog *QuestionDialogVM) {
	// If this fails, so do the fragments, and they say it.
	d, _ := h.load(r.Context())
	_, exists := d.tape(v.Tape)
	vm := PageVM{
		Summary: live.Fragment(summaryID),
		Blank:   live.Fragment(blankID),
		List:    live.Fragment(listOf(v)),
		Panel:   live.Fragment(sse.ID(panelID, v.Tape)),
		Filter:  newFilter(d, v),
		Chosen:  v.Tape != "",
		Dialog:  dialog,
	}
	if exists {
		vm.Edit, vm.EditURL = live.Fragment(sse.ID(editID, v.Tape)), routes.Tape(v.Tape)
	}
	v.Tape = ""
	vm.BackURL = routes.TapesWith(v)
	vm.Shell = live.Shell(copy.Tapes, layout.Tapes)
	h.render.OK(w, r, Page(vm))
}

// What the fragments load.

func (h *Handler) load(ctx context.Context) (d data, err error) {
	if d.tapes, err = h.app.Tapes(ctx); err != nil {
		return d, err
	}
	if d.collections, err = h.app.Collections(ctx); err != nil {
		return d, err
	}
	if d.places, err = h.app.Places(ctx); err != nil {
		return d, err
	}
	if d.trips, err = h.app.Trips(ctx); err != nil {
		return d, err
	}
	if d.contents, err = h.app.TapeContents(ctx); err != nil {
		return d, err
	}
	if d.blank, err = h.app.BlankShelf(ctx); err != nil {
		return d, err
	}
	if d.due, err = h.app.CopiesNotQueued(ctx); err != nil {
		return d, err
	}
	if d.chains, err = h.app.ChainsNotQueued(ctx); err != nil {
		return d, err
	}
	d.drives = h.app.Drives()
	return d, nil
}

func (h *Handler) summary(ctx context.Context) (templ.Component, error) {
	tapes, err := h.app.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	return Summary(newSummary(data{tapes: tapes, collections: all})), nil
}

func (h *Handler) blank(ctx context.Context) (templ.Component, error) {
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return Blank(jobs.BlankOf(o, blankID, blankID)), nil
}

func (h *Handler) list(ctx context.Context, query string) (templ.Component, error) {
	d, err := h.load(ctx)
	if err != nil {
		return nil, err
	}
	q, _ := url.ParseQuery(query) // what cannot be read is not there
	vm := newList(d, view(q), h.now())
	// The element has the name that was asked for, also if somebody has made it up.
	vm.ID = sse.ID(listID, query)
	return List(vm), nil
}

func (h *Handler) panel(ctx context.Context, tape string) (templ.Component, error) {
	d, err := h.load(ctx)
	if err != nil {
		return nil, err
	}
	if t, ok := d.tape(tape); ok {
		if d.summary, err = h.app.TapeHasSummary(ctx, t); err != nil {
			return nil, err
		}
		d.cannotRead = h.app.CannotRead(t)
		if d.unread, err = h.app.UnreadForRebuild(ctx, tape, false); err != nil {
			return nil, err
		}
	}
	if t, ok := d.tape(tape); ok && t.Superseded() {
		if d.giveUp, err = h.app.MayGiveUp(ctx, tape); err != nil {
			return nil, err
		}
	}
	if t, ok := d.tape(tape); ok && counts(t) && collections.CanKeepTwo(d.collection(t.Collection)) {
		follows, err := h.app.SecondCopies(ctx, t.Collection)
		if err != nil {
			return nil, err
		}
		d.second = &follows
	}
	return Panel(newPanel(d, tape, h.now())), nil
}

func (h *Handler) edit(ctx context.Context, tape string) (templ.Component, error) {
	t, err := h.app.Tape(ctx, tape)
	if err != nil {
		return nil, err
	}
	d := data{drives: h.app.Drives()}
	if d.places, err = h.app.Places(ctx); err != nil {
		return nil, err
	}
	return Edit(newEdit(d, t)), nil
}

// Edit saves the place and the note of a tape.
func (h *Handler) Edit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm()
	version, _ := strconv.ParseInt(r.PostForm.Get("version"), 10, 64) // no tape has version 0
	var set library.Changes
	if r.PostForm.Has("place") {
		set.Place = new(r.PostForm.Get("place"))
	}
	if r.PostForm.Has("note") {
		// A browser ends the lines of a form with two characters.
		set.Note = new(strings.ReplaceAll(r.PostForm.Get("note"), "\r\n", "\n"))
	}
	_, err := h.app.EditTape(r.Context(), id, version, set)
	h.live.Answer(w, r, sse.ID(editID, id), err)
}
