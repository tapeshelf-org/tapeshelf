// Package files has the pages about files: those of a collection, those on a tape, and Find
// and restore.
package files

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the pages need to show files.
type App interface {
	Collections(ctx context.Context) ([]collection.Collection, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	Places(ctx context.Context) ([]library.Place, error)
	Trips(ctx context.Context) ([]library.Trip, error)
	CannotRead(t library.Tape) bool

	Files(ctx context.Context, id string, filter collection.FolderFilter, page paging.Request) (paging.Page[collection.Entry], error)
	Folder(ctx context.Context, id, folder string) (collection.FolderEntry, error)
	TapeFiles(ctx context.Context, id, folder string, inOrder bool, page paging.Request) (paging.Page[collection.OnTapeEntry], error)
	File(ctx context.Context, id int64) (collection.File, error)
	Item(ctx context.Context, id int64) (collection.Item, error)
	Search(ctx context.Context, search collection.Search, page paging.Request) (paging.Page[collection.File], error)
	Selected(ctx context.Context, selection collection.Selection) (collection.Selected, error)
	TapeContents(ctx context.Context) (map[string]app.TapeContents, error)
	CopiesNotQueued(ctx context.Context) ([]app.CopyDue, error)
	ChainsNotQueued(ctx context.Context) ([]app.ChainDue, error)
	TapeHasSummary(ctx context.Context, t library.Tape) (bool, error)
}

// The fragments. Each has an argument: the collection or the tape with the query of its
// page, as in "retro-games?folder=%2Fstorage", and filesOneID the number of a file.
const (
	filesFoldersID = "files-folders"
	filesListID    = "files-list"
	filesOneID     = "files-one"
	tapeListID     = "files-tape-list"
	tapePanelID    = "files-tape-panel"
)

const (
	// atOnce is how many entries a page of a list has.
	atOnce = 50
	// shownHere is how many files of a folder a list shows inside itself.
	shownHere = 20
	// requests is how often a list asks the catalog before it has enough entries. One request
	// reads only a part of the catalog, so that it is quick, and can find nothing in it.
	requests = 40
)

// Handler has the pages By collection and By tape.
type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the pages. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	changes := []events.Event{events.ScanDone{}, events.CollectionUpdated{}, events.TapeUpdated{}}
	live.AddFor(filesFoldersID, access.Read, h.folders, changes...)
	// Jobs get and lose items, and begin to write them.
	live.AddFor(filesListID, access.Read, h.list, append(slices.Clone(changes), events.QueueChanged{}, events.JobUpdated{})...)
	live.AddFor(filesOneID, access.Read, h.one, append(slices.Clone(changes), events.QueueChanged{}, events.JobUpdated{}, events.TripUpdated{})...)
	live.AddFor(tapeListID, access.Read, h.tapeList, changes...)
	live.AddFor(tapePanelID, access.Read, h.tapePanel, append(slices.Clone(changes), events.TripUpdated{}, events.SummaryUpdated{}, events.DriveUpdated{},
		events.PlacesChanged{}, events.QueueChanged{}, events.JobUpdated{}, events.BlankTapesChanged{})...)
	return h
}

// collect asks for pages until there are enough entries, the list ends, or it has asked too
// often. Next is then where to go on.
func collect[T any](cursor string, limit int, page func(paging.Request) (paging.Page[T], error)) (all paging.Page[T], err error) {
	return collectUntil(cursor, limit, page, func() bool { return false })
}

// collectUntil is collect that also ends as soon as late says so, but not before the first page.
func collectUntil[T any](cursor string, limit int, page func(paging.Request) (paging.Page[T], error), late func() bool) (all paging.Page[T], err error) {
	all.Next = cursor
	for n := range requests {
		if n > 0 && late() {
			break
		}
		next, err := page(paging.Request{Limit: limit - len(all.Items), Cursor: all.Next})
		if err != nil {
			return all, err
		}
		all.Items, all.Next = append(all.Items, next.Items...), next.Next
		if all.Next == "" || len(all.Items) >= limit {
			break
		}
	}
	return all, nil
}

