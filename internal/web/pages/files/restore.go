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
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// PlanApp is what the plan of a restore needs.
type PlanApp interface {
	Places(ctx context.Context) ([]library.Place, error)
	Trips(ctx context.Context) ([]library.Trip, error)
	DryRunJob(ctx context.Context, kind string, params json.RawMessage) (*restoring.Plan, error)
}

// RestoreApp is what the page Find and restore needs.
type RestoreApp interface {
	App
	PlanApp
	AtPath(ctx context.Context, path string) (collection.SelectedEntry, error)
	RestoreFolders() app.RestoreFolders
	Thumbnails(ctx context.Context, files []int64) (map[int64]app.Thumbnail, error)
	SnapshotList(ctx context.Context, id string) ([]catalog.Snapshot, error)
	PastFiles(ctx context.Context, id string, filter collection.PastFilter, page paging.Request) (collection.PastPage, error)
	SelectedPast(ctx context.Context, selection collection.Selection) (collection.Selected, error)
	SummaryThings(ctx context.Context, search collection.Search, open string, most int) (collection.SummaryThings, error)
	QueueJob(ctx context.Context, spec job.Spec) (*job.Job, error)
}

const (
	restoreID = "restore-form"
	// The places for what is wrong with a field when somebody presses the button. Its fault has
	// the name of the field; see refuse.
	filesErrorID = "restore-files-error"
	toErrorID    = "restore-to-error"

	maxAddress = 6000 // see routes.MaxSelected
	// maxRounds is how often the page goes on looking by itself before it asks.
	maxRounds = 20
	// thingsOfHits is how many things the summaries show. The rest is behind a link.
	thingsOfHits = 6
	// filesWait is how long they wait for files. A search in some millions can take two seconds.
	filesWait = 300 * time.Millisecond
	// itemsOfHits is how many items a page of hits offers as a whole.
	itemsOfHits = 5
)

// The fields of the form, besides those of routes.RestoreView.
const (
	fieldCursor  = "cursor"              // where the page of the list begins
	fieldOf      = "of"                  // the list to which the cursor belongs
	fieldWas     = "was"                 // the collection to which the folder belongs
	fieldThen    = "then"                // the time to which the selection belongs
	fieldNext    = "next"                // the button for the next page, with its cursor
	fieldFirst   = "first"               // the button for the first page
	fieldOpen    = "open"                // the button of a folder
	fieldAll     = "all"                 // the button that selects what the page shows
	fieldClear   = "clear"               // the button that selects nothing
	fieldAnytape = "anywhere"            // the button that looks on all tapes
	fieldRound   = "round"               // how often the page has gone on by itself
	fieldStop    = "stop"                // the button that stops that
	fieldLatest  = "latest"              // the button that goes back from a snapshot to now
	fieldShow    = "show"                // the button that opens the versions of a thing, or closes them
	fieldBoth    = "both"                // the button that selects all versions that are open
	fieldDamaged = "allow_damaged_tapes" // the button that also reads damaged tapes

	otherFolder = "other" // of RestoreView.To
)

// RestoreHandler is the page Find and restore. It is one form, and everything in it is in
// the address: what it looks for, what is selected and where that goes. Each change asks for
// the form again, so the server adds up the selection.
//
// What a restore would need is a part of its own with its own address, because it asks the
// drives and the disks. The form leaves it alone as long as neither the selection nor the
// folder changes, so typing a search never asks again.
type RestoreHandler struct {
	render render.Renderer
	live   *sse.Live
	app    RestoreApp
	now    func() time.Time
}

// NewRestore returns the page.
func NewRestore(rd render.Renderer, live *sse.Live, a RestoreApp, now func() time.Time) *RestoreHandler {
	return &RestoreHandler{render: rd, live: live, app: a, now: now}
}

// request is what the address of the page says.
type request struct {
	routes.RestoreView
	picked []int64 // the files in Picked, the lowest number first
	at     string  // the path of routes.RestorePath
	cursor string
	all    bool
	both   bool
	round  int
	stop   bool
	moves  bool // to another list, so that the button Back has something to go back to
	opens  bool // the page, so nothing was chosen in the form yet
	turns  bool // to another snapshot, or from one to now
	drops  bool // what was selected, because it belonged to another time
}

// deselect forgets everything that is selected.
func (r *request) deselect() {
	r.Files, r.Items, r.Folders, r.Photos = nil, nil, nil, nil
	r.pick(nil)
}

