// Package itemchoice is the page on which the user chooses what of a collection goes on
// tape: its folders, the items of one of them, and what the choice gives.
//
// Nothing changes before Save. Until then the page itself has the choice, as a draft, and
// sends it with every request. The answer is the whole form, with every box and every number
// as it would be. So the choice survives another folder, another page of the list and a
// filter, and a tab that is closed leaves nothing behind.
package itemchoice

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs.
type App interface {
	Collection(ctx context.Context, id string) (*collection.Collection, error)
	CollectionItems(ctx context.Context, id string, filter collection.ItemFilter, page paging.Request) (paging.Page[collection.ItemEntry], error)
	PlanChoice(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error)
	ChooseItems(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Scan(ctx context.Context) (scan.Status, error)
	Drives() []drives.Drive
	RestoreFolders() app.RestoreFolders // Original is the storage folder
}

const (
	// formID is the form with everything that depends on the choice. It is no live
	// fragment, because no update may replace what somebody is ticking.
	formID = "collections-choose"
	// nowID says what a scan or a job does right now. It is a live fragment inside the form.
	nowID = "collections-choose-now"
	// firstID follows the first scan of the collection, and gets the form again when that has
	// ended. It is a live fragment inside the form too, which is there only until then.
	firstID = "collections-choose-first"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragment of the page. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	live.AddFor(nowID, access.Read, h.busy, events.ScanProgress{}, events.ScanDone{}, events.JobUpdated{}, events.QueueChanged{})
	live.AddFor(firstID, access.Read, h.first, events.ScanProgress{}, events.ScanDone{}, events.CollectionUpdated{})
	return h
}

func (h *Handler) busy(ctx context.Context, id string) (templ.Component, error) {
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.jobs(ctx)
	if err != nil {
		return nil, err
	}
	return Now(newNow(id, last, jobs)), nil
}

func (h *Handler) first(ctx context.Context, id string) (templ.Component, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	return First(newFirst(*c, last)), nil
}

// Page shows the collection with nothing changed, unless the address has changes.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live, id := h.live.Page(r), r.PathValue("id")
	d, err := h.load(r.Context(), id, readState(r.URL.Query()))
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	form, err := h.form(r.Context(), d)
	if err != nil {
		live.Fail(w, layout.Collections, err)
		return
	}
	live.Inside(sse.ID(nowID, id))
	live.Inside(sse.ID(firstID, id))
	h.render.OK(w, r, Page(PageVM{
		Name: d.collection.Name, Save: saveButton(id), Form: form,
		Shell: live.Shell(copy.ChooseTitle(d.collection.Name), layout.Collections),
	}))
}

// Choose answers everything that somebody does in the form, with the form as it is then.
// It stores nothing.
func (h *Handler) Choose(w http.ResponseWriter, r *http.Request) {
	r.ParseForm() // what cannot be read is missing, and then nothing is chosen
	h.answer(w, r, readState(r.PostForm).act(r.PostForm), nil)
}

// Save stores the choice and leads to the collections.
func (h *Handler) Save(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	st := readState(r.PostForm).act(r.PostForm)
	if st.TooMany {
		h.answer(w, r, st, nil)
		return
	}
	// Nothing to save is fine for a form, but not for a request that is none.
	if request := st.request(); st.Version == 0 || len(request.Changes) > 0 || request.NewItems != "" {
		_, err := h.app.ChooseItems(r.Context(), r.PathValue("id"), request)
		if err != nil {
			h.answer(w, r, st, err)
			return
		}
	}
	w.Header().Set("HX-Redirect", routes.Collections())
}

// answer returns the form. If saving has failed because something is different now, the
// form says so and shows the new state with the changes on top of it.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, st state, failed error) {
	if failed != nil && !isOutdated(failed) {
		h.render.FailAction(w, r, formID, failed)
		return
	}
	d, err := h.load(r.Context(), r.PathValue("id"), st)
	if err != nil {
		h.render.FailAction(w, r, formID, err)
		return
	}
	form, err := h.form(r.Context(), d)
	if err != nil {
		h.render.FailAction(w, r, formID, err)
		return
	}
	if failed != nil {
		h.render.FailPage(w, r, failed, func(string) templ.Component { return form })
		return
	}
	h.render.OK(w, r, form)
}

// form renders what was loaded.
func (h *Handler) form(ctx context.Context, d data) (templ.Component, error) {
	now, err := h.busy(ctx, d.collection.ID)
	if err != nil {
		return nil, err
	}
	vm := newForm(d, now, h.now())
	last, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	if isFirstScan(d.collection, last) {
		vm.List.First = First(newFirst(d.collection, last))
		vm.List.FirstID = sse.ID(firstID, d.collection.ID)
	}
	return Form(vm), nil
}

