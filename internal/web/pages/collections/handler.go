// Package collections has the list of collections, their settings, and the dialog that chooses folders for them.
package collections

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// App is what the list needs.
type App interface {
	Collections(ctx context.Context) ([]collection.Collection, error)
	ItemChoices(ctx context.Context) (map[string]app.ItemChoice, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	NotQueued(ctx context.Context) ([]collection.NotQueued, error)
	Scan(ctx context.Context) (scan.Status, error)
	Changes(ctx context.Context) (*collection.NASChanges, error)
	Suggestions(ctx context.Context) (*collection.Suggestions, error)
	Exclusions(ctx context.Context) (*app.Exclusions, error)
	Places(ctx context.Context) ([]library.Place, error)
	Previews(ctx context.Context) (app.PreviewsStatus, error)
	TapeContents(ctx context.Context) (map[string]app.TapeContents, error)
	jobspage.CopiesApp

	SetExclusions(ctx context.Context, change app.ExclusionsChange) (*app.Exclusions, error)
	ArchiveCollection(ctx context.Context, id string, force bool) (*job.Job, error)
}

// The fragments. They are the ids of their elements.
const (
	listID      = "collections-list"
	jobID       = "collections-job" // inside the list, once for each collection
	undecidedID = "collections-undecided"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	choose *Chooser
	now    func() time.Time
}

// New registers the fragments of the page. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, choose *Chooser, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, choose: choose, now: now}
	// The progress of a job comes every second, for days, and this list is long. So only the job
	// of each card is loaded again then. A scan takes minutes and changes every card.
	live.Add(listID, access.Read, h.list, events.CollectionUpdated{}, events.JobUpdated{}, events.QueueChanged{}, events.TapeUpdated{}, events.ScanProgress{}, events.ScanDone{},
		events.DriveUpdated{}, events.BlankTapesChanged{}, events.PlacesChanged{})
	live.AddFor(jobID, access.Read, h.job, events.JobUpdated{}, events.JobProgress{})
	live.Add(undecidedID, access.Read, h.undecided, events.CollectionUpdated{}, events.ScanDone{}, events.SetupUpdated{})
	return h
}

// Page is the list, also with the Chooser over it. routes.CollectionNew is such an address.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	dialog, done := h.choose.Over(w, r, routes.Collections())
	if done {
		return
	}
	live := h.live.Page(r)
	vm := PageVM{
		Scan: live.Fragment(ScanID), List: live.Fragment(listID), Undecided: live.Fragment(undecidedID), Dialog: dialog,
		New: ui.DialogBtnProps{Label: copy.CollectionNew, URL: routes.CollectionNew(), Place: ChooserPlaceID, Kind: ui.BtnPrimary, Size: ui.Size44},
	}
	// Without them, the list has the error.
	if all, err := h.app.Collections(r.Context()); err == nil {
		for _, c := range all {
			live.Inside(sse.ID(jobID, c.ID))
		}
	}
	vm.Shell = live.Shell(copy.Collections, layout.Collections)
	h.render.OK(w, r, Page(vm))
}

// What the fragments load.

var notEnded = job.NotEnded

func (h *Handler) list(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.app.Jobs(ctx, notEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	waits, err := h.app.NotQueued(ctx)
	if err != nil {
		return nil, err
	}
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	choices, err := h.app.ItemChoices(ctx)
	if err != nil {
		return nil, err
	}
	f, err := h.facts(ctx, all)
	if err != nil {
		return nil, err
	}
	k := jobspage.Known{All: all, Jobs: jobs.Items, Waits: waits, Now: h.now(), Scanning: last.State != scan.Idle}
	if err := k.WhyNoCopies(ctx, h.app); err != nil {
		return nil, err
	}
	vm := newList(k, choices, last.Problems, f)
	return List(vm), nil
}

// job is the job of one collection, which comes every second while it runs. So it loads
// only the collections and the jobs, as Overview does.
func (h *Handler) job(ctx context.Context, id string) (templ.Component, error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.app.Jobs(ctx, notEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	c := collection.Collection{ID: id}
	if i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id }); i >= 0 {
		c = all[i]
	} else {
		jobs.Items = nil // a collection that is gone has no job here
	}
	return Job(newJob(c, jobs.Items)), nil
}