// listKey names the list that a cursor is for.
func (r request) listKey() string {
	h := fnv.New32a()
	fmt.Fprintf(h, "%q %q %q %q %q", r.Text, r.Collection, r.Include, r.Path, r.Tape)
	if r.AsOf != "" {
		fmt.Fprintf(h, "%q %q", r.AsOf, r.Only)
	}
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}

func readRequest(q url.Values) request {
	r := request{RestoreView: routes.RestoreView{
		Text: strings.TrimSpace(q.Get("q")), Collection: q.Get("collection"), Include: q.Get("include"), Path: PathOf(q.Get("path")), Tape: q.Get("tape"),
		AsOf: q.Get("as_of"), Only: q.Get("only"), To: strings.TrimSuffix(q.Get("to"), "/"), Other: strings.TrimSpace(q.Get("other")), Files: q["file"], Items: q["item"], Folders: q["folder"], Photos: q["photos"], Versions: q.Get("versions"),
	}, at: q.Get("select")}
	if r.Path != "" {
		r.Path = asked(cleaned(r.Path))
	}
	if r.opens = !q.Has(fieldWas); !r.opens && q.Get(fieldWas) != r.Collection {
		r.Path, r.Tape, r.AsOf, r.Only = "", "", "", "" // they belong to the other one
	}
	if q.Has(fieldLatest) {
		r.AsOf, r.moves = "", true
	}
	if r.AsOf == "" {
		r.Only = ""
	}
	// Nobody should get back another state than the one in which they have selected something.
	r.turns = !r.opens && q.Get(fieldThen) != r.AsOf
	if q.Has(fieldOpen) {
		r.Path, r.moves = asked(cleaned(PathOf(q.Get(fieldOpen)))), true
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
		r.deselect()
	} else {
		r.pick(readPicked(q.Get("picked")))
	}
	if r.turns && r.selected() > 0 {
		r.deselect()
		r.drops = true
	}
	if q.Has(fieldShow) {
		r.Versions = q.Get(fieldShow)
	}
	r.all, r.both, r.stop = q.Has(fieldAll), q.Has(fieldBoth), q.Has(fieldStop)
	r.round, _ = strconv.Atoi(q.Get(fieldRound))
	for i, value := range r.Folders {
		one := selectedFolder(value)
		one.Path = cleaned(one.Path)
		r.Folders[i] = folderValue(one)
	}
	for i, value := range r.Photos {
		r.Photos[i] = photosField(selectedPhotos(value))
	}
	r.unique()
	return r
}

// pick sets the files that are in one field.
func (r *request) pick(files []int64) { r.picked, r.Picked = files, writePicked(files) }

// unique drops what is selected twice.
func (r *request) unique() {
	for _, list := range []*[]string{&r.Files, &r.Items, &r.Folders, &r.Photos} {
		var once []string
		for _, value := range *list {
			if !slices.Contains(once, value) {
				once = append(once, value)
			}
		}
		*list = once
	}
}

// FieldPath is a path as the value of a field. A browser changes bytes there that are not
// UTF-8, and line breaks. So such a path is encoded, and begins with "%" and not with "/".
func FieldPath(path string) string {
	if utf8.ValidString(path) && !strings.ContainsFunc(path, unicode.IsControl) {
		return path
	}
	return "%" + url.QueryEscape(path)
}

// PathOf is the opposite of FieldPath. It takes a path from an address as it is.
func PathOf(value string) string {
	if encoded, ok := strings.CutPrefix(value, "%"); ok {
		value, _ = url.QueryUnescape(encoded) // what cannot be read is no folder
	}
	return value
}

// selectFolder is a folder of a collection in a routes.RestoreView, which is also the value of
// a checkbox: "retro-games:/storage/games", or "retro-games%..." if the path is encoded.
func selectFolder(collection, path string) string {
	if value := FieldPath(path); strings.HasPrefix(value, "%") {
		return collection + value
	}
	return collection + ":" + path
}

// folderValue is selectFolder also for a part of a snapshot: "projects-docs.deleted:/storage/docs".
func folderValue(f collection.SelectedFolder) string {
	if f.Only != catalog.AllOfSnapshot {
		f.Collection += "." + string(f.Only)
	}
	return selectFolder(f.Collection, f.Path)
}