// state is what the form sends.
type state struct {
	Version int64 // of the collection that the page has shown; 0 for the one that it has now
	Draft   draft
	// NewItems is the setting as it is on the page, and NewWere as it is saved.
	NewItems, NewWere string

	Folder string // "" for the first one
	Show   catalog.Show
	Names  string
	Cursor string
	Trail  []string // the cursors of the pages between the first one and this one

	// These are only for the answer.
	TooMany  bool // the last change did not fit into the draft
	Outdated bool // somebody else has saved something
	Gone     int  // items of the draft that are not there any more
}

// The other fields of the form.
const (
	fieldVersion  = "version"
	fieldChanges  = "changes"
	fieldNew      = "new_items"
	fieldNewWere  = "new_were"
	fieldFolder   = "path"
	fieldShow     = "show"
	fieldNames    = "q"
	fieldShowWas  = "show_was" // what the list shows, whatever the controls say meanwhile
	fieldNamesWas = "q_was"
	fieldCursor   = "cursor"
	fieldTrail    = "trail"
	fieldNext     = "next"
	// fieldDo has what a button does: one of these, or doOpen with a folder.
	fieldDo   = "do"
	doAll     = "all"
	doNone    = "none"
	doOlder   = "older"
	doNewer   = "newer"
	doDiscard = "discard"
	doOpen    = "open:"
)

func readState(v url.Values) state {
	st := state{
		Draft: readDraft(v.Get(fieldChanges)), NewItems: v.Get(fieldNew), NewWere: v.Get(fieldNewWere),
		Folder: v.Get(fieldFolder), Show: catalog.Show(v.Get(fieldShow)), Names: strings.TrimSpace(v.Get(fieldNames)),
		Cursor: v.Get(fieldCursor), Trail: strings.Fields(v.Get(fieldTrail)),
	}
	st.Version, _ = strconv.ParseInt(v.Get(fieldVersion), 10, 64)
	if !slices.Contains(catalog.Shows, st.Show) {
		st.Show = catalog.ShowOpen
	}
	return st
}

// act does what somebody has done in the form.
func (st state) act(v url.Values) state {
	changes := ticked(v)
	// The buttons are for the list as it was shown.
	shown, names := catalog.Show(v.Get(fieldShowWas)), v.Get(fieldNamesWas)
	if do := v.Get(fieldDo); do == doAll || do == doNone {
		c := change{Path: st.Folder, Names: names, To: collection.ItemsNow}
		if do == doNone {
			c.To = collection.ItemsLater
		}
		changes = append(changes, c)
	}
	before := st.Draft
	for _, c := range changes {
		st.Draft = st.Draft.add(c)
	}
	if len(st.Draft) > maxChanges {
		st.Draft, st.TooMany = before, true
	}

	if shown != st.Show || names != st.Names {
		st.Cursor, st.Trail = "", nil
	}
	switch do := v.Get(fieldDo); {
	case do == doDiscard:
		st = state{Folder: st.Folder, Show: st.Show, Names: st.Names}
	case do == doOlder && v.Get(fieldNext) != "":
		if st.Cursor != "" {
			st.Trail = append(st.Trail, st.Cursor)
		}
		st.Cursor = v.Get(fieldNext)
	case do == doNewer && len(st.Trail) == 0:
		st.Cursor = ""
	case do == doNewer:
		last := len(st.Trail) - 1
		st.Trail, st.Cursor = st.Trail[:last], st.Trail[last]
	case strings.HasPrefix(do, doOpen):
		// Another folder has other names.
		st.Folder, st.Names, st.Cursor, st.Trail = strings.TrimPrefix(do, doOpen), "", "", nil
	}
	return st
}

// page returns the number of the page of the list.
func (st state) page() int {
	if st.Cursor == "" {
		return 1
	}
	return len(st.Trail) + 2
}

func (st state) request() collection.ChoiceRequest {
	request := collection.ChoiceRequest{Version: st.Version, Changes: st.Draft.choices()}
	if st.NewItems != st.NewWere {
		request.NewItems = st.NewItems
	}
	return request
}

// data is everything that the form shows.
type data struct {
	state
	root       string // the storage folder
	collection collection.Collection
	tree       []folder
	more       int // folders that are not in tree
	open       *catalog.Folder
	list       paging.Page[collection.ItemEntry]
	choice     collection.Choice
	jobs       []job.Job // all that have not ended, in the order of the queue
	rate       int64     // in bytes per second, or 0
}

// folder is one of the collection or below one, on the way to the one that is open.
type folder struct {
	collection.ItemEntry
	depth int
}

// attempts is how often load begins again. Every time, somebody else was faster.
const attempts = 5

// load collects what the form shows. If the collection is not what the page was made from,
// the changes go on top of the new state.
func (h *Handler) load(ctx context.Context, id string, st state) (d data, err error) {
	for range attempts {
		d, err = h.loadOnce(ctx, id, st)
		if err == nil || !isOutdated(err) {
			return d, err
		}
		if gone, ok := app.Explain(err).Details["items"].([]int64); ok {
			left := st.Draft.without(gone)
			st.Gone += len(st.Draft) - len(left)
			st.Draft = left
		}
	}
	return d, err
}