// facts loads what the cards say besides the collections: where the copies are, how large the
// previews are and how many snapshots a tape has. Each is only loaded if a card needs it.
func (h *Handler) facts(ctx context.Context, all []collection.Collection) (f listFacts, err error) {
	some := func(is func(c collection.Collection) bool) bool { return slices.ContainsFunc(all, is) }
	if some(func(c collection.Collection) bool { return len(c.CopyPlaces) > 0 }) {
		places, err := h.app.Places(ctx)
		if err != nil {
			return f, err
		}
		f.places = map[string]string{}
		for _, p := range places {
			f.places[p.ID] = p.Name
		}
	}
	if some(func(c collection.Collection) bool { return c.Settings.Photos != nil }) {
		previews, err := h.app.Previews(ctx)
		if err != nil {
			return f, err
		}
		f.previews = map[string]int64{}
		for _, u := range previews.Usage {
			f.previews[u.Collection] = u.Bytes
		}
	}
	if some(func(c collection.Collection) bool { return c.Kind == collection.Snapshot && len(c.Volumes) > 0 }) {
		contents, err := h.app.TapeContents(ctx)
		if err != nil {
			return f, err
		}
		f.snapshots = map[string]int{}
		for tape, c := range contents {
			f.snapshots[tape] = c.Snapshots
		}
	}
	return f, nil
}

func (h *Handler) undecided(ctx context.Context) (templ.Component, error) {
	changes, err := h.app.Changes(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	excluded, err := h.app.Exclusions(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	vm := UndecidedOn(routes.Collections(), undecidedID, changes.NotInCollection, excluded.Paths)
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	vm.AddNotRead(last, all, excluded.Paths, h.now())
	guesses := NewGuesses(s)
	for i := range vm.Rows {
		vm.Rows[i].Guess = guesses.Text(changes.NotInCollection.Folders[i].Path, all)
	}
	return Undecided(vm), nil
}

// The actions. Each has a twin in the API that calls the same method of app.

// Archive is "Start now anyway" and "Add to queue", also on the pages Overview and Jobs.
func (h *Handler) Archive(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ArchiveCollection(r.Context(), r.PathValue("id"), r.FormValue("force") == "true")
	h.live.Answer(w, r, listID, err)
}

// LeaveOut takes a folder to the list of those that are left out on purpose, or off it, and
// a pattern of names to its list, or off it. The lists are those of now and not those of the
// page, which can be old: otherwise the button would undo what somebody has done in another
// tab. A list that the request does not touch stays as it is.
func (h *Handler) LeaveOut(w http.ResponseWriter, r *http.Request) {
	change, err := h.exclusions(r)
	if err == nil {
		_, err = h.app.SetExclusions(r.Context(), change)
	}
	id := undecidedID
	if change.Paths == nil && change.Patterns != nil {
		id = LeftOutID
	}
	h.live.Answer(w, r, id, err)
}

func (h *Handler) exclusions(r *http.Request) (app.ExclusionsChange, error) {
	var change app.ExclusionsChange
	now, err := h.app.Exclusions(r.Context())
	if err != nil {
		return change, err
	}
	r.ParseForm() // what cannot be read is missing, and app says so
	v := r.Form
	if v.Has(fieldLeaveOut) || v.Has(fieldPutBack) {
		change.Paths = edited(now.Paths, v[fieldLeaveOut], v[fieldPutBack])
	}
	if v.Has(fieldAddPattern) || v.Has(fieldRemovePattern) {
		change.Patterns = edited(now.Patterns, v[fieldAddPattern], v[fieldRemovePattern])
	}
	return change, nil
}

// edited is a list with some entries added at its end, and others taken out.
func edited(list, add, remove []string) []string {
	out := slices.Clone(list)
	for _, entry := range add {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return slices.DeleteFunc(out, func(entry string) bool { return slices.Contains(remove, entry) })
}