// selectedFolder is the opposite of folderValue.
func selectedFolder(value string) (f collection.SelectedFolder) {
	f.Collection = value
	if i := strings.IndexAny(value, ":%"); i >= 0 {
		f.Collection, f.Path = value[:i], PathOf(value[i:])
		if value[i] == ':' {
			f.Path = value[i+1:]
		}
	}
	id, only, _ := strings.Cut(f.Collection, ".") // no id has a dot
	f.Collection, f.Only = id, catalog.Only(only)
	return f
}

func (r request) selected() int {
	return len(r.Files) + len(r.Items) + len(r.Folders) + len(r.Photos) + min(1, len(r.picked))
}

// tooMany says whether the selection has more than an address can hold.
func (r request) tooMany() bool {
	return r.selected() > routes.MaxSelected || len(r.picked) > maxPicked || len(routes.RestoreWith(r.RestoreView)) > maxAddress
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
	for _, id := range r.picked {
		if !slices.ContainsFunc(s.Files[:len(r.Files)], func(f collection.SelectedFile) bool { return f.ID == id }) {
			s.Files = append(s.Files, collection.SelectedFile{ID: id})
		}
	}
	for _, one := range r.Items {
		id, _ := strconv.ParseInt(one, 10, 64)
		s.Items = append(s.Items, id)
	}
	for _, one := range r.Folders {
		s.Folders = append(s.Folders, selectedFolder(one))
	}
	for _, one := range r.Photos {
		s.Photos = append(s.Photos, selectedPhotos(one))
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
	for _, p := range s.Photos {
		result.Photos = append(result.Photos, app.RestorePhotos(p))
	}
	if result.Items == nil {
		result.Items = []int64{}
	}
	if at, err := time.Parse(time.RFC3339, r.AsOf); err == nil {
		result.AsOf = &at
	}
	if r.To == otherFolder {
		result.To = r.Other
	}
	return result
}

// chooses makes the folder one of the three choices of the form, also if a link says it in
// another way. The own one is "", so that it is the folder of the day when somebody presses the
// button.
func (r *request) chooses(f app.RestoreFolders) {
	switch r.To {
	case "", f.Own, path.Dir(f.Own): // which has a folder for each day
		r.To = ""
	case f.Original, otherFolder:
	default:
		r.To, r.Other = otherFolder, r.To
	}
}

// plan is the address of what a restore of the selection would need.
func (r request) plan() string {
	v := r.RestoreView
	if v.To != otherFolder {
		v.Other = "" // it only waits in its field
	}
	return routes.RestorePlan(v)
}

// planID is another one for each selection and folder, so that the page loads the plan again
// for another one, and keeps it otherwise.
func (r request) planID() string { return "restore-plan-" + hashOf(r.plan()) }

// noFolder says whether somebody still has to type the folder.
func (r request) noFolder() bool { return r.To == otherFolder && r.Other == "" }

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

// Plan answers with what a restore of the selection would need. What speaks against it is an
// answer like any other, and stands below the choice of the folder.
func (h *RestoreHandler) Plan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ask := readRequest(r.URL.Query())
	d, err := plan(r.Context(), h.app, ask)
	if err == nil && d.plan == nil {
		var selected collection.Selected
		selected, err = h.app.Selected(r.Context(), ask.selection())
		if d.selected = selected.Tapes; selected.Files == 0 {
			d.selected = selected.Rest.Tapes
		}
	}
	if err != nil {
		h.render.FailLoad(w, r, ask.planID(), err)
		return
	}
	h.render.OK(w, r, RestorePlan(newPlan(d, h.now())))
}

type planData struct {
	ask      request
	places   []library.Place
	trips    []library.Trip
	plan     *restoring.Plan // nil if the restore is refused
	refused  string
	selected []collection.OnTapes // the tapes, if it is refused
	// damaged means that only tapes marked as damaged have what is selected, and that plan reads these.
	damaged bool
}