// isOutdated says that a choice was refused because something else has changed since: the
// collection, or an item that is gone.
func isOutdated(err error) bool {
	f := app.Explain(err)
	return f.Code == fault.Conflict && (f.Details["version"] != nil || f.Details["items"] != nil)
}

func (h *Handler) loadOnce(ctx context.Context, id string, st state) (data, error) {
	c, err := h.app.Collection(ctx, id)
	if err != nil {
		return data{}, err
	}
	if c.Settings.Archive == nil {
		return data{}, fault.New(fault.NotFound, "%s", copy.ChooseNoChoice(c.Name))
	}
	saved := c.Settings.Archive.NewItems
	if st.Version != c.Version {
		st.Outdated = st.Outdated || st.Version != 0
		if st.NewItems == st.NewWere {
			st.NewItems = saved // or what the other one has chosen would be taken back
		}
		st.Version = c.Version
	}
	if st.NewWere = saved; st.NewItems != collection.ItemsNow && st.NewItems != collection.ItemsLater {
		st.NewItems = saved
	}
	st.Draft = st.Draft.in(c.Folders)

	d := data{collection: *c, state: st, root: h.app.RestoreFolders().Original}
	choice, err := h.app.PlanChoice(ctx, id, st.request())
	if err != nil {
		return data{}, err
	}
	if d.choice = *choice; choice.Changed == 0 {
		d.Draft = nil // everything is as it was
	}
	if err := h.folders(ctx, &d); err != nil {
		return data{}, err
	}
	filter := collection.ItemFilter{Folder: d.Folder, Show: st.Show, Names: st.Names, If: d.Draft.choices()}
	if d.Folder != "" {
		d.list, err = h.app.CollectionItems(ctx, id, filter, paging.Request{Limit: pageSize, Cursor: st.Cursor})
		if err != nil {
			return data{}, err
		}
	}
	d.tidy()
	if d.jobs, err = h.jobs(ctx); err != nil {
		return data{}, err
	}
	for _, drive := range h.app.Drives() {
		if drive.Role == drives.RoleAll || drive.Role == drives.RoleNewVolumes {
			_, rate := drive.Generation.Native()
			d.rate = max(d.rate, rate*3/4) // what a NAS usually gives
		}
	}
	return d, nil
}

// pageSize is how many entries of a folder are on a page, and treeSize how many folders are
// on the left.
const (
	pageSize = 50
	treeSize = 300
)

// folders finds the folders of the collection, and those on the way to the open one. A
// folder that does not exist opens the first one.
func (h *Handler) folders(ctx context.Context, d *data) error {
	tops, err := h.below(ctx, d, "")
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tops, func(e collection.ItemEntry) bool { return within(d.Folder, e.Path) })
	if i < 0 {
		if d.Folder, d.Cursor, d.Trail = "", "", nil; len(tops) == 0 {
			return nil
		}
		i, d.Folder = 0, tops[0].Path
	}
	var add func(entries []collection.ItemEntry, depth int) error
	add = func(entries []collection.ItemEntry, depth int) error {
		for at, e := range entries {
			isOpen, onTheWay := e.Path == d.Folder, within(d.Folder, e.Path)
			if at >= treeSize && !onTheWay {
				d.more++
				continue
			}
			d.tree = append(d.tree, folder{e, depth})
			if isOpen {
				d.open = e.Folder
			}
			if !onTheWay {
				continue
			}
			inside, err := h.below(ctx, d, e.Path)
			if err != nil {
				return err
			}
			if err := add(inside, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return add(tops, 0)
}

// below returns the folders with items directly in a folder, or those of the collection. The
// list has them before the items.
func (h *Handler) below(ctx context.Context, d *data, at string) (all []collection.ItemEntry, err error) {
	for cursor := ""; ; {
		page, err := h.app.CollectionItems(ctx, d.collection.ID, collection.ItemFilter{Folder: at, Show: catalog.ShowAll, If: d.Draft.choices()}, paging.Request{Limit: 200, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, e := range page.Items {
			if e.Folder == nil {
				return all, nil
			}
			all = append(all, e)
		}
		if cursor = page.Next; cursor == "" {
			return all, nil
		}
	}
}

// tidy drops entries for single items that change nothing: somebody has ticked the box and
// unticked it again.
func (d *data) tidy() {
	for _, e := range d.list.Items {
		if e.Item == nil || e.Changed {
			continue
		}
		entries := 0
		for _, c := range d.Draft {
			if c.touches(e.Item.ID, e.Path) {
				entries++
			}
		}
		if entries == 1 {
			d.Draft = slices.DeleteFunc(slices.Clone(d.Draft), func(c change) bool { return c.Item == e.Item.ID })
		}
	}
}

// notEnded are the states of the jobs that can matter here.
var notEnded = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped, job.Queued, job.Scheduled}

func (h *Handler) jobs(ctx context.Context) ([]job.Job, error) {
	page, err := h.app.Jobs(ctx, notEnded, paging.Request{Limit: paging.MaxLimit})
	return page.Items, err
}
