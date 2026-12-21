// Package collections has the list of collections and the form for a new one.
package collections

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the two pages need.
type App interface {
	Collections(ctx context.Context) ([]collection.Collection, error)
	ItemChoices(ctx context.Context) (map[string]app.ItemChoice, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	NotQueued(ctx context.Context) ([]collection.NotQueued, error)
	Scan(ctx context.Context) (scan.Status, error)
	Changes(ctx context.Context) (*collection.NASChanges, error)
	Suggestions(ctx context.Context) (*collection.Suggestions, error)
	Exclusions(ctx context.Context) (*app.Exclusions, error)
	StorageTree(ctx context.Context, path string) ([]storage.Node, error)

	AddFolder(ctx context.Context, id string, folder collection.NewFolder) (*collection.Folder, error)
	SetExclusions(ctx context.Context, change app.ExclusionsChange) (*app.Exclusions, error)
	PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error)
	ArchiveCollection(ctx context.Context, id string, force bool) (*job.Job, error)
	CreateCollection(ctx context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error)
}

// The fragments. They are the ids of their elements.
const (
	listID      = "collections-list"
	undecidedID = "collections-undecided"
	newID       = "collections-new"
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
	// The progress of a job comes every second, and this list is long. So it says that a
	// job writes, and Jobs says how far it is.
	live.Add(listID, access.Read, h.list, events.CollectionUpdated{}, events.JobUpdated{}, events.QueueChanged{}, events.TapeUpdated{}, events.ScanDone{},
		events.DriveUpdated{}, events.BlankTapesChanged{})
	live.Add(undecidedID, access.Read, h.undecided, events.CollectionUpdated{}, events.ScanDone{}, events.SetupUpdated{})
	live.Add(newID, access.Read, h.newForm)
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		List:      live.Fragment(listID),
		Undecided: live.Fragment(undecidedID),
		Shell:     live.Shell(copy.Collections, layout.Collections),
	}))
}

// NewPage has the form for a new collection. The query may fill in its fields, such as
// the folder for which somebody wants the collection.
func (h *Handler) NewPage(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(context.WithValue(r.Context(), filledIn{}, r.URL.Query()))
	live := h.live.Page(r)
	h.render.OK(w, r, NewPage(NewPageVM{
		Form:  live.Fragment(newID),
		Shell: live.Shell(copy.CollectionNew, layout.Collections),
	}))
}

// filledIn is the key of the fields that the query of NewPage has.
type filledIn struct{}

// What the fragments load.

var notEnded = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped, job.Queued, job.Scheduled}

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
	vm := newList(all, choices, jobs.Items, waits, last.Problems, h.now())
	vm.Unscanned = NewUnscanned(all, last, listID)
	return List(vm), nil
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
	vm := UndecidedOn(undecidedID, changes.NotInCollection, all, excluded.Paths)
	for i := range vm.Rows {
		vm.Rows[i].Guess = Guess(vm.Rows[i].Path, s, all)
	}
	return Undecided(vm), nil
}

func (h *Handler) newForm(ctx context.Context) (templ.Component, error) {
	v := defaults()
	given, _ := ctx.Value(filledIn{}).(url.Values)
	for field, values := range given {
		v[field] = values
	}
	// A preview that fails says why next to its field, and the form is there.
	preview, err := h.previewOf(ctx, v)
	wrong, ok := problemOf(err, foldersOf(v))
	if err != nil && !ok {
		return nil, err
	}
	return h.form(ctx, v, preview, wrong)
}

// previewOf says what the form would do, if it has a folder.
func (h *Handler) previewOf(ctx context.Context, v url.Values) (*app.CollectionPreview, error) {
	if len(foldersOf(v)) == 0 {
		return nil, nil
	}
	return h.app.PreviewCollection(ctx, previewRequest(v))
}

