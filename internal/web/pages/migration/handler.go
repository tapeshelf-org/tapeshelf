// Package migration is the way to a newer generation of tapes: what a new drive changes,
// the new tapes as they would be, and how far the move of one collection is.
//
// What somebody chooses on the first two pages is in their address, so everybody can look
// at a plan, also without such a drive. Only the buttons at the end of the pages change
// something.
package migration

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page about the new drive needs.
type App interface {
	Collections(ctx context.Context) ([]collection.Collection, error)
	MigrationPlan(ctx context.Context, r app.MigrationRequest) (app.MigrationPlan, error)
	ApplyMigration(ctx context.Context, r app.MigrationRequest, version string) (app.MigrationPlan, error)
	MigrationMove(ctx context.Context, collection string) (app.MoveProgress, error)
	UnreadForMove(ctx context.Context, collection string, to tape.Generation) ([]rebuilding.Unread, error)
	LeftByMove(ctx context.Context, collection string, to tape.Generation) ([]rebuilding.Unread, error)
	MoveCollection(ctx context.Context, collection string) (*job.Job, error)
	ReplaceTapes(ctx context.Context, job int64, r rebuilding.Replacement) ([]library.Tape, error)
}

var _ App = (*app.App)(nil)

// The fragments. changedID is an empty element for the first two pages. What they show
// depends on their address, so the stream cannot send it; this element tells the form to
// load the page again. moveID is everything about one collection, which is its argument.
const (
	changedID = "migration-changed"
	moveID    = "migration-move"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the pages. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.DriveUpdated{}, events.TapeUpdated{}, events.CollectionUpdated{}, events.JobUpdated{}, events.QueueChanged{})
	live.AddFor(moveID, access.Read, h.loadMove,
		events.JobUpdated{}, events.JobProgress{}, events.TapeUpdated{}, events.CollectionUpdated{}, events.DriveUpdated{})
	return h
}

// Drive is the page about the new drive.
func (h *Handler) Drive(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	d, err := h.load(r)
	if err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	vm := newDrive(d, h.now())
	vm.Changed = live.Fragment(changedID)
	vm.Shell = live.Shell(copy.Migration, layout.Settings)
	h.render.OK(w, r, DrivePage(vm))
}

// Apply stores the choices of the form. The page loads itself again when they have changed
// something; see Changed.
func (h *Handler) Apply(w http.ResponseWriter, r *http.Request) {
	version := r.FormValue("version") // which also reads the form
	asked, _ := readRequest(r.PostForm)
	_, err := h.app.ApplyMigration(r.Context(), asked, version)
	if app.IsStale(err) {
		// The element makes the form load the new plan, with what is chosen in it now.
		h.live.AnswerStale(w, r, changedID, fault.New(fault.Conflict, copy.MigrationStale))
		return
	}
	h.live.Answer(w, r, changedID, err)
}

// Start adds the job that copies a collection to new tapes. The button is on the page with the new
// tapes.
func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.MoveCollection(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, changedID, err)
}

// Tapes is the page with the new tapes as they are designed.
func (h *Handler) Tapes(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	d, err := h.load(r)
	if err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	for _, m := range d.plan.Moves {
		if !m.Chosen || m.Begun() {
			continue
		}
		some, err := h.app.UnreadForMove(r.Context(), m.Collection, d.plan.Request.Generation)
		if err != nil {
			live.Fail(w, layout.Settings, err)
			return
		}
		d.unread = append(d.unread, some...)
		left, err := h.app.LeftByMove(r.Context(), m.Collection, d.plan.Request.Generation)
		if err != nil {
			live.Fail(w, layout.Settings, err)
			return
		}
		d.left = append(d.left, left...)
	}
	vm := newTapes(d)
	vm.Changed = live.Fragment(changedID)
	vm.Shell = live.Shell(copy.MigrationPlan, layout.Settings)
	h.render.OK(w, r, TapesPage(vm))
}

// Move is the page about one collection. Its address says whether the button Replace keeps old tapes
// as copies, which it does unless keep_old is false.
func (h *Handler) Move(w http.ResponseWriter, r *http.Request) {
	live, id := h.live.Page(r), r.PathValue("id")
	if _, err := h.app.MigrationMove(r.Context(), id); err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	h.render.OK(w, r, MovePage(MovePageVM{
		Move:  live.Fragment(sse.ID(moveID, moveArg(id, r.URL.Query().Get("keep_old") != "false"))),
		Shell: live.Shell(copy.MigrationVerify, layout.Settings),
	}))
}

// moveArg is the argument of the fragment: the collection, and whether old tapes are kept.
func moveArg(collection string, keep bool) string {
	if keep {
		return collection
	}
	return collection + "?" + noKeep
}

const noKeep = "keep_old=false"

