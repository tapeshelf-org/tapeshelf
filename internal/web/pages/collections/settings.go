package collections

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// SettingsApp is what the page Collection settings needs.
type SettingsApp interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Places(ctx context.Context) ([]library.Place, error)
	Changes(ctx context.Context) (*collection.NASChanges, error)

	Summary(ctx context.Context, id string) (*describing.Summary, error)

	PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error)
	UpdateCollection(ctx context.Context, id string, version int64, set collection.Changes) (*collection.Collection, error)
	StopCollection(ctx context.Context, id string) error
	DeleteCollection(ctx context.Context, id string) error
	AddFolder(ctx context.Context, id string, folder collection.NewFolder) (*collection.Folder, error)
	RemoveFolder(ctx context.Context, id string, folder int64) error
	UpdateSummary(ctx context.Context, id string) (*describing.Summary, error)
	TestExporter(ctx context.Context, id string, address *string) (*describing.Tested, error)
	jobspage.CopiesApp
}

// The fragments of the page. The argument of each is the id of the collection. The folders
// are outside of the form, because they change at once and others may change them too,
// while nothing touches what somebody types into the form.
const (
	headID     = "collections-head"
	foldersID  = "collections-folders"
	settingsID = "collections-settings"
	countsID   = "collections-counts"
	sideID     = "collections-side"
	saidID     = "collections-exporter" // in the form
	testedID   = "collections-tested"   // the same
)

// SettingsHandler is the page Collection settings.
type SettingsHandler struct {
	render render.Renderer
	live   *sse.Live
	app    SettingsApp
	now    func() time.Time
}

// NewSettings registers the fragments of the page. now is time.Now, except in tests.
func NewSettings(rd render.Renderer, live *sse.Live, a SettingsApp, now func() time.Time) *SettingsHandler {
	h := &SettingsHandler{render: rd, live: live, app: a, now: now}
	live.AddFor(headID, access.Read, h.head, events.CollectionUpdated{})
	live.AddFor(foldersID, access.Read, h.folders, events.CollectionUpdated{}, events.ScanDone{})
	live.AddFor(settingsID, access.Read, h.form) // a form, so without events
	live.AddFor(countsID, access.Read, h.counts) // it can belong to settings that are not saved
	live.AddFor(saidID, access.Read, h.said, events.CollectionUpdated{}, events.SummaryUpdated{})
	live.AddFor(testedID, access.Read, h.untested) // the answer to a button
	live.AddFor(sideID, access.Read, h.side, events.CollectionUpdated{}, events.TapeUpdated{}, events.QueueChanged{}, events.JobUpdated{})
	return h
}

func (h *SettingsHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	c, err := h.app.Collection(r.Context(), r.PathValue("id"))
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	live.Inside(sse.ID(saidID, c.ID))
	h.render.OK(w, r, SettingsPage(SettingsPageVM{
		Head:    live.Fragment(sse.ID(headID, c.ID)),
		Folders: live.Fragment(sse.ID(foldersID, c.ID)),
		Form:    live.Fragment(sse.ID(settingsID, c.ID)),
		Side:    live.Fragment(sse.ID(sideID, c.ID)),
		Shell:   live.Shell(c.Name, layout.Collections),
	}))
}

// What the fragments load.

func (h *SettingsHandler) head(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	return Head(newHead(*c)), nil
}

func (h *SettingsHandler) folders(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	var unassigned []collection.UnassignedFolder
	// They are only a suggestion, so the page works without them.
	if changes, err := h.app.Changes(ctx); err == nil {
		unassigned = changes.NotInCollection.Folders
	}
	return Folders(newFolderList(*c, unassigned)), nil
}

// known is what the form needs besides its fields.
type known struct {
	collection collection.Collection
	all        []collection.Collection
	places     []library.Place
	choice     *app.ItemChoice // nil for a collection of snapshots
	summary    describing.Summary
	now        time.Time
}

func (h *SettingsHandler) load(ctx context.Context, id string) (k known, err error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return k, err
	}
	k.collection, k.now = *c, h.now()
	if k.all, err = h.app.Collections(ctx); err != nil {
		return k, err
	}
	if k.places, err = h.app.Places(ctx); err != nil {
		return k, err
	}
	said, err := h.app.Summary(ctx, id)
	if err != nil {
		return k, err
	}
	k.summary = *said
	if choice, ok := app.ItemChoiceOf(*c); ok {
		k.choice = &choice
	}
	return k, nil
}

