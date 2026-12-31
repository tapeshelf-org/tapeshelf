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
	"slices"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the two pages about one tape need. app.App has all of it.
type App interface {
	Tape(ctx context.Context, id string) (library.Tape, error)
	RecoveryPlan(ctx context.Context, id string) (app.RecoveryPlan, error)
	OnlyOnTape(ctx context.Context, id string) ([]catalog.NowhereElse, error)
	UnreadableFiles(ctx context.Context, id string, lost bool, page paging.Request) (paging.Page[app.UnreadableFile], error)
	MissingFiles(ctx context.Context, id string, page paging.Request) (paging.Page[app.UnreadableFile], error)
	RebuildTape(ctx context.Context, id string, waitForCopy bool) (*job.Job, error)
	UnreadForRebuild(ctx context.Context, id string, gone bool) ([]rebuilding.Unread, error)
	JobRebuilding(ctx context.Context, id string) (*job.Job, error)
	MarkTape(ctx context.Context, id string, reason library.Condition, version int64) (library.Tape, error)
	FindTape(ctx context.Context, id string, version int64) (library.Tape, error)
	KeepReplaced(ctx context.Context, id string, version int64) (library.Tape, error)
	SecondCopies(ctx context.Context, collection string) (app.SecondCopies, error)
	Trips(ctx context.Context) ([]library.Trip, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Places(ctx context.Context) ([]library.Place, error)
	CannotRead(t library.Tape) bool
}

// The fragments. The argument of both is the number of the tape. Each is everything on
// its page below the title, because all of it comes from one look at every file of the tape.
const (
	lostID    = "recovery-lost"
	rebuildID = "recovery-rebuild"
	jobID     = "recovery-job" // inside the second one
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
	on := []events.Event{
		events.TapeUpdated{}, events.CollectionUpdated{}, events.QueueChanged{}, events.DriveUpdated{}, events.PlacesChanged{}, events.TripUpdated{},
		events.BlankTapesChanged{}, events.ScanDone{},
	}
	live.AddFor(lostID, access.Read, h.part(true, func(d data) templ.Component { return Lost(newLost(d, h.now())) }), on...)
	live.AddFor(rebuildID, access.Read, h.part(false, func(d data) templ.Component { return Rebuild(newRebuild(d, h.now())) }), on...)
	live.AddFor(jobID, access.Read, h.job, events.JobUpdated{}, events.QueueChanged{})
	return h
}

// part returns the function that loads a fragment for a tape. gone says whether the fragment is about how
// things are without it.
func (h *Handler) part(gone bool, show func(data) templ.Component) sse.LoadFor {
	return func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.load(ctx, id)
		if err != nil {
			return nil, err
		}
		if d.unread, err = h.app.UnreadForRebuild(ctx, id, gone); err != nil {
			return nil, err
		}
		return show(d), nil
	}
}

func (h *Handler) job(ctx context.Context, id string) (templ.Component, error) {
	j, err := h.app.JobRebuilding(ctx, id)
	if err != nil {
		return nil, err
	}
	return Job(newJob(id, j)), nil
}

func (h *Handler) load(ctx context.Context, id string) (d data, err error) {
	if d.plan, err = h.app.RecoveryPlan(ctx, id); err != nil {
		return d, err
	}
	d.places = fetch.Get(ctx, &err, h.app.Places)
	d.trips = fetch.Get(ctx, &err, h.app.Trips)
	all := fetch.Get(ctx, &err, h.app.Collections)
	if err != nil {
		return d, err
	}
	d.cannotRead = h.app.CannotRead(d.plan.Tape)
	slug := d.plan.Tape.Collection
	d.collection = collection.Collection{ID: slug, Name: slug, Copies: 1}
	for _, c := range all {
		if c.ID == slug {
			d.collection = c
		}
	}
	if collections.CanKeepTwo(d.collection) {
		follows, err := h.app.SecondCopies(ctx, slug)
		if err != nil {
			return d, err
		}
		d.second = &follows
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

// page answers at once. What takes long is everything about the files, which the browser loads
// after it.
func (h *Handler) page(w http.ResponseWriter, r *http.Request, fragment, title string) {
	live := h.live.Page(r)
	t, err := h.app.Tape(r.Context(), r.PathValue("id"))
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	all, err := h.app.Collections(r.Context())
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	snapshots := slices.ContainsFunc(all, func(c collection.Collection) bool { return c.ID == t.Collection && c.Kind == collection.Snapshot })
	vm := PageVM{Header: newHeader(t, snapshots, fragment), Content: live.Lazy(sse.ID(fragment, t.ID)), Loading: copy.RecoveryLoading(t.ID)}
	if fragment == rebuildID {
		live.Inside(sse.ID(jobID, t.ID))
	}
	vm.Shell = live.Shell(title, layout.Tapes)
	h.render.OK(w, r, Page(vm))
}

// Mark records what happened to a tape. With "rebuild" in the address it leads to the plan
// for a new one. A page that shows the tape as it was before changes nothing.
func (h *Handler) Mark(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.MarkTape(r.Context(), id, library.Condition(r.FormValue(fieldReason)), version(r))
	if err == nil && r.URL.Query().Has(routes.AndRebuild) {
		w.Header().Set("HX-Redirect", routes.TapeRebuild(id))
		return
	}
	h.answer(w, r, sse.ID(lostID, id), err)
}

// Find records that a lost tape has turned up.
func (h *Handler) Find(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.FindTape(r.Context(), id, version(r))
	h.answer(w, r, sse.ID(lostID, id), err)
}

// Keep records that a replaced tape is there and counts again, as one more copy.
func (h *Handler) Keep(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.KeepReplaced(r.Context(), id, version(r))
	h.answer(w, r, sse.ID(lostID, id), err)
}

// version is 0 if the request has none. One that is no number is never that of a tape.
func version(r *http.Request) int64 {
	given := r.FormValue("version")
	if given == "" {
		return 0
	}
	if n, err := strconv.ParseInt(given, 10, 64); err == nil && n > 0 {
		return n
	}
	return -1
}

// answer shows the page as it is now if the request came too late for it.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, id string, err error) {
	if err != nil && app.Explain(err).Code == fault.Conflict {
		h.live.AnswerStale(w, r, id, err)
		return
	}
	h.live.Answer(w, r, id, err)
}

// Rebuild adds the job that makes a new tape, or that looks for what a rebuilt one lacks. The
// application refuses it if the tape does not need it any more, or if a job does it already.
func (h *Handler) Rebuild(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.RebuildTape(r.Context(), id, r.FormValue(fieldWait) == "true")
	h.answer(w, r, sse.ID(rebuildID, id), err)
}

// Files answers with the files that only one tape has, as text: one in each line, with its
// size in bytes and a tab before the path, which format.Path keeps on its line. There can be hundreds of thousands.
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
		text.WriteString(format.Path(f.Path))
		text.WriteByte('\n')
	}
	text.Flush() // fails only when the browser is gone
}
