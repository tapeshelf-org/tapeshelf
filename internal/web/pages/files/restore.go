package files

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// RestoreApp does the restore. The page shows files and what a restore needs without it.
type RestoreApp interface {
	PlanRestore(ctx context.Context, restore app.Restore) (app.RestorePlan, error)
	QueueJob(ctx context.Context, spec job.Spec) (*job.Job, error)
}

const (
	restoreID = "restore-form"

	maxAddress = 6000 // see routes.MaxSelected
	// maxRounds is how often the page goes on looking by itself before it asks.
	maxRounds = 20
	// itemsOfHits is how many items a page of hits offers as a whole.
	itemsOfHits = 5
)

// The fields of the form, besides those of routes.RestoreView.
const (
	fieldCursor  = "cursor"   // where the page of the list begins
	fieldOf      = "of"       // the list to which the cursor belongs
	fieldWas     = "was"      // the collection to which the folder belongs
	fieldNext    = "next"     // the button for the next page, with its cursor
	fieldFirst   = "first"    // the button for the first page
	fieldOpen    = "open"     // the button of a folder
	fieldAll     = "all"      // the button that selects what the page shows
	fieldClear   = "clear"    // the button that selects nothing
	fieldAnytape = "anywhere" // the button that looks on all tapes
	fieldRound   = "round"    // how often the page has gone on by itself
	fieldStop    = "stop"     // the button that stops that
	fieldOther   = "other"    // the folder for the choice otherFolder

	otherFolder = "other"
)

// RestoreHandler is the page Find and restore. It is one form, and everything in it is in
// the address: what it looks for, what is selected and where that goes. Each change asks for
// the form again, so the server adds up the selection.
type RestoreHandler struct {
	render render.Renderer
	live   *sse.Live
	files  App
	app    RestoreApp // nil if the application cannot restore
	now    func() time.Time
}

// NewRestore returns the page. restore may be nil.
func NewRestore(rd render.Renderer, live *sse.Live, a App, restore RestoreApp, now func() time.Time) *RestoreHandler {
	return &RestoreHandler{render: rd, live: live, files: a, app: restore, now: now}
}

// request is what the address of the page says.
type request struct {
	routes.RestoreView
	cursor string
	all    bool
	round  int
	stop   bool
	other  string
	moves  bool // to another list, so that the button Back has something to go back to
}

// listKey names the list that a cursor is for.
func (r request) listKey() string {
	h := fnv.New32a()
	fmt.Fprintf(h, "%q %q %q %q %q", r.Text, r.Collection, r.Include, r.Path, r.Tape)
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}

func readRequest(q url.Values) request {
	r := request{RestoreView: routes.RestoreView{
		Text: strings.TrimSpace(q.Get("q")), Collection: q.Get("collection"), Include: q.Get("include"), Path: q.Get("path"), Tape: q.Get("tape"),
		AsOf: q.Get("as_of"), To: q.Get("to"), Files: q["file"], Items: q["item"], Folders: q["folder"],
	}, other: strings.TrimSpace(q.Get(fieldOther))}
	if r.Path != "" {
		r.Path = asked(cleaned(r.Path))
	}
	if q.Has(fieldWas) {
		if q.Get(fieldWas) != r.Collection {
			r.Path, r.Tape = "", "" // they belong to the other one
		}
	} else if r.AsOf != "" && r.Path != "" && r.Collection != "" {
		// A link from the snapshots, which have chosen the folder.
		r.Folders = append(r.Folders, selectFolder(r.Collection, r.Path))
	}
	if q.Has(fieldOpen) {
		r.Path, r.moves = asked(cleaned(q.Get(fieldOpen))), true
	}
	if q.Has(fieldAnytape) {
		r.Tape, r.moves = "", true
	}
	// Somebody has typed another word since then, so the list begins anew.
	if of := q.Get(fieldOf); of == "" || of == r.listKey() {
		r.cursor = q.Get(fieldCursor)
		if q.Has(fieldNext) {
			r.cursor, r.moves = q.Get(fieldNext), q.Get(fieldRound) == ""
		}
	}
	if q.Has(fieldFirst) {
		r.cursor, r.moves = "", true
	}
	if q.Has(fieldClear) {
		r.Files, r.Items, r.Folders = nil, nil, nil
	}
	r.all, r.stop = q.Has(fieldAll), q.Has(fieldStop)
	r.round, _ = strconv.Atoi(q.Get(fieldRound))
	for i, value := range r.Folders {
		id, folder := selectedFolder(value)
		r.Folders[i] = selectFolder(id, cleaned(folder))
	}
	r.unique()
	return r
}

// unique drops what is selected twice.
func (r *request) unique() {
	for _, list := range []*[]string{&r.Files, &r.Items, &r.Folders} {
		var once []string
		for _, value := range *list {
			if !slices.Contains(once, value) {
				once = append(once, value)
			}
		}
		*list = once
	}
}