func (h *Handler) loadMove(ctx context.Context, arg string) (templ.Component, error) {
	id, rest, _ := strings.Cut(arg, "?")
	m, err := h.app.MigrationMove(ctx, id)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	vm := newMove(m, named(all), rest != noKeep, h.now())
	// The search goes through all files of a tape, and the page changes often while a job is at work. After the
	// replacement, no old tape is damaged any more.
	if vm.Block.Title == "" && m.ReplacedAt == nil && (!m.Begun() || m.Checked()) {
		left, err := h.app.LeftByMove(ctx, id, m.Generation)
		if err != nil {
			return nil, err
		}
		job := int64(0)
		if m.Job != nil {
			job = m.Job.ID
		}
		vm.leaves(left, job, rest != noKeep, m.Checked())
	}
	return Move(vm), nil
}

// data is what the first two pages are made from.
type data struct {
	asked        app.MigrationRequest // what the address says
	plan         app.MigrationPlan
	collections  map[string]collection.Collection
	unread, left []rebuilding.Unread // only for the page with the new tapes
}

func (h *Handler) load(r *http.Request) (d data, err error) {
	asked, before := readRequest(r.URL.Query())
	for id, choice := range before {
		if asked.Choices[id] == "" {
			if asked.Choices == nil {
				asked.Choices = map[string]app.MigrationChoice{}
			}
			asked.Choices[id] = choice
		}
	}
	d.asked = asked
	if d.plan, err = h.app.MigrationPlan(r.Context(), d.asked); err != nil {
		return d, err
	}
	all, err := h.app.Collections(r.Context())
	d.collections = named(all)
	return d, err
}

func named(all []collection.Collection) map[string]collection.Collection {
	byID := map[string]collection.Collection{}
	for _, c := range all {
		byID[c.ID] = c
	}
	return byID
}

// The names of the fields in the forms, which are also in the address. The choice of a
// collection is in a field of its own, such as "choice-ps5".
const (
	fieldGeneration = "generation"
	fieldDrives     = "drives"
	fieldOld        = "old"
	fieldChoice     = "choice-"
	fieldMove       = "move"
	fieldChosen     = "chosen" // the collections were chosen, so none means none
	fieldFrom       = "from"
	// fieldBefore has what was chosen for a collection before something else made it impossible. It
	// counts again as soon as it is possible, and is never applied.
	fieldBefore = "before-"

	replace = "replace"
	staging = "staging"
)

// readRequest reads an address. Anything that it does not know stands for the suggestion. before are the
// choices of fieldBefore.
func readRequest(q url.Values) (r app.MigrationRequest, before map[string]app.MigrationChoice) {
	r = app.MigrationRequest{Replace: q.Get(fieldDrives) == replace, Staged: q.Get(fieldFrom) == staging}
	if n, err := strconv.Atoi(q.Get(fieldGeneration)); err == nil && slices.Contains(tape.Generations, tape.Generation(n)) {
		r.Generation = tape.Generation(n)
	}
	if old := app.OldTapes(q.Get(fieldOld)); old == app.MergeTapes || old == app.MergeAndKeep {
		r.OldTapes = old
	}
	r.Choices, before = readChoices(q, fieldChoice), readChoices(q, fieldBefore)
	if q.Has(fieldMove) || q.Has(fieldChosen) {
		r.Move = append([]string{}, q[fieldMove]...)
	}
	return r, before
}

// readChoices returns the fields with a prefix by collection, and nil if there are none.
func readChoices(q url.Values, prefix string) (choices map[string]app.MigrationChoice) {
	for field := range q {
		if id, ok := strings.CutPrefix(field, prefix); ok && q.Get(field) != "" {
			if choices == nil {
				choices = map[string]app.MigrationChoice{}
			}
			choices[id] = app.MigrationChoice(q.Get(field))
		}
	}
	return choices
}

// address is the opposite of readRequest. It has only what somebody has chosen.
func address(r app.MigrationRequest) url.Values {
	q := url.Values{}
	if r.Generation != 0 {
		q.Set(fieldGeneration, strconv.Itoa(int(r.Generation)))
	}
	if r.Replace {
		q.Set(fieldDrives, replace)
	}
	if r.OldTapes != app.KeepOldTapes {
		q.Set(fieldOld, string(r.OldTapes))
	}
	for id, choice := range r.Choices {
		q.Set(fieldChoice+id, string(choice))
	}
	if r.Move != nil {
		q.Set(fieldChosen, "1")
		for _, id := range r.Move {
			q.Add(fieldMove, id)
		}
	}
	if r.Staged {
		q.Set(fieldFrom, staging)
	}
	return q
}

// Replace lets the new tapes of a job count instead of the old ones.
func (h *Handler) Replace(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)           // no job has the number 0
	missing, _ := strconv.ParseInt(r.FormValue("missing"), 10, 64) // a wrong number is refused
	left, _ := strconv.ParseInt(r.FormValue("left"), 10, 64)
	_, err := h.app.ReplaceTapes(r.Context(), id, rebuilding.Replacement{
		Missing: missing, KeepNone: r.FormValue("keep_old") == "false", Left: left, Unknown: r.FormValue("unknown") == "true",
	})
	h.live.Answer(w, r, changedID, err)
}