// explained returns the message for an address that somebody has typed or kept, and that
// does not fit any more. Any other error stays one.
func explained(err error) (string, error) {
	if err == nil {
		return "", nil
	}
	f := app.Explain(err)
	if f.Code != fault.BadRequest && f.Code != fault.NotFound {
		return "", err
	}
	return f.Message, nil
}

// By collection.

func filesView(q url.Values) routes.FilesView {
	file, _ := strconv.ParseInt(q.Get("file"), 10, 64) // no file has the number 0
	return routes.FilesView{Folder: PathOf(q.Get("folder")), Status: q.Get("status"), Open: q.Get("open"), File: file, Cursor: q.Get("cursor")}
}

// argument is the address of a page without what is the same for all. The functions of the
// fragments get it back as the name and the query.
func argument(id, address string) string {
	if _, query, ok := strings.Cut(address, "?"); ok {
		return url.PathEscape(id) + "?" + query
	}
	return url.PathEscape(id)
}

func fromArgument(argument string) (id string, query url.Values) {
	id, rest, _ := strings.Cut(argument, "?")
	id, _ = url.PathUnescape(id) // what cannot be read does not exist
	query, _ = url.ParseQuery(rest)
	return id, query
}

// Page shows the collection of the address, or of the field "collection", or the first one.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	all, err := h.app.Collections(r.Context())
	if err != nil {
		live.Fail(w, layout.Files, err)
		return
	}
	q := r.URL.Query()
	id := r.PathValue("id")
	if id == "" {
		id = q.Get("collection")
	}
	if id == "" && len(all) > 0 {
		id = all[0].ID
	}
	vm := PageVM{}
	if len(all) > 0 {
		c, ok := find(all, id)
		if !ok {
			live.Fail(w, layout.Files, fault.New(fault.NotFound, "There is no collection %s.", id))
			return
		}
		v := filesView(q)
		folder := v.Folder
		vm.Pick = newCollectionPicker(all, id)
		vm.Folders = live.Fragment(sse.ID(filesFoldersID, argument(id, routes.CollectionFilesWith(id, routes.FilesView{Folder: folder}))))
		vm.List = live.Fragment(sse.ID(filesListID, argument(id, routes.CollectionFilesWith(id, v))))
		vm.One = live.Fragment(sse.ID(filesOneID, number(v.File)))
		vm.Chosen = v.File != 0
		vm.Note = NoteVM{Text: noteOf(c), ChooseURL: chooseURL(c)}
		v.File = 0
		vm.BackURL = routes.CollectionFilesWith(id, v)
	}
	vm.Shell = live.Shell(copy.Files, layout.Files)
	h.render.OK(w, r, Page(vm))
}

func find(all []collection.Collection, id string) (collection.Collection, bool) {
	i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id })
	if i < 0 {
		return collection.Collection{}, false
	}
	return all[i], true
}

// collection returns the collection with its folder that is shown: the one in the address,
// or the only one that it has, or all.
func (h *Handler) collection(ctx context.Context, id, folder string) (c collection.Collection, shown string, err error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return c, "", err
	}
	c, ok := find(all, id)
	if !ok {
		return c, "", fault.New(fault.NotFound, "There is no collection %s.", id)
	}
	if folder == "" && len(c.Folders) == 1 {
		folder = c.Folders[0].Path
	}
	return c, cleaned(folder), nil
}

// cleaned returns a folder without a slash at the end, and "/" for all folders.
func cleaned(folder string) string { return path.Clean("/" + folder) }

// asked is a folder as the application wants it.
func asked(folder string) string {
	if folder == "/" {
		return ""
	}
	return folder
}