// plan asks for the dry run. A restore that is refused has the reason, but not yet its tapes.
func plan(ctx context.Context, a PlanApp, ask request) (d planData, err error) {
	d.ask = ask
	d.places = fetch.Get(ctx, &err, a.Places)
	d.trips = fetch.Get(ctx, &err, a.Trips)
	if err != nil {
		return d, err
	}
	restore := ask.job()
	params, err := json.Marshal(restore)
	if err != nil {
		return d, err
	}
	d.plan, err = a.DryRunJob(ctx, restoring.Name, params)
	if err != nil && len(damagedOf(app.Explain(err))) > 0 {
		// Nothing can be restored without the question, so the plan is about the answer to it.
		restore.AllowDamagedTapes, d.damaged = true, true
		if params, err = json.Marshal(restore); err != nil {
			return d, err
		}
		d.plan, err = a.DryRunJob(ctx, restoring.Name, params)
	}
	if err == nil {
		return d, nil
	}
	f := app.Explain(err)
	if f.Code == fault.Internal {
		return d, err
	}
	d.refused = refusal(f, ask.job().To)
	return d, nil
}

// damagedOf returns the tapes marked as damaged that alone have what is selected, if that is the fault.
func damagedOf(f *fault.Error) []string {
	tapes, _ := f.Details["tapes"].([]string)
	return tapes
}

// refusal is the message of a fault. The folder or "The date" takes the place of the name of
// its field.
func refusal(f *fault.Error, folder string) string {
	if tapes := damagedOf(f); len(tapes) > 0 {
		return copy.RestoreDamagedNow(copy.And(tapes...), len(tapes) == 1)
	}
	if reason, ok := strings.CutPrefix(f.Message, "as_of "); ok && f.Details["field"] == "as_of" {
		return copy.RestoreDate + " " + reason
	}
	if reason, ok := strings.CutPrefix(f.Message, "to "); ok && f.Details["field"] == "to" {
		return format.Path(folder) + " " + reason
	}
	return f.Message
}

// Queue adds the job and leads to it.
func (h *RestoreHandler) Queue(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	ask := readRequest(r.PostForm)
	if ask.noFolder() {
		h.refuse(w, r, ask, fault.Invalid("to", copy.RestoreOtherMissing))
		return
	}
	if ask.drops {
		f := fault.New(fault.BadRequest, copy.RestoreDropped)
		f.Details = map[string]any{"field": "files"}
		h.refuse(w, r, ask, f)
		return
	}
	restore := ask.job()
	restore.AllowDamagedTapes = r.PostForm.Get(fieldDamaged) != ""
	params, err := json.Marshal(restore)
	if err == nil {
		_, err = h.app.QueueJob(r.Context(), job.Spec{Kind: restoring.Name, Params: params})
	}
	if err != nil {
		h.refuse(w, r, ask, err)
		return
	}
	w.Header().Set("HX-Redirect", routes.Jobs())
}

// refuse answers with an error next to the field that it names, or above the form. The button of
// another page, such as Snapshots, has one place for all errors.
func (h *RestoreHandler) refuse(w http.ResponseWriter, r *http.Request, ask request, err error) {
	if _, target, ok := strings.Cut(r.Header.Get("HX-Target"), "#"); ok && target != restoreID {
		shown := *app.Explain(err)
		shown.Message = refusal(&shown, ask.job().To)
		h.render.FailAction(w, r, target, &shown)
		return
	}
	f := app.Explain(err)
	place := ""
	switch f.Details["field"] {
	case "to":
		place = toErrorID
	case "files", "as_of":
		place = filesErrorID
	default:
		shown := *f
		shown.Message = refusal(f, ask.job().To)
		h.render.FailAction(w, r, restoreID, &shown)
		return
	}
	message := refusal(f, ask.job().To)
	if ask.noFolder() {
		message = copy.RestoreOtherMissing
	}
	h.render.FailField(w, r, place, err, fieldError(place, message))
}

// hit is a line of the list. The others are nil.
type hit struct {
	file   *collection.File
	folder *collection.FolderEntry
	item   *collection.Item
	past   *collection.PastEntry // of a snapshot
}

// pictures has the small pictures of files that are photos, by their ids.
type pictures map[int64]app.Thumbnail

func (p pictures) of(f *collection.File) string {
	if one, ok := p[f.ID]; ok {
		return routes.Preview(f.ID, one.Pixels, one.Tag)
	}
	return ""
}

type restoreData struct {
	ask         request
	collections []collection.Collection
	places      []library.Place
	trips       []library.Trip
	note        string // about the path of the address
	searches    bool   // and does not show a folder
	browses     bool
	hits        []hit
	next        string
	wrong       string
	tooMany     bool
	notAll      bool // what the page shows was not added, because it would be too much
	selected    collection.Selected
	folders     app.RestoreFolders
	pictures    pictures
	past        pastData
	strip       strip
}