// selectFolder is a folder of a collection in a routes.RestoreView. It is also the value of a
// checkbox, and a browser replaces bytes there that are not UTF-8. So such a path is
// encoded, which the character after the collection says.
func selectFolder(collection, path string) string {
	if utf8.ValidString(path) {
		return collection + ":" + path
	}
	return collection + "%" + url.QueryEscape(path)
}

// selectedFolder is the opposite of selectFolder.
func selectedFolder(value string) (collection, path string) {
	i := strings.IndexAny(value, ":%")
	if i < 0 {
		return value, ""
	}
	collection, path = value[:i], value[i+1:]
	if value[i] == '%' {
		path, _ = url.QueryUnescape(path) // what cannot be read is no folder
	}
	return collection, path
}

func (r request) selected() int { return len(r.Files) + len(r.Items) + len(r.Folders) }

// tooMany says whether the selection has more than an address can hold.
func (r request) tooMany() bool {
	return r.selected() > routes.MaxSelected || len(routes.RestoreWith(r.RestoreView)) > maxAddress
}

func fileOf(value string) (f collection.SelectedFile) {
	id, version, _ := strings.Cut(value, ":")
	f.ID, _ = strconv.ParseInt(id, 10, 64) // no file has the number 0
	f.Version, _ = strconv.ParseInt(version, 10, 64)
	return f
}

func (r request) selection() (s collection.Selection) {
	for _, one := range r.Files {
		s.Files = append(s.Files, fileOf(one))
	}
	for _, one := range r.Items {
		id, _ := strconv.ParseInt(one, 10, 64)
		s.Items = append(s.Items, id)
	}
	for _, one := range r.Folders {
		id, folder := selectedFolder(one)
		s.Folders = append(s.Folders, collection.SelectedFolder{Collection: id, Path: folder})
	}
	return s
}

// job is the body of POST /jobs.
func (r request) job() app.Restore {
	s := r.selection()
	result := app.Restore{Files: []app.RestoreFile{}, Items: s.Items, Folders: []app.RestoreFolder{}, To: r.To, OnConflict: "rename"}
	for _, f := range s.Files {
		result.Files = append(result.Files, app.RestoreFile(f))
	}
	for _, f := range s.Folders {
		result.Folders = append(result.Folders, app.RestoreFolder(f))
	}
	if result.Items == nil {
		result.Items = []int64{}
	}
	if at, err := time.Parse(time.RFC3339, r.AsOf); err == nil {
		result.AsOf = &at
	}
	if r.To == otherFolder {
		result.To = r.other
	}
	return result
}

// Page answers with the whole page, and a request of the form only with the form.
func (h *RestoreHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	w.Header().Set("Vary", "HX-Request")
	w.Header().Set("Cache-Control", "no-store")
	ask := readRequest(r.URL.Query())
	partly := r.Header.Get("HX-Request") == "true"
	if partly && ask.moves {
		w.Header().Set("HX-Push-Url", "true")
	}
	d, err := h.load(r.Context(), ask)
	if err != nil && partly {
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			d.wrong = message
			return RestoreForm(newRestore(d, h.now()))
		})
		return
	}
	if err != nil {
		live.Fail(w, layout.Files, err)
		return
	}
	form := RestoreForm(newRestore(d, h.now()))
	if partly {
		h.render.OK(w, r, form)
		return
	}
	h.render.OK(w, r, RestorePage(RestorePageVM{Form: form, Shell: live.Shell(copy.Restore, layout.Files)}))
}

// Queue adds the job and leads to it.
func (h *RestoreHandler) Queue(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	params, err := json.Marshal(readRequest(r.PostForm).job())
	if err == nil {
		_, err = h.app.QueueJob(r.Context(), job.Spec{Kind: "restore", Params: params})
	}
	if err != nil {
		h.render.FailAction(w, r, restoreID, err)
		return
	}
	w.Header().Set("HX-Redirect", routes.Jobs())
}

// hit is a line of the list. The others are nil.
type hit struct {
	file   *collection.File
	folder *collection.FolderEntry
	item   *collection.Item
}

type restoreData struct {
	ask         request
	collections []collection.Collection
	places      []library.Place
	trips       []library.Trip
	searches    bool // and does not show a folder
	browses     bool
	hits        []hit
	next        string
	wrong       string
	tooMany     bool
	selected    collection.Selected
	canRestore  bool
	plan        app.RestorePlan
}

func (h *RestoreHandler) load(ctx context.Context, ask request) (d restoreData, err error) {
	d = restoreData{ask: ask, canRestore: h.app != nil}
	if d.collections, err = h.files.Collections(ctx); err != nil {
		return d, err
	}
	if d.places, err = h.files.Places(ctx); err != nil {
		return d, err
	}
	if d.trips, err = h.files.Trips(ctx); err != nil {
		return d, err
	}
	err = h.find(ctx, &d)
	if d.wrong, err = explained(err); err != nil {
		return d, err
	}
	if ask.all {
		for _, one := range d.hits {
			if name, value := valueOf(one, d.ask.Collection, d.home()); value != "" {
				d.ask.add(name, value)
			}
		}
		d.ask.unique()
	}
	if d.tooMany = d.ask.tooMany(); d.tooMany {
		return d, nil // nothing is added up, and nothing dropped
	}
	if d.ask.selected() > 0 {
		if d.selected, err = h.files.Selected(ctx, d.ask.selection()); err != nil {
			return d, err
		}
	}
	if d.canRestore {
		d.plan, err = h.app.PlanRestore(ctx, d.ask.job())
	}
	return d, err
}