func (h *Handler) folders(ctx context.Context, arg string) (templ.Component, error) {
	id, q := fromArgument(arg)
	c, shown, err := h.collection(ctx, id, q.Get("folder"))
	if err != nil {
		return nil, err
	}
	d := foldersData{collection: c, shown: shown}
	for _, f := range c.Folders {
		one, err := h.app.Folder(ctx, id, f.Path)
		if wrong, err := explained(err); err != nil {
			return nil, err
		} else if wrong == "" {
			d.top = append(d.top, one)
		}
	}
	// Items are in the list and not in the tree, which would be as long as the list. So the
	// tree has what is around them.
	d.around = shown
	for {
		inside, err := collect("", atOnce, func(page paging.Request) (paging.Page[collection.Entry], error) {
			return h.app.Files(ctx, id, collection.FolderFilter{Folder: asked(d.around), OnlyFolders: true}, page)
		})
		if wrong, err := explained(err); err != nil {
			return nil, err
		} else if wrong != "" {
			break // the list says it
		}
		d.inside = slices.DeleteFunc(inside.Items, func(e collection.Entry) bool { return e.Folder == nil || e.Folder.ListedFolder.Item != 0 })
		d.more = inside.Next != "" && len(d.inside) > 0
		if len(d.inside) > 0 || d.around == "/" || isTop(c, d.around) {
			break
		}
		d.around = path.Dir(d.around)
	}
	vm := newFolders(d)
	vm.ID = sse.ID(filesFoldersID, arg)
	return Folders(vm), nil
}

func (h *Handler) list(ctx context.Context, arg string) (templ.Component, error) {
	id, q := fromArgument(arg)
	v := filesView(q)
	c, shown, err := h.collection(ctx, id, v.Folder)
	if err != nil {
		return nil, err
	}
	d := listData{collection: c, shown: shown, view: v}
	filter := collection.FolderFilter{Folder: asked(shown), Status: catalog.Filter(v.Status)}
	d.folder, err = h.app.Folder(ctx, id, filter.Folder)
	if err == nil {
		d.page, err = collect(v.Cursor, atOnce, func(page paging.Request) (paging.Page[collection.Entry], error) {
			return h.app.Files(ctx, id, filter, page)
		})
	}
	if err == nil && v.Open != "" {
		filter.Folder = path.Join(shown, v.Open)
		d.open, err = collect("", shownHere, func(page paging.Request) (paging.Page[collection.Entry], error) {
			return h.app.Files(ctx, id, filter, page)
		})
	}
	if d.wrong, err = explained(err); err != nil {
		return nil, err
	}
	// Before the first scan, the catalog has no folder. That is no mistake of the user.
	if d.wrong != "" && v.Cursor == "" && v.Status == "" && (shown == "/" || isTop(c, shown)) {
		d.wrong = ""
	}
	vm := newList(d, h.now())
	vm.ID = sse.ID(filesListID, arg)
	return List(vm), nil
}

func (h *Handler) one(ctx context.Context, arg string) (templ.Component, error) {
	vm := OneVM{Hint: copy.FilesChoose}
	if id, _ := strconv.ParseInt(arg, 10, 64); id != 0 {
		f, err := h.app.File(ctx, id)
		if err != nil {
			return nil, err
		}
		d := oneData{file: f}
		all, err := h.app.Collections(ctx)
		if err != nil {
			return nil, err
		}
		d.collection, _ = find(all, f.Collection)
		d.places = fetch.Get(ctx, &err, h.app.Places)
		d.trips = fetch.Get(ctx, &err, h.app.Trips)
		if err != nil {
			return nil, err
		}
		if f.File.Item != 0 {
			item, err := h.app.Item(ctx, f.File.Item)
			// The next scan can take the item away at any time.
			if wrong, err := explained(err); err != nil {
				return nil, err
			} else if wrong == "" {
				d.item = &item
			}
		}
		vm = newOne(d, h.now())
	}
	vm.ID = sse.ID(filesOneID, arg)
	return One(vm), nil
}

// By tape.

func tapeView(q url.Values) routes.TapeFilesView {
	return routes.TapeFilesView{Folder: PathOf(q.Get("folder")), Order: q.Get("order"), Cursor: q.Get("cursor")}
}