// form builds the form from its fields.
func (h *Handler) form(ctx context.Context, v url.Values, preview *app.CollectionPreview, wrong problem) (templ.Component, error) {
	changes, err := h.app.Changes(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	var chosen []folder
	for _, path := range foldersOf(v) {
		chosen = append(chosen, h.lookUp(ctx, path))
	}
	return NewForm(newNew(v, chosen, changes.NotInCollection.Folders, all, preview, wrong)), nil
}

// lookUp finds out about a folder. A path that is not in the storage folder, or a share
// that does not answer, is nothing that this can say: creating the collection does.
func (h *Handler) lookUp(ctx context.Context, path string) folder {
	f := folder{path: path}
	nodes, err := h.app.StorageTree(ctx, parent(path))
	if err != nil {
		f.missing = app.Explain(err).Code == fault.NotFound
		return f
	}
	i := slices.IndexFunc(nodes, func(n storage.Node) bool { return n.Path == path })
	if i < 0 {
		f.missing = true
		return f
	}
	f.node = &nodes[i]
	return f
}

// The actions. Each has a twin in the API that calls the same method of app.

// Archive is "Start now anyway" and "Add to queue", also on the pages Overview and Jobs.
func (h *Handler) Archive(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ArchiveCollection(r.Context(), r.PathValue("id"), r.FormValue("force") == "true")
	h.live.Answer(w, r, listID, err)
}

// AddFolder adds a folder that belongs to nobody to a collection.
func (h *Handler) AddFolder(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.AddFolder(r.Context(), r.PathValue("id"), newFolderOf(r))
	h.live.Answer(w, r, undecidedID, err)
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
	v := fields(r)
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

// Preview returns the form with what it would do, and with the lines of folders that
// were typed. The page Collection settings has the same button, and gets its numbers.
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	v := r.Form
	if !v.Has(fieldCollection) {
		v = fields(r)
	}
	preview, err := h.app.PreviewCollection(r.Context(), previewRequest(v))
	if v.Has(fieldCollection) {
		answerCounts(h.render, h.live, w, r, preview, err)
		return
	}
	h.answerForm(w, r, preview, err)
}

// previewRequest reads a form. That of a collection that exists has no folders, because
// they change without it.
func previewRequest(v url.Values) collection.PreviewRequest {
	if id := v.Get(fieldCollection); id != "" {
		set := settingsChanges(v)
		return collection.PreviewRequest{Collection: id, Kind: set.Kind, Archive: set.Archive}
	}
	kind, folders := kindOf(v), newFolders(foldersOf(v))
	return collection.PreviewRequest{Kind: &kind, Folders: &folders, Archive: changes(v, kind).Archive}
}

// Create adds the collection and leads to the list, or to the choice of its items if
// somebody wants to begin with that. The setup has a small form of its own,
// and stays where it is.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	set, folders := newCollection(fields(r))
	c, err := h.app.CreateCollection(r.Context(), set, folders)
	if h.live.OnAnotherPage(r, newID) {
		if wrong, ok := problemOf(err, nil); ok && wrong.field == fieldName {
			failName(h.render, w, r, "", err, wrong, "")
			return
		}
		h.live.Answer(w, r, newID, err)
		return
	}
	if err == nil {
		next := routes.Collections()
		if choice, ok := app.ItemChoiceOf(*c); ok && choice.NewLater {
			next = routes.CollectionItems(c.ID)
		}
		w.Header().Set("HX-Redirect", next)
		return
	}
	h.answerForm(w, r, nil, err)
}

func newCollection(v url.Values) (collection.Changes, []collection.NewFolder) {
	kind := kindOf(v)
	set := changes(v, kind)
	set.Kind = &kind
	if set.Name != nil && *set.Name == "" {
		set.Name = nil // so that the message is that there has to be one
	}
	folders := newFolders(foldersOf(v))
	for i := range folders {
		folders[i].IncludeSubfolders = withSubfolders(v)
	}
	return set, folders
}

// answerForm returns the form with everything that was typed. An error of a field is next
// to it, and any other one next to the form.
func (h *Handler) answerForm(w http.ResponseWriter, r *http.Request, preview *app.CollectionPreview, err error) {
	v := fields(r)
	wrong, ok := problemOf(err, foldersOf(v))
	if err != nil && !ok {
		h.live.Answer(w, r, newID, err)
		return
	}
	if err != nil && wrong.field != fieldFolder {
		// The numbers stay, because only a name or another setting was wrong. If that stands
		// in their way, they are gone until it is right.
		preview, _ = h.previewOf(r.Context(), v)
	}
	form, failed := h.form(r.Context(), v, preview, wrong)
	switch {
	case failed != nil:
		h.live.Answer(w, r, newID, failed)
	case err != nil:
		h.render.FailPage(w, r, err, func(string) templ.Component { return form })
	default:
		h.render.OK(w, r, form)
	}
}

// fields returns what the form has sent, with the defaults for what is missing.
func fields(r *http.Request) url.Values {
	r.ParseForm() // what cannot be read is missing, and app says so
	v := defaults()
	for field, values := range r.Form {
		v[field] = values
	}
	return v
}