func (r *request) add(name, value string) {
	switch name {
	case "file":
		r.Files = append(r.Files, value)
	case "item":
		r.Items = append(r.Items, value)
	case "folder":
		r.Folders = append(r.Folders, value)
	}
}

func (d restoreData) home() string {
	for _, p := range d.places {
		if p.HasDrive {
			return p.ID
		}
	}
	return ""
}

// valueOf returns the name and the value of the checkbox for a hit. The value is empty if
// nothing of it can be restored. of is the collection of a folder.
func valueOf(one hit, of, home string) (name, value string) {
	switch {
	case one.file != nil:
		for _, v := range slices.Backward(one.file.Versions) {
			if v.Restorable() {
				return "file", selectFile(*one.file, v.N)
			}
		}
	case one.item != nil:
		if one.item.Select(home).Files > 0 {
			return "item", number(one.item.ID)
		}
	case one.folder != nil:
		if one.folder.Select(of, home).Files > 0 {
			return "folder", selectFolder(of, one.folder.Path)
		}
	}
	return "", ""
}

// find fills in the list.
func (h *RestoreHandler) find(ctx context.Context, d *restoreData) error {
	ask := d.ask
	var err error
	switch {
	case ask.Text != "":
		d.searches = true
		search := collection.Search{Text: ask.Text, Collection: ask.Collection, Gone: ask.Include == "", Folder: ask.Path, Tape: ask.Tape}
		var found paging.Page[collection.File]
		found, err = fromCursor(&d.ask, func(page paging.Request) (paging.Page[collection.File], error) {
			return h.files.Search(ctx, search, page)
		})
		d.next = found.Next
		for i := range found.Items {
			d.hits = append(d.hits, hit{file: &found.Items[i]})
		}
		if err == nil {
			err = h.wholeItems(ctx, d, found.Items)
		}
	case ask.Tape != "":
		d.browses = true
		if d.ask.Collection == "" {
			all, err := h.files.Tapes(ctx)
			if err != nil {
				return err
			}
			for _, t := range all {
				if t.ID == ask.Tape {
					d.ask.Collection = t.Collection
				}
			}
		}
		d.ask.Path = cmp.Or(ask.Path, d.onlyFolder())
		var found paging.Page[collection.OnTapeEntry]
		found, err = fromCursor(&d.ask, func(page paging.Request) (paging.Page[collection.OnTapeEntry], error) {
			return h.files.TapeFiles(ctx, ask.Tape, d.ask.Path, false, page)
		})
		d.next = found.Next
		for _, e := range found.Items {
			d.hits = append(d.hits, hit{file: e.File, folder: e.Folder})
		}
	case ask.Collection != "":
		d.browses = true
		d.ask.Path = cmp.Or(ask.Path, d.onlyFolder())
		var found paging.Page[collection.Entry]
		found, err = fromCursor(&d.ask, func(page paging.Request) (paging.Page[collection.Entry], error) {
			return h.files.Files(ctx, ask.Collection, collection.FolderFilter{Folder: d.ask.Path}, page)
		})
		d.next = found.Next
		for _, e := range found.Items {
			d.hits = append(d.hits, hit{file: e.File, folder: e.Folder})
		}
	}
	return err
}

// onlyFolder is where going through a collection begins.
func (d restoreData) onlyFolder() string {
	if c, ok := find(d.collections, d.ask.Collection); ok && len(c.Folders) == 1 {
		return c.Folders[0].Path
	}
	return ""
}

// fromCursor is collect from the cursor of the request. If that does not belong to the
// list, for example because the address was changed, it begins anew.
func fromCursor[T any](ask *request, page func(paging.Request) (paging.Page[T], error)) (paging.Page[T], error) {
	found, err := collect(ask.cursor, atOnce, page)
	if wrongCursor(err) && ask.cursor != "" {
		ask.cursor = ""
		return collect("", atOnce, page)
	}
	return found, err
}

// wholeItems adds the items to which the first hits belong.
func (h *RestoreHandler) wholeItems(ctx context.Context, d *restoreData, hits []collection.File) error {
	var seen []int64
	for _, f := range hits {
		if f.File.Item == 0 || slices.Contains(seen, f.File.Item) {
			continue
		}
		if seen = append(seen, f.File.Item); len(seen) > itemsOfHits {
			break
		}
		item, err := h.files.Item(ctx, f.File.Item)
		if wrong, err := explained(err); err != nil {
			return err
		} else if wrong == "" && item.Path != f.Path {
			d.hits = append(d.hits, hit{item: &item})
		}
	}
	return nil
}

// baseName is the last part of a path.
func baseName(p string) string { return shown(path.Base(p)) }