// Tape shows the tape of the address, or of the field "tape", or the first one.
func (h *Handler) Tape(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	all, err := h.app.Tapes(r.Context())
	if err != nil {
		live.Fail(w, layout.Files, err)
		return
	}
	q := r.URL.Query()
	id := r.PathValue("id")
	if id == "" {
		id = q.Get("tape")
	}
	if id == "" && len(all) > 0 {
		id = all[0].ID
	}
	vm := TapePageVM{}
	if id != "" {
		if !slices.ContainsFunc(all, func(t library.Tape) bool { return t.ID == id }) {
			live.Fail(w, layout.Files, fault.New(fault.NotFound, "%s", copy.TapeFilesUnknown(id)))
			return
		}
		vm.Pick = newTapePicker(all, id)
		vm.List = live.Fragment(sse.ID(tapeListID, argument(id, routes.TapeFilesWith(id, tapeView(q)))))
		vm.Panel = live.Fragment(sse.ID(tapePanelID, id))
	}
	vm.Shell = live.Shell(copy.FilesOnTape, layout.Files)
	h.render.OK(w, r, TapePage(vm))
}

func (h *Handler) tape(ctx context.Context, id string) (library.Tape, error) {
	all, err := h.app.Tapes(ctx)
	if err != nil {
		return library.Tape{}, err
	}
	i := slices.IndexFunc(all, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		return library.Tape{}, fault.New(fault.NotFound, "%s", copy.TapeFilesUnknown(id))
	}
	return all[i], nil
}

func (h *Handler) tapeList(ctx context.Context, arg string) (templ.Component, error) {
	id, q := fromArgument(arg)
	v := tapeView(q)
	t, err := h.tape(ctx, id)
	if err != nil {
		return nil, err
	}
	d := tapeListData{tape: t, view: v}
	everything, err := h.app.Folder(ctx, t.Collection, "")
	if _, err := explained(err); err != nil {
		return nil, err
	}
	for _, on := range everything.Tapes {
		if on.Tape.ID == id {
			d.files = on.Files
		}
	}
	if d.collection, d.shown, err = h.collection(ctx, t.Collection, v.Folder); err != nil {
		// A tape stays when its collection is gone.
		if _, err := explained(err); err != nil {
			return nil, err
		}
		d.shown = cleaned(v.Folder)
	}
	d.page, err = collect(v.Cursor, atOnce, func(page paging.Request) (paging.Page[collection.OnTapeEntry], error) {
		return h.app.TapeFiles(ctx, id, asked(d.shown), v.Order != "", page)
	})
	if d.wrong, err = explained(err); err != nil {
		return nil, err
	}
	vm := newTapeList(d)
	vm.ID = sse.ID(tapeListID, arg)
	return TapeList(vm), nil
}

func (h *Handler) tapePanel(ctx context.Context, id string) (templ.Component, error) {
	t, err := h.tape(ctx, id)
	if err != nil {
		return nil, err
	}
	d := panelData{tape: t, cannotRead: h.app.CannotRead(t)}
	all, err := h.app.Collections(ctx)
	if err == nil {
		d.collection, _ = find(all, t.Collection)
		d.places, err = h.app.Places(ctx)
	}
	if err == nil {
		d.trips, err = h.app.Trips(ctx)
	}
	if err == nil {
		d.summary, err = h.app.TapeHasSummary(ctx, t)
	}
	if err == nil {
		d.tapes, err = h.app.Tapes(ctx)
	}
	if err == nil {
		var contents map[string]app.TapeContents
		contents, err = h.app.TapeContents(ctx)
		d.contents = contents[id]
	}
	if err == nil {
		d.due, err = h.app.CopiesNotQueued(ctx)
	}
	if err == nil {
		d.chains, err = h.app.ChainsNotQueued(ctx)
	}
	if err != nil {
		return nil, err
	}
	vm := newTapePanel(d, h.now())
	vm.ID = sse.ID(tapePanelID, id)
	vm.Check.Target = "#" + vm.ID
	return TapePanel(vm), nil
}

// wrongCursor says whether an error is about the place in a list where a page begins.
func wrongCursor(err error) bool {
	var f *fault.Error
	return errors.As(err, &f) && f.Code == fault.BadRequest && f.Details["field"] == "cursor"
}
