package collections

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// ChangesApp is what the page What changed needs.
type ChangesApp interface {
	Changes(ctx context.Context) (*collection.NASChanges, error)
	ChangedFolders(ctx context.Context, filter collection.ChangeFilter) (collection.ChangedFolders, error)
	ChangedFiles(ctx context.Context, filter collection.ChangeFilter, page paging.Request) (paging.Page[collection.ChangedFile], error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	ItemChoices(ctx context.Context) (map[string]app.ItemChoice, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	NotQueued(ctx context.Context) ([]collection.NotQueued, error)
	Scan(ctx context.Context) (scan.Status, error)
	SnapshotList(ctx context.Context, id string) ([]catalog.Snapshot, error)
	jobspage.CopiesApp
}

const (
	changesNumbersID = "changes-numbers"
	changesFilesID   = "changes-files" // the argument is the query
)

// changesAtOnce is how many files a page of the list has, if it is about one kind of
// change. Otherwise it has the first changesOfEach of each kind, so that a million new
// files do not hide the ones that were moved. Neighbours in one folder share a line.
const (
	changesAtOnce = 200
	changesOfEach = 50
)

// ChangesHandler is the page What changed.
type ChangesHandler struct {
	render render.Renderer
	live   *sse.Live
	app    ChangesApp
	now    func() time.Time
}

// NewChanges registers the fragments of the page. now is time.Now, except in tests.
func NewChanges(rd render.Renderer, live *sse.Live, a ChangesApp, now func() time.Time) *ChangesHandler {
	h := &ChangesHandler{render: rd, live: live, app: a, now: now}
	live.Add(changesNumbersID, access.Read, h.numbers, events.ScanDone{}, events.CollectionUpdated{}, events.TapeUpdated{}, events.JobUpdated{}, events.QueueChanged{},
		events.DriveUpdated{}, events.BlankTapesChanged{})
	// A job that writes changes the list all the time, and nobody can read one that moves.
	live.AddFor(changesFilesID, access.Read, h.files, events.ScanDone{}, events.CollectionUpdated{})
	return h
}

func (h *ChangesHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	query := strings.TrimPrefix(strings.TrimPrefix(routes.ChangesWith(changesView(r.URL.Query())), routes.Changes()), "?")
	h.render.OK(w, r, ChangesPage(ChangesPageVM{
		Scan:    live.Fragment(ScanID),
		Numbers: live.Fragment(changesNumbersID),
		Files:   live.Fragment(sse.ID(changesFilesID, query)),
		Shell:   live.Shell(copy.Changes, layout.Overview),
	}))
}

func changesView(q url.Values) routes.ChangesView {
	v := routes.ChangesView{Change: q.Get("change"), Collection: q.Get("collection"), Path: strings.TrimSpace(q.Get("path")), Cursor: q.Get("cursor")}
	if len(v.Path) > 1 {
		v.Path = strings.TrimRight(v.Path, "/")
	}
	return v
}

func (h *ChangesHandler) numbers(ctx context.Context) (templ.Component, error) {
	changes, err := h.app.Changes(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := h.app.Jobs(ctx, notEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	waits := fetch.Get(ctx, &err, h.app.NotQueued)
	choices := fetch.Get(ctx, &err, h.app.ItemChoices)
	last := fetch.Get(ctx, &err, h.app.Scan)
	if err != nil {
		return nil, err
	}
	k := jobspage.Known{All: collectionsOf(changes), Jobs: jobs.Items, Waits: waits, Now: h.now(), Scanning: last.State != scan.Idle}
	if err := k.WhyNoCopies(ctx, h.app); err != nil {
		return nil, err
	}
	return Numbers(newNumbers(changes, last, k, choices)), nil
}

func (h *ChangesHandler) files(ctx context.Context, query string) (templ.Component, error) {
	q, _ := url.ParseQuery(query) // what cannot be read is not there
	v := changesView(q)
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
	d := changesData{view: v, known: jobspage.Known{All: all, Jobs: jobs.Items, Waits: waits, Now: h.now()}}
	filter := collection.ChangeFilter{Kind: catalog.ChangeKind(v.Change), Collection: v.Collection, Folder: v.Path}
	if filter.Kind == "" || filter.Kind == catalog.NewOrChanged {
		d.folders, err = h.app.ChangedFolders(ctx, filter)
	}
	if err == nil {
		d.lists, err = h.lists(ctx, filter, v.Cursor)
	}
	if err == nil {
		d.snapshots, err = h.snapshots(ctx, all, d.lists)
	}
	if err != nil {
		// A folder that somebody has typed can be wrong, and then the filter has to stay.
		f := app.Explain(err)
		if f.Code != fault.BadRequest && f.Code != fault.NotFound {
			return nil, err
		}
		d.wrong = strings.Replace(f.Message, "path ", copy.CollectionNewFolderWord+" ", 1)
	}
	vm := newChangedFiles(d)
	// The element has the name that was asked for, also if somebody has made it up.
	vm.ID = sse.ID(changesFilesID, query)
	return ChangedFiles(vm), nil
}

// snapshots returns the time of the newest snapshot of each collection with snapshots that has a
// deleted file in the lists.
func (h *ChangesHandler) snapshots(ctx context.Context, all []collection.Collection, lists []paging.Page[collection.ChangedFile]) (map[string]time.Time, error) {
	newest := map[string]time.Time{}
	for _, c := range all {
		deleted := slices.ContainsFunc(lists, func(list paging.Page[collection.ChangedFile]) bool {
			return slices.ContainsFunc(list.Items, func(f collection.ChangedFile) bool { return f.Collection == c.ID && f.Kind == catalog.Gone })
		})
		if c.Kind != collection.Snapshot || !deleted {
			continue
		}
		taken, err := h.app.SnapshotList(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if len(taken) > 0 {
			newest[c.ID] = taken[0].TakenAt // the newest first
		}
	}
	return newest, nil
}

// lists returns a page of one kind of change, or the beginning of each.
func (h *ChangesHandler) lists(ctx context.Context, filter collection.ChangeFilter, cursor string) ([]paging.Page[collection.ChangedFile], error) {
	if filter.Kind != "" {
		files, err := h.app.ChangedFiles(ctx, filter, paging.Request{Limit: changesAtOnce, Cursor: cursor})
		return []paging.Page[collection.ChangedFile]{files}, err
	}
	var all []paging.Page[collection.ChangedFile]
	for _, kind := range catalog.ChangeKinds {
		filter.Kind = kind
		files, err := h.app.ChangedFiles(ctx, filter, paging.Request{Limit: changesOfEach})
		if err != nil {
			return nil, err
		}
		all = append(all, files)
	}
	return all, nil
}