func (h *SettingsHandler) form(ctx context.Context, id string) (templ.Component, error) {
	k, err := h.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return SettingsForm(newSettings(k, nil, problem{})), nil
}

// counts goes through all files of the collection, which can take some seconds. So the
// page asks for it when everything else is there.
func (h *SettingsHandler) counts(ctx context.Context, id string) (templ.Component, error) {
	preview, err := h.app.PreviewCollection(ctx, collection.PreviewRequest{Collection: id})
	if err != nil {
		return nil, err
	}
	return Counts(newCounts(id, preview, false)), nil
}

func (h *SettingsHandler) side(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	jobs, err := h.app.Jobs(ctx, notEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	k := jobspage.Known{All: []collection.Collection{*c}, Jobs: jobs.Items, Now: h.now()}
	if err := k.WhyNoCopies(ctx, h.app); err != nil {
		return nil, err
	}
	return Side(newSide(*c, k)), nil
}

// The actions. Each has a twin in the API that calls the same method of app.

// Save stores the form, or the state alone from one of the buttons next to it.
func (h *SettingsHandler) Save(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm() // what cannot be read is missing, and app says so
	s, err := h.read(r.Context(), id, r.Form, h.live.OnAnotherPage(r, sse.ID(settingsID, id)))
	if err != nil {
		h.answerOther(w, r, id, err)
		return
	}
	_, err = h.app.UpdateCollection(r.Context(), id, s.version, s.set)
	h.saved(w, r, s, err)
}

// submitted is what a request wants to change.
type submitted struct {
	known
	typed   url.Values
	set     collection.Changes
	version int64
}

// read gets atOnce for a form that sends each change by itself, as in the setup. Nobody can
// look at such a form before it is saved. So it changes only what the user has changed, and
// is refused if somebody else has changed the same.
func (h *SettingsHandler) read(ctx context.Context, id string, typed url.Values, atOnce bool) (s submitted, err error) {
	s.typed = typed
	s.version, _ = strconv.ParseInt(typed.Get(fieldVersion), 10, 64) // no collection has version 0
	if typed.Has(fieldState) {
		s.set.State = text[collection.State](typed, fieldState)
		return s, nil
	}
	if s.known, err = h.load(ctx, id); err != nil {
		return s, err
	}
	if typed.Has(fieldNoExporter) {
		// The question named the exporter, so it has to be the same. Everything else in the
		// form stays as it was typed, and waits for Save.
		only := url.Values{fieldAddress: {typed.Get(wasPrefix + fieldAddress)}, wasPrefix + fieldAddress: typed[wasPrefix+fieldAddress]}
		if len(changedSince(only, s.known)) == 0 {
			s.version = s.collection.Version
		}
		s.typed = maps.Clone(typed)
		s.typed.Del(fieldAddress)
		s.typed.Del(fieldMinutes)
		s.set.Exporter = &collection.ExporterChanges{Remove: true}
		return s, nil
	}
	if atOnce {
		if both := changedByBoth(typed, s.known); len(both) > 0 {
			stale := fault.New(fault.Conflict, "%s", copy.QuickClash(strings.Join(both, ", "), lostName(typed, s.known)))
			stale.Details = map[string]any{"version": s.collection.Version}
			return s, stale
		}
		s.set, s.version = settingsChanges(onlySent(merge(typed, s.known), typed)), s.collection.Version
		return s, nil
	}
	s.set = settingsChanges(typed)
	if len(changedSince(typed, s.known)) == 0 {
		// Something else has changed since the page was loaded, such as the state, or
		// nothing at all. The form does not touch that, so nothing is overwritten.
		s.version = s.collection.Version
	}
	return s, nil
}

// saved answers with the form as it is stored now. If somebody else was faster, it has
// what both have changed, and can be saved again.
func (h *SettingsHandler) saved(w http.ResponseWriter, r *http.Request, s submitted, err error) {
	id := r.PathValue("id")
	fragment := sse.ID(settingsID, id)
	if s.set.State != nil {
		h.live.Answer(w, r, sse.ID(sideID, id), err)
		return
	}
	if h.live.OnAnotherPage(r, fragment) {
		if wrong, ok := problemOf(err, nil); ok && wrong.field == fieldName {
			failName(h.render, w, r, id, err, wrong, copy.QuickNotSaved)
			return
		}
		h.answerOther(w, r, id, err)
		return
	}
	now, failed := h.load(r.Context(), id)
	if failed != nil {
		h.live.Answer(w, r, fragment, failed)
		return
	}
	if err == nil {
		vm := newSettings(now, nil, problem{})
		vm.Saved = savedAt(h.now())
		if s.typed.Has(fieldNoExporter) {
			vm = newSettings(now, s.typed, problem{})
			vm.Saved = copy.ExporterRemoved
		}
		h.render.OK(w, r, SettingsForm(vm))
		return
	}
	var vm SettingsVM
	wrong, ok := problemOf(err, nil)
	clash := changedSince(s.typed, now)
	switch {
	case ok:
		vm = newSettings(now, s.typed, wrong)
	case app.IsStale(err) && len(clash) > 0:
		vm = newSettings(now, s.typed, problem{})
		vm.Clash = clashOf(clash)
	case app.Explain(err).Code == fault.KindImmutable:
		// The first tape came after the page. The form has the kind of now, and everything
		// else that was typed.
		typed := maps.Clone(s.typed)
		typed.Del(fieldKind)
		vm = newSettings(now, typed, problem{})
		vm.Clash = copy.CollectionSettingsKindFixed(app.Explain(err).Message, copy.CollectionKind(string(now.collection.Kind)))
	default:
		h.live.Answer(w, r, fragment, err)
		return
	}
	h.render.FailPage(w, r, err, func(string) templ.Component { return SettingsForm(vm) })
}

// answerOther answers a form that does not have the page for itself.
func (h *SettingsHandler) answerOther(w http.ResponseWriter, r *http.Request, id string, err error) {
	fragment := sse.ID(settingsID, id)
	if err != nil && app.IsStale(err) && h.live.OnAnotherPage(r, fragment) {
		h.live.AnswerStale(w, r, fragment, err)
		return
	}
	h.live.Answer(w, r, fragment, err)
}

// Preview says what the settings in the form would make of the files. It leaves the form
// alone.
func (h *SettingsHandler) Preview(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	preview, err := h.app.PreviewCollection(r.Context(), previewRequest(r.Form))
	answerCounts(h.render, h.live, w, r, preview, err)
}

func answerCounts(rd render.Renderer, live *sse.Live, w http.ResponseWriter, r *http.Request, preview *app.CollectionPreview, err error) {
	id := r.Form.Get(fieldCollection)
	if err != nil {
		live.Answer(w, r, sse.ID(countsID, id), err)
		return
	}
	rd.OK(w, r, Counts(newCounts(id, preview, true)))
}

// Stop ends the archiving. One of the buttons of Save undoes it.
func (h *SettingsHandler) Stop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	h.live.Answer(w, r, sse.ID(sideID, id), h.app.StopCollection(r.Context(), id))
}

// Delete removes the collection. Its own page leads to the others then.
func (h *SettingsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.app.DeleteCollection(r.Context(), id); err != nil || h.live.OnAnotherPage(r, sse.ID(sideID, id)) {
		h.live.Answer(w, r, sse.ID(sideID, id), err)
		return
	}
	w.Header().Set("HX-Redirect", routes.Collections())
}

// AddFolder is the button of two pages. Handler.AddFolder takes its place where the list of
// collections exists, and answers with the fragment that the button names.
func (h *SettingsHandler) AddFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.AddFolder(r.Context(), id, newFolderOf(r))
	h.live.Answer(w, r, sse.ID(foldersID, id), err)
}

func (h *SettingsHandler) RemoveFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	folder, _ := strconv.ParseInt(r.PathValue("fid"), 10, 64) // no folder has the number 0
	h.live.Answer(w, r, sse.ID(foldersID, id), h.app.RemoveFolder(r.Context(), id, folder))
}