func (h *RestoreHandler) load(ctx context.Context, ask request) (d restoreData, err error) {
	folders := h.app.RestoreFolders()
	ask.chooses(folders)
	d = restoreData{ask: ask, folders: folders}
	d.collections = fetch.Get(ctx, &err, h.app.Collections)
	d.places = fetch.Get(ctx, &err, h.app.Places)
	d.trips = fetch.Get(ctx, &err, h.app.Trips)
	if err != nil {
		return d, err
	}
	if ask.at != "" {
		if err = h.selectPath(ctx, &d); err != nil {
			return d, err
		}
	}
	if err = h.findSnapshot(ctx, &d); err != nil {
		return d, err
	}
	if d.past.is() {
		err = h.findPast(ctx, &d) // a collection of snapshots has no summary
	} else {
		err = h.findNow(ctx, &d)
	}
	if d.wrong, err = explained(err); err != nil {
		return d, err
	}
	if ask.all && d.past.is() && !d.searches {
		d.ask.add("folder", d.past.valueOf(d.past.page.Here.Path))
		d.ask.unique()
	} else if ask.all || ask.both {
		before := d.ask
		before.Files, before.Items, before.Folders = slices.Clone(before.Files), slices.Clone(before.Items), slices.Clone(before.Folders)
		if ask.both {
			for _, box := range d.strip.versions {
				d.ask.add(box.name, box.value)
			}
		}
		for _, one := range d.hits {
			name, value := d.valueOf(one)
			if ask.all && value != "" && d.above(one, name, value) == (inStrip{}) {
				d.ask.add(name, value)
			}
		}
		d.ask.unique()
		// The address would become too long for a proxy, and then nothing works any more.
		if d.ask.tooMany() && !before.tooMany() {
			d.ask, d.notAll = before, true
		}
	}
	if d.tooMany = d.ask.tooMany(); d.tooMany {
		return d, nil // nothing is added up, and nothing dropped
	}
	if d.ask.selected() > 0 {
		selection, selected := d.ask.selection(), h.app.Selected
		if d.past.is() {
			selection.Snapshot, selected = d.past.at.ID, h.app.SelectedPast
		}
		if d.selected, err = selected(ctx, selection); err != nil {
			return d, err
		}
		d.ask.keep(d.selected.Entries)
	}
	var files []int64
	for _, one := range d.hits {
		if one.file != nil {
			files = append(files, one.file.ID)
		}
	}
	for _, one := range d.ask.Files {
		files = append(files, fileOf(one).ID)
	}
	d.pictures, err = h.app.Thumbnails(ctx, files)
	return d, err
}

// findNow fills in the hits in the summaries and the list.
func (h *RestoreHandler) findNow(ctx context.Context, d *restoreData) (err error) {
	began := h.now()
	if d.ask.Text != "" {
		// What is wrong with the search, the files say too.
		d.strip, err = h.strip(ctx, *d)
		if _, err = explained(err); err != nil {
			return err
		}
	}
	// The hits in the summaries do not wait for a search in many files. It goes on after them.
	return h.find(ctx, d, func() bool {
		return len(d.strip.Things) > 0 && d.ask.round == 0 && d.ask.cursor == "" && h.now().Sub(began) > filesWait
	})
}

// selectPath selects the file or the folder of routes.RestorePath, and shows the folder around
// it or what is in it. For a path that the catalog does not have, or that cannot be restored,
// it looks for the last part of it.
func (h *RestoreHandler) selectPath(ctx context.Context, d *restoreData) error {
	name := d.ask.at
	entry, err := h.app.AtPath(ctx, name)
	if unknown, err := explained(err); err != nil {
		return err
	} else if unknown != "" {
		d.note = copy.RestorePathUnknown(format.Path(name))
		if d.ask.Text == "" {
			d.ask.Text = searchFor(name)
		}
		return nil
	}
	one := hit{file: entry.File, folder: entry.Folder}
	d.ask.Collection, d.ask.Path = entry.Collection, entry.Path
	if one.file != nil {
		d.ask.Path = path.Dir(entry.Path)
	}
	field, value := valueOf(one, entry.Collection, d.home())
	if value != "" {
		d.ask.add(field, value)
		d.ask.unique()
		return nil
	}
	var why string
	if one.file != nil {
		why = fileNote(*one.file, one.file.N, false, h.now())
		d.ask.Text, d.ask.Collection, d.ask.Path = searchFor(name), "", "" // a copy of it can be anywhere
	} else {
		why = cannot(one.folder.Totals, one.folder.Tapes)
	}
	d.note = copy.RestorePathCannot(format.Path(entry.Path), why)
	return nil
}

// searchFor returns the last part of a path as the text of a search.
func searchFor(name string) string {
	words := strings.FieldsFunc(strings.ToValidUTF8(path.Base(path.Clean("/"+name)), " "), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' })
	text := []rune(strings.Join(words, " "))
	return string(text[:min(len(text), catalog.MaxSearch)])
}

// keep drops what the catalog does not have any more.
func (r *request) keep(known []collection.SelectedEntry) {
	values := map[string]bool{}
	for _, e := range known {
		for _, value := range valuesOf(e) {
			values[value] = true
		}
	}
	for name, list := range map[string]*[]string{"file": &r.Files, "item": &r.Items, "folder": &r.Folders, "photos": &r.Photos} {
		*list = slices.DeleteFunc(slices.Clone(*list), func(value string) bool { return !values[name+"="+value] })
	}
	if len(r.picked) > 0 {
		there := map[int64]bool{}
		for _, e := range known {
			if e.File != nil {
				there[e.File.ID] = true
			}
		}
		r.pick(slices.DeleteFunc(slices.Clone(r.picked), func(id int64) bool { return !there[id] }))
	}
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

func (d restoreData) valueOf(one hit) (name, value string) {
	if one.past != nil {
		return d.past.checkbox(*one.past)
	}
	return valueOf(one, d.ask.Collection, d.home())
}

// valueOf returns the name and the value of the checkbox for a hit. The value is empty if
// nothing of it can be restored. of is the collection of a folder.
func valueOf(one hit, of, home string) (name, value string) {
	switch {
	case one.file != nil:
		if n := one.file.Newest(); n > 0 {
			return "file", selectFile(*one.file, n)
		}
	case one.item != nil:
		if some(one.item.Select(home)) {
			return "item", number(one.item.ID)
		}
	case one.folder != nil:
		if some(one.folder.Select(of, home)) {
			return "folder", selectFolder(of, one.folder.Path)
		}
	}
	return "", ""
}

// some says whether something of an entry can be restored, be it after a question.
func some(e collection.SelectedEntry) bool { return e.Files+e.Rest.Files > 0 }

// find fills in the list.
func (h *RestoreHandler) find(ctx context.Context, d *restoreData, late func() bool) error {
	ask := d.ask
	var err error
	switch {
	case ask.Text != "":
		d.searches = true
		search := collection.Search{Text: ask.Text, Collection: ask.Collection, Gone: ask.Include == "", Folder: ask.Path, Tape: ask.Tape}
		var found paging.Page[collection.File]
		found, err = fromCursor(&d.ask, func(page paging.Request) (paging.Page[collection.File], error) {
			return h.app.Search(ctx, search, page)
		}, late)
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
			all, err := h.app.Tapes(ctx)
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
			return h.app.TapeFiles(ctx, ask.Tape, d.ask.Path, false, page)
		}, late)
		d.next = found.Next
		for _, e := range found.Items {
			d.hits = append(d.hits, hit{file: e.File, folder: e.Folder})
		}
	case ask.Collection != "":
		d.browses = true
		d.ask.Path = cmp.Or(ask.Path, d.onlyFolder())
		var found paging.Page[collection.Entry]
		found, err = fromCursor(&d.ask, func(page paging.Request) (paging.Page[collection.Entry], error) {
			return h.app.Files(ctx, ask.Collection, collection.FolderFilter{Folder: d.ask.Path}, page)
		}, late)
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
func fromCursor[T any](ask *request, page func(paging.Request) (paging.Page[T], error), late func() bool) (paging.Page[T], error) {
	found, err := collectUntil(ask.cursor, atOnce, page, late)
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
		item, err := h.app.Item(ctx, f.File.Item)
		if wrong, err := explained(err); err != nil {
			return err
		} else if wrong == "" && item.Path != f.Path {
			d.hits = append(d.hits, hit{item: &item})
		}
	}
	return nil
}

// baseName is the last part of a path.
func baseName(p string) string { return format.Path(path.Base(p)) }
