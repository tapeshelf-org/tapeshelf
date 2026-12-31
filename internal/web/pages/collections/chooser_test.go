package collections

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

const recordings = "/storage/home/mikolaj/recordings"

// chooserApp is a new installation, in which a test changes what it is about.
type chooserApp struct {
	*recorder
	nodes  map[string][]storage.Node // in place of the tree
	listed error
	none   bool // nothing is mounted, and there is no collection
}

func freshApp() *chooserApp {
	a := &chooserApp{recorder: newRecorder()}
	a.App = fixture.Open(fixture.FreshInstall)
	return a
}

func (a *chooserApp) StorageTree(ctx context.Context, path string) ([]storage.Node, error) {
	switch {
	case path != "" && a.listed != nil:
		return nil, a.listed
	case a.none:
		return nil, nil
	case a.nodes != nil:
		if nodes, ok := a.nodes[path]; ok {
			return nodes, nil
		}
		return nil, fault.New(fault.NotFound, "There is no folder %s.", path)
	}
	return a.App.StorageTree(ctx, path)
}

func (a *chooserApp) Collections(ctx context.Context) ([]collection.Collection, error) {
	if a.none {
		return nil, nil
	}
	return a.recorder.Collections(ctx)
}

func chooser(a *chooserApp) *Chooser { return handler(a).choose }

// askFor asks for an address as a button does that puts the answer into target, or as the
// browser does if target is empty.
func askFor(h http.HandlerFunc, target, address string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", address, nil)
	if target != "" {
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Target", "div#"+target)
	}
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, r)
	return rec
}

func TestChooserDialog(t *testing.T) {
	a := freshApp()
	list, settings := handlers(a)
	for name, address := range map[string]string{
		"chooser-new":   routes.CollectionNew(),
		"chooser-add":   routes.ChooseFolders(routes.Collections(), "family-archive", recordings),
		"chooser-open":  routes.ChooseFolders(routes.Collections(), "", recordings),
		"chooser-gone":  routes.CollectionNewWith("/storage/none"),
		"chooser-photo": routes.CollectionNewWith("/storage/home/shared/scans-1990s") + "&kind=photos&name=Scans+of+family+photos",
	} {
		rec := askFor(list.Page, ChooserPlaceID, address)
		if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, "data-page=") {
			t.Errorf("%s: a button gets a page, want only the dialog: %d", name, rec.Code)
		}
		golden.Check(t, name, templ.Raw(rec.Body.String()))

		// The same address opened by itself is the page with the dialog over it, and closing
		// the dialog leads to the address of the page and to the same button.
		page := askFor(list.Page, "", address).Body.String()
		for _, want := range []string{"<html", `id="` + chooserID + `"`, `data-page="/collections"`, `id="` + listID + `"`, `data-opener="` + templ.EscapeString("dialog:"+address) + `"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page lacks %s", name, want)
			}
		}
	}
	page := func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", "ps5")
		settings.Page(w, r)
	}
	if body := askFor(page, "", routes.ChooseFolders(routes.CollectionSettings("ps5"), "ps5")).Body.String(); !strings.Contains(body, `data-page="/collections/ps5/settings"`) || !strings.Contains(body, "Add folders to PS5") {
		t.Errorf("the settings do not have the dialog: %s", body)
	}
	a.none = true
	rec := askFor(list.Page, ChooserPlaceID, routes.CollectionNewWith("/storage/none"))
	golden.Check(t, "chooser-nothing", templ.Raw(rec.Body.String()))
}

// Somebody who may only read gets neither the form nor a button of it.
func TestChooserForReaders(t *testing.T) {
	h := handler(freshApp())
	rec := httptest.NewRecorder()
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("HX-Target", "div#"+ChooserPlaceID)
		h.Page(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" })))
	})
	accesstest.As(access.Caller{Scope: access.Read}, page).ServeHTTP(rec, httptest.NewRequest("GET", routes.CollectionNew(), nil))
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "<form") || strings.Contains(body, "hx-") || !strings.Contains(body, "not to change a collection") {
		t.Errorf("%d %s", rec.Code, body)
	}
}

func TestChooserWithoutItsData(t *testing.T) {
	a := freshApp()
	h := handler(a)
	a.broken = errors.New("disk I/O error")
	for _, target := range []string{ChooserPlaceID, ""} {
		if body := askFor(h.Page, target, routes.CollectionNew()).Body.String(); !strings.Contains(body, `id="`+chooserID+`"`) || !strings.Contains(body, `role="alert"`) || strings.Contains(body, "I/O") {
			t.Errorf("target %q: want the dialog with a message:\n%s", target, body)
		}
	}
}

func chosenWith(t *testing.T, a *chooserApp, v url.Values) ChosenVM {
	t.Helper()
	vm, err := chooser(a).chosen(t.Context(), v, problem{})
	if err != nil {
		t.Fatal(err)
	}
	return vm
}

// Whatever stands in the way of a folder is there before anybody presses the button.
func TestChosen(t *testing.T) {
	a := freshApp()
	const batch = "/folders/batch"
	for _, tt := range []struct {
		name       string
		to, choice string   // the collection of the dialog, and the one chosen in it
		folders    []string // chosen
		says       string   // about the folders
		gets       string   // who gets them
		url        string   // "" if the button does nothing
		label      string
		summary    string
	}{
		{name: "nothing-new", to: "+", gets: "+", url: "/collections", label: "Create collection", says: "get them later"},
		{name: "nothing-add", to: "ps5", gets: "ps5", label: "Add"},
		{name: "quiet", folders: []string{recordings}, says: "Our guess: Family archive", gets: "family-archive", url: "/collections/family-archive" + batch, label: "Add 1 folder to Family archive", summary: "It fits without another tape"},
		{name: "other", folders: []string{recordings}, choice: "ps4", gets: "ps4", url: "/collections/ps4" + batch, label: "Add 1 folder to PS4", summary: "Adds 38 GB to PS4"},
		{name: "new-guess", folders: []string{"/storage/home/shared"}, says: "a new collection", gets: "+", url: "/collections", label: "Create collection", summary: "Nothing is written yet"},
		{name: "several", to: "+", folders: []string{recordings + "/2020", recordings + "/2019", recordings + "/2022", recordings + "/2021"}, gets: "+", url: "/collections", label: "Create collection"},
		{name: "one-refused", to: "ps4", folders: []string{recordings, "/storage/games/ps5"}, says: "belongs to PS5. Remove it there first.", gets: "ps4", label: "Add 2 folders to PS4"},
		{name: "around", to: "ps5", folders: []string{"/storage/games"}, says: "is already in PS5", gets: "ps5", label: "Add 1 folder to PS5"},
		{name: "keep", to: "photos", folders: []string{"/storage/games"}, says: "PS5, PS4, Retro Games keep their folders", gets: "photos", url: "/collections/photos" + batch, label: "Add 1 folder to Photos"},
		{name: "left-out", to: "ps5", folders: []string{"/storage/movies"}, says: "left out on purpose", gets: "ps5", label: "Add 1 folder to PS5"},
		{name: "cloud", to: "ps5", folders: []string{"/storage/cloud"}, says: "On a cloud mount", gets: "ps5", url: "/collections/ps5" + batch, label: "Add 1 folder to PS5", summary: "Nothing is written yet"},
		{name: "gone", to: "+", folders: []string{"/storage/none"}, says: "There is no folder /storage/none.", gets: "+", label: "Create collection"},
	} {
		vm := chosenWith(t, a, url.Values{fieldFor: {tt.to}, fieldTo: {tt.choice}, fieldFolder: tt.folders})
		golden.Check(t, "chosen-"+tt.name, Chosen(vm))
		said := vm.None + " " + vm.Guess
		for _, f := range vm.Folders {
			said += " " + f.Wrong + " " + strings.Join(f.Notes, " ")
		}
		if !strings.Contains(said, tt.says) {
			t.Errorf("%s: it says %q, want %q", tt.name, said, tt.says)
		}
		if len(vm.To) > 0 && tt.to != "" {
			t.Errorf("%s: it asks who gets the folders, which is known", tt.name)
		}
		if vm.Action.Disabled != (tt.url == "") || tt.url != "" && vm.Action.URL != tt.url || vm.Action.Label != tt.label || (vm.New != nil) != (tt.gets == "+") {
			t.Errorf("%s: the button is %+v", tt.name, vm.Action)
		}
		if !strings.Contains(vm.Summary, tt.summary) {
			t.Errorf("%s: the summary is %q, want %q", tt.name, vm.Summary, tt.summary)
		}
	}

	// PS5 cannot have the folder around its own, unless it is without the subfolders.
	for _, top := range []string{"false", "true"} {
		vm := chosenWith(t, a, url.Values{fieldFor: {"ps5"}, fieldFolder: {"/storage/games"}, fieldInclude: {top}})
		if vm.Action.Disabled != (top == "true") || vm.Alone != (top == "false") {
			t.Errorf("with subfolders %s: the button is %+v", top, vm.Action)
		}
	}
}

// The sum counts all folders, and says if it does not know one of them.
func TestSumOfFolders(t *testing.T) {
	folder := func(path string, files, bytes int64) collection.FolderInfo {
		return collection.FolderInfo{Path: path, Amount: &catalog.Amount{Files: files, Bytes: bytes}, Details: &catalog.FolderDetails{Kinds: map[string]catalog.Amount{".zip": {Files: files, Bytes: bytes}}}}
	}
	unknown := collection.FolderInfo{Path: "/storage/c"}
	for _, tt := range []struct {
		folders    []collection.FolderInfo
		sum, facts string
	}{
		{nil, "No folder is ticked", ""},
		{[]collection.FolderInfo{folder("/storage/a", 1, 5e9)}, "1 folder · 5.0 GB", "1 file"},
		{[]collection.FolderInfo{folder("/storage/a", 1, 5e9), folder("/storage/b", 2, 6e9)}, "2 folders · 11 GB", "3 files"},
		{[]collection.FolderInfo{folder("/storage/a", 1, 5e9), unknown}, "2 folders · 5.0 GB, without 1 folder that no scan has counted", "1 file"},
		{[]collection.FolderInfo{unknown}, "1 folder · not counted yet", ""},
	} {
		var vm ChosenVM
		vm.sum(tt.folders, golden.Now)
		if vm.Sum != tt.sum || vm.Facts != tt.facts {
			t.Errorf("%q and %q, want %q and %q", vm.Sum, vm.Facts, tt.sum, tt.facts)
		}
	}
}

// The guess and a new collection are on top with what they are; the others are a short list
// of names.
func TestOnlyTheLikelyOnesAreOnTop(t *testing.T) {
	a := freshApp()
	values := func(all []ui.ChoiceProps, cards bool) (list []string) {
		for _, c := range all {
			list = append(list, c.Value)
			if c.Card != cards || cards && c.Note == "" {
				t.Errorf("%s: a card is %t, with the note %q", c.Value, c.Card, c.Note)
			}
		}
		return list
	}
	for _, tt := range []struct {
		name, folder, choice string
		top, others          string
	}{
		{"the guess", recordings, "", "family-archive +", "ps5 ps4 retro-games photos projects-docs"},
		{"chosen from the others", recordings, "ps4", "family-archive +", "ps5 ps4 retro-games photos projects-docs"},
		{"a new one", "/storage/home/shared", "", "+", "ps5 ps4 retro-games photos family-archive projects-docs"},
	} {
		vm := chosenWith(t, a, url.Values{fieldFolder: {tt.folder}, fieldTo: {tt.choice}})
		top, others := strings.Join(values(vm.To, true), " "), strings.Join(values(vm.Others, false), " ")
		if top != tt.top || others != tt.others {
			t.Errorf("%s: on top %q, then %q; want %q, then %q", tt.name, top, others, tt.top, tt.others)
		}
	}
}

// The name and the kind follow the folders until somebody chooses others.
func TestNewCollectionKeepsWhatWasChosen(t *testing.T) {
	a := freshApp()
	for _, tt := range []struct {
		name, suggested, wantName string
		kind, suggestedKind, want string
	}{
		{"", "", "Recordings", "", "", "archive"},
		{"Shared", "Shared", "Recordings", "photos", "photos", "archive"},
		{"Voices", "Shared", "Voices", "snapshot", "archive", "snapshot"},
	} {
		vm := chosenWith(t, a, url.Values{
			fieldFor: {"+"}, fieldFolder: {recordings}, fieldName: {tt.name}, fieldSuggested: {tt.suggested},
			fieldKind: {tt.kind}, fieldSuggestedKind: {tt.suggestedKind},
		})
		if got := vm.New.Fields.Name.Value; got != tt.wantName {
			t.Errorf("%+v: the name is %q", tt, got)
		}
		for _, k := range vm.New.Kinds {
			if k.Checked != (k.Value == tt.want) {
				t.Errorf("%+v: the kind %s is chosen: %t", tt, k.Value, k.Checked)
			}
		}
	}
}

func TestAddsTo(t *testing.T) {
	const tb = 1_000_000_000_000
	with := func(waiting int64, volumes ...library.Volume) collection.Collection {
		return collection.Collection{Name: "PS5", Kind: collection.Archive, Statistics: catalog.Statistics{Totals: catalog.Totals{WaitingBytes: waiting}}, Volumes: volumes}
	}
	open := library.Volume{State: library.VolumeOpen, Usage: tape.Usage{Capacity: 2 * tb, Free: tb}}
	suspect := open
	suspect.Suspect = true
	snapshot := with(0)
	snapshot.Kind = collection.Snapshot
	const nothing = "Nothing is written yet, and nothing on the NAS changes."
	for _, tt := range []struct {
		what  string
		c     collection.Collection
		bytes []int64 // of each folder; -1 is not known
		tape  int64
		want  string
	}{
		{"the first folders", with(0), []int64{tb / 4, tb / 4}, tb, "Adds 500 GB to PS5. It takes about 1 more tape."},
		{"room on the tape that is needed anyway", with(tb / 4), []int64{tb / 2}, tb, "Adds 500 GB to PS5. It fits without another tape."},
		{"room in the open volume", with(0, open), []int64{tb / 2}, tb, "Adds 500 GB to PS5. It fits without another tape."},
		{"no room on a suspect tape", with(0, suspect), []int64{tb / 2}, tb, "Adds 500 GB to PS5. It takes about 1 more tape."},
		{"more than is free", with(0, open), []int64{5 * tb / 2}, tb, "Adds 2.50 TB to PS5. It takes about 2 more tapes."},
		{"a snapshot", snapshot, []int64{tb / 2}, tb, "Adds 500 GB to PS5."},
		{"without a drive", with(0), []int64{tb / 2}, 0, "Adds 500 GB to PS5."},
		{"nobody has counted one", with(0), []int64{tb / 2, -1}, tb, nothing},
		{"no folder", with(0), nil, tb, nothing},
	} {
		var folders []collection.FolderInfo
		for _, n := range tt.bytes {
			f := collection.FolderInfo{}
			if n >= 0 {
				f.Amount = &catalog.Amount{Bytes: n}
			}
			folders = append(folders, f)
		}
		if got := addsTo(tt.c, folders, tt.tape); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.what, got, tt.want)
		}
	}
}

// manyNodes is a storage folder with one folder that has a thousand others.
func manyNodes() map[string][]storage.Node {
	var all []storage.Node
	for i := range 1000 {
		all = append(all, storage.Node{Name: fmt.Sprintf("%04d", i), Path: fmt.Sprintf("/storage/many/%04d", i)})
	}
	return map[string][]storage.Node{"": {{Name: "many", Path: "/storage/many"}, {Name: "other", Path: "/storage/other"}}, "/storage/many": all, "/storage/many/0437": nil}
}

// A folder with thousands of others comes in parts, and the first one reaches to the folder
// that is chosen. "All in this folder" are also those that are not loaded.
func TestLongFolder(t *testing.T) {
	a := freshApp()
	a.nodes = manyNodes()
	h := chooser(a)
	for _, tt := range []struct {
		names       string
		from, items int
		more        bool
	}{{"", 0, 200, true}, {"", 200, 200, true}, {"", 800, 200, false}, {"", 900, 100, false}, {"", 5000, 0, false}, {"04", 0, 119, false}, {"0", 200, 200, true}} {
		body := askFor(h.Tree, "", routes.ChooserLevel("", "/storage/many", tt.names, tt.from)).Body.String()
		if items := strings.Count(body, `type="checkbox"`); items != tt.items || strings.Contains(body, "data-more") != tt.more {
			t.Errorf("%q from %d: %d folders", tt.names, tt.from, items)
		}
		if strings.Contains(body, "data-all") != (tt.from == 0) {
			t.Errorf("%q from %d: the line for all is there: %t", tt.names, tt.from, tt.from != 0)
		}
	}

	level, _, err := h.level(t.Context(), url.Values{fieldFolder: {"/storage/many/0437"}})
	if err != nil {
		t.Fatal(err)
	}
	inside := level.Items[0].Inside
	if !level.Items[0].Open || inside == nil || len(inside.Items) != 438 || !inside.Items[437].First || level.Items[0].First {
		t.Errorf("the chosen folder is not there, or it does not get the focus: %+v", level.Items[0].TreeItemProps)
	}

	a.nodes[""] = append(a.nodes[""], storage.Node{Name: "ps5", Path: "/storage/games/ps5"}) // which PS5 has
	for want, v := range map[int]url.Values{
		1000: {fieldAll: {"/storage/many"}, fieldOnly: {""}},
		119:  {fieldAll: {"/storage/many"}, fieldOnly: {"04"}},
		2:    {fieldAll: {""}, fieldOnly: {""}},
	} {
		vm := chosenWith(t, a, v)
		if len(vm.Chosen) != want || len(vm.Folders) != min(want, shownChosen) || (vm.More == "") != (want <= shownChosen) {
			t.Errorf("%v: %d are chosen, and %d shown, %q", v, len(vm.Chosen), len(vm.Folders), vm.More)
		}
	}
}

// The field above the tree has a part of a name or a path.
func TestFindInTheTree(t *testing.T) {
	a := freshApp()
	node := func(path string) storage.Node {
		return storage.Node{Name: path[strings.LastIndex(path, "/")+1:], Path: path}
	}
	a.nodes = map[string][]storage.Node{
		"":                    {node("/storage/games"), node("/storage/home")},
		"/storage/games":      {node("/storage/games/CPS1"), node("/storage/games/cps2"), node("/storage/games/snes")},
		"/storage/games/cps2": {node("/storage/games/cps2/roms")},
		"/storage/home":       {node("/storage/home/me")},
		"/storage/home/me":    nil,
	}
	h := chooser(a)
	for _, tt := range []struct {
		typed, open string // and what is open
		want        string // the names, with those inside in brackets, and the one with the focus
		wrong       string
	}{
		{"", "", "*games home", ""},
		{"", "/storage/games", "*games(CPS1 cps2 snes) home", ""},
		{"CPS", "/storage/games /storage/home", "*games(CPS1 cps2)", ""}, // a folder with nothing that fits is gone
		{"game", "/storage/games", "*games(CPS1 cps2 snes)", ""},         // everything in a folder that fits
		{"cps", "", "", ""}, // only open folders are searched
		{"/", "", "*games home", ""},
		{"/stor", "", "*games home", ""},
		{"/storage/", "", "*games home", ""},
		{"/storage/ho", "", "*home", ""},
		{"/storage/games/", "", "*games(CPS1 cps2 snes) home", ""},
		{"/storage/games/cps", "", "*games(CPS1 cps2) home", ""},
		{"/storage/games/cps2", "", "games(CPS1 *cps2 snes) home", ""},
		{" /storage/games/cps2/ ", "", "games(CPS1 *cps2(roms) snes) home", ""},
		{"/storage/none/x", "", "*games home", "/storage/none under /storage"},
		{"/etc/x", "", "*games home", "/etc/x under /storage"},
	} {
		vm, wrong, err := h.level(t.Context(), url.Values{fieldFind: {tt.typed}, fieldUnfolded: strings.Fields(tt.open)})
		if err != nil {
			t.Fatal(err)
		}
		if got := outline(vm); got != tt.want || !strings.Contains(wrong, tt.wrong) || (wrong == "") != (tt.wrong == "") {
			t.Errorf("%q with %q open: %s, %q; want %s, %q", tt.typed, tt.open, got, wrong, tt.want, tt.wrong)
		}
		if (vm.None == "") != (len(vm.Items) > 0) {
			t.Errorf("%q: it says %q", tt.typed, vm.None)
		}
	}
	rec := askFor(h.Tree, chooserTreeID, routes.ChooserTree()+"?for=&q=cps&unfolded=/storage/games")
	golden.Check(t, "chooser-tree-found", templ.Raw(rec.Body.String()))
}

func outline(vm LevelVM) string {
	var all []string
	for _, item := range vm.Items {
		name := strings.TrimSuffix(item.Label, "/")
		if item.First {
			name = "*" + name
		}
		if item.Inside != nil {
			name += "(" + outline(*item.Inside) + ")"
		}
		all = append(all, name)
	}
	return strings.Join(all, " ")
}

func TestTreeInside(t *testing.T) {
	a := freshApp()
	h := chooser(a)
	golden.Check(t, "chooser-tree", templ.Raw(askFor(h.Tree, "", routes.ChooserLevel("ps5", "/storage", "", 0)).Body.String()))

	empty := askFor(h.Tree, "", routes.ChooserLevel("", "/storage/cloud", "", 0)).Body.String()
	if !strings.Contains(empty, "There is no folder in it.") {
		t.Errorf("an empty folder says %s", empty)
	}
	// The message takes the place of the folders, and the next try is possible.
	a.listed = fault.New(fault.Conflict, "/storage/games does not answer.")
	failed := askFor(h.Tree, "", routes.ChooserLevel("", "/storage/games", "", 0))
	if failed.Code != http.StatusConflict || !strings.Contains(failed.Body.String(), "does not answer") || !strings.Contains(failed.Body.String(), "data-again") {
		t.Errorf("a share that is gone: %d %s", failed.Code, failed.Body)
	}
}

func TestTreeNotes(t *testing.T) {
	tr := &tree{
		to: "docs", names: map[string]string{"ps5": "PS5", "ps4": "PS4", "docs": "Docs"},
		kinds:  map[string]collection.Kind{"ps5": collection.Archive, "ps4": collection.Archive},
		owners: map[string]string{"/storage/ps5": "ps5", "/storage/docs": "docs"}, excluded: []string{"/storage/movies"},
		unread: map[string]string{"/storage/secret": "could not be read at 03:13, no permission"}, root: "/storage",
	}
	seen := &storage.Totals{Bytes: 1, Files: 1}
	for _, tt := range []struct {
		n     storage.Node
		note  string
		why   string // why nobody can choose it
		apart bool
	}{
		{storage.Node{Path: "/storage/ps5", Facts: storage.Facts{Totals: seen, Collection: "ps5"}}, "PS5", "belongs to PS5", true},
		{storage.Node{Path: "/storage/ps5/a", Facts: storage.Facts{Totals: seen, Collection: "ps5"}}, "PS5", "", false}, // it can move
		{storage.Node{Path: "/storage/docs", Facts: storage.Facts{Totals: seen, Collection: "docs"}}, "Docs", "in Docs already", true},
		{storage.Node{Path: "/storage/docs/a", Facts: storage.Facts{Totals: seen, Collection: "docs"}}, "Docs", "in Docs already", false},
		{storage.Node{Path: "/storage/ps5/a", Facts: storage.Facts{Totals: seen, Collection: "ps5", CollectionsInside: []string{"ps4"}}}, "PS5, parts in PS4", "", false},
		{storage.Node{Path: "/storage/a", Facts: storage.Facts{Totals: seen, CollectionsInside: []string{"ps5", "ps4"}}}, "parts in PS5, PS4", "", false},
		{storage.Node{Path: "/storage/movies/old", Facts: storage.Facts{Totals: seen}}, "left out", "", false},
		{storage.Node{Path: "/storage/movies", Facts: storage.Facts{Totals: seen, CollectionsInside: []string{"ps5"}}}, "left out, parts in PS5", "left this folder out", true},
		{storage.Node{Path: "/storage/secret"}, "could not be read at 03:13, no permission", "", false},
		{storage.Node{Path: "/storage/a/b/c"}, "not scanned", "", false},
		{storage.Node{Path: "/storage/a/b/c/d"}, "no collection", "", false}, // too far down to have a size
	} {
		if got := tr.item(tt.n); got.Note != tt.note || got.Apart != tt.apart || (got.Why == "") != (tt.why == "") || !strings.Contains(got.Why, tt.why) {
			t.Errorf("%s says %q, apart %t, %q; want %q, %t, %q", tt.n.Path, got.Note, got.Apart, got.Why, tt.note, tt.apart, tt.why)
		}
	}
}

// What the last scan could not read is not 0 B: neither in the tree nor among the chosen folders.
func TestNoSizeOfWhatWasNotRead(t *testing.T) {
	unread := map[string]string{"/storage/backups/host": "could not be read at 03:13, no permission"}
	tr := &tree{excluded: []string{"/storage/backups"}, unread: unread, root: "/storage"}
	for _, tt := range []struct {
		path string
		seen *storage.Totals
		want string
	}{
		{"/storage/backups", &storage.Totals{}, "size not known"},
		{"/storage/backups/host", &storage.Totals{}, "size not known"},
		{"/storage/backups", &storage.Totals{Bytes: 1000, Files: 1}, "1.0 KB"},
		{"/storage/backups/other", &storage.Totals{}, "0 B"},
		{"/storage/back", &storage.Totals{}, "0 B"},
		{"/storage/backups/host", nil, ""},
	} {
		if got := tr.item(storage.Node{Path: tt.path, Facts: storage.Facts{Totals: tt.seen}}).Aside; got != tt.want {
			t.Errorf("%s with %+v has the size %q, want %q", tt.path, tt.seen, got, tt.want)
		}
	}

	k := knownFolders{now: golden.Now, info: &collection.FoldersInfo{Folders: []collection.FolderInfo{
		{Path: "/storage/backups", Amount: &catalog.Amount{}}, {Path: "/storage/empty", Amount: &catalog.Amount{}}, {Path: "/storage/films", Amount: &catalog.Amount{Files: 1, Bytes: 1000}},
	}}}
	k.withoutUnread(unread)
	vm := newChosen(url.Values{}, k, problem{})
	var got []string
	for _, f := range vm.Folders {
		got = append(got, f.Size+strings.Join(f.Notes, " "))
	}
	if want := []string{copy.FoldersUnread, copy.FoldersEmpty, "1.0 KB"}; !slices.Equal(got, want) || vm.Sum != "3 folders · 1.0 KB, without 1 folder that no scan has counted" {
		t.Errorf("the chosen folders say %q and %q, want %q", got, vm.Sum, want)
	}
}

// The notes say when the scan tried a folder, because it can be otherwise since then, and tell a
// share that was away from a missing right.
func TestUnreadFolders(t *testing.T) {
	night := time.Date(2026, time.December, 18, 3, 13, 0, 0, golden.Now.Location())
	begun, ended := night.AddDate(0, 0, -1), night.Add(2*time.Hour)
	last := scan.Status{State: scan.Idle, StartedAt: &begun, FinishedAt: &ended, Report: scan.Report{
		Problems: []scan.Problem{
			{Path: "/storage/share", Reason: scan.Unreachable, At: &night}, {Path: "/storage/secret", Reason: scan.Forbidden, At: &night},
			{Path: "/storage/away", Reason: scan.NotMounted, At: new(night.AddDate(0, 0, -1))}, {Path: "/storage/old", Reason: scan.Forbidden}, // from an older version
			{Path: "/storage/films", Reason: scan.Empty, At: &night},
		},
		NotRead: []scan.NotRead{{Path: "/storage/closed", Reason: scan.Forbidden, At: night}, {Path: "/storage/nobody", Reason: scan.Unreachable, At: night}},
	}}
	want := map[string]string{
		"/storage/share": "could not be reached at 03:13", "/storage/secret": "could not be read at 03:13, no permission", "/storage/away": "was not mounted on Dec 17, 03:13",
		"/storage/old": "could not be read at 05:13, no permission", "/storage/closed": "could not be read at 03:13, no permission", "/storage/nobody": "could not be reached at 03:13",
	}
	if got := unreadFolders(last, golden.Now); !maps.Equal(got, want) {
		t.Errorf("the notes are\n%v, want\n%v", got, want)
	}

	a := lastScan{newRecorder(), last}
	golden.Check(t, "chooser-scan", ChooserScan(newChooserScan(last, golden.Now)))
	body := ask(handler(a).Page, "GET", "/collections", routes.ChooseFolders(routes.Collections(), ""), nil).Body.String()
	if !strings.Contains(body, copy.FoldersScanAgain) || !strings.Contains(body, `id="`+chooserScanID+`:post:/scan"`) {
		t.Errorf("the dialog does not lead to a scan:\n%s", body)
	}
	last.State = scan.Walking
	if vm := newChooserScan(last, golden.Now); vm.Text != copy.FoldersScanBegun || vm.Scan != nil {
		t.Errorf("during a scan: %+v", vm)
	}
	last.State, last.Problems, last.NotRead = scan.Idle, last.Problems[4:], nil
	if vm := newChooserScan(last, golden.Now); vm != (ChooserScanVM{}) {
		t.Errorf("if every folder could be read: %+v", vm)
	}
}

// typed is a form in which somebody has chosen a snapshot after filling in an archive.
func typed() url.Values {
	v := defaults()
	v.Set(fieldFor, routes.FoldersToNew)
	v.Set(fieldKind, "snapshot")
	v.Set(fieldName, " Work ")
	v.Set(fieldColour, "red")
	v.Set(fieldDepth, "3")
	v.Set(fieldCommand, "forgejo dump")
	v[fieldFolder] = []string{"/storage/home/shared", ""}
	return v
}

func create(a pages, v url.Values) *httptest.ResponseRecorder {
	return ask(handler(a).choose.Create, "POST", "/collections", "/collections", v)
}

func TestCreate(t *testing.T) {
	a := newRecorder()
	v := typed()
	v[fieldFolder] = []string{recordings + "/2019", recordings + "/2020"}
	v[fieldInclude] = []string{"false"}
	rec := create(a, v)
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Body.String(), `id="`+chosenID+`"`) {
		t.Errorf("%d to %q: %s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body)
	}
	if want := []string{"create Work snapshot[{" + recordings + "/2019 false} {" + recordings + "/2020 false}]"}; !slices.Equal(a.did, want) {
		t.Errorf("did %q, want %q", a.did, want)
	}
	if s := a.set; s.Archive != nil || s.Photos != nil || *s.Snapshot.PreCommand != "forgejo dump" || *s.Colour != "red" || *s.Copies != 1 {
		t.Errorf("the settings are %+v", s)
	}
}

// Who wants to choose first gets to the choice. A snapshot has none, also if that was
// chosen before the kind was changed.
func TestCreateAndChoose(t *testing.T) {
	for _, tt := range []struct {
		kind, items, want string
	}{
		{"archive", "now", ""},
		{"archive", "later", "/collections/work/items"},
		{"photos", "later", "/collections/work/items"},
		{"snapshot", "later", ""},
	} {
		a, v := newRecorder(), typed()
		v.Set(fieldKind, tt.kind)
		v.Set(fieldNew, tt.items)
		rec := create(a, v)
		if got := rec.Header().Get("HX-Redirect"); got != tt.want {
			t.Errorf("%s with %q leads to %q, want %q: %d %s", tt.kind, tt.items, got, tt.want, rec.Code, rec.Body)
		}
		if s := a.set; s.Archive != nil && *s.Archive.NewItems != tt.items {
			t.Errorf("%s with %q gives new items %q", tt.kind, tt.items, *s.Archive.NewItems)
		}
	}
	a, v := newRecorder(), typed()
	v.Set(fieldKind, "archive")
	v.Set(fieldNew, "later")
	a.err = fault.Invalid("name", "must be one line.")
	if body := create(a, v).Body.String(); !strings.Contains(body, `<option value="later" selected>`) {
		t.Errorf("after an error, the choice is gone from\n%s", body)
	}
}

// An error is next to its field or its folder, and everything that was typed is there again,
// also the fields of the other kinds.
func TestCreateFails(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		near   string // what is before the message
		want   string
	}{
		{fault.Invalid("name", "must be one line."), 400, `id="collections-new-name-error"`, "Name must be one line."},
		{fault.Invalid("snapshot.pre_command", "must be one line."), 400, `id="collections-new-snapshot-pre_command-error"`, "Command before each snapshot must be one line."},
		{fault.Invalid("copies", "must be 1, 2 or 3."), 400, `<details id="collections-chooser-more" open>`, "Copies must be 1, 2 or 3."},
		{fault.New(fault.Conflict, "/storage/home/shared belongs to PS4. Remove it there first."), 409, `class="chooser-foot"`, "/storage/home/shared belongs to PS4."},
	} {
		a := newRecorder()
		a.err = tt.err
		rec := create(a, typed())
		body := rec.Body.String()
		at := strings.Index(body, tt.near)
		if rec.Code != tt.status || !strings.HasPrefix(body, `<div id="`+chosenID+`"`) || at < 0 || !strings.Contains(body[at:], tt.want) {
			t.Errorf("%v: %d, want %q after %s in\n%s", tt.err, rec.Code, tt.want, tt.near, body)
		}
		for _, kept := range []string{
			`name="kind" value="snapshot" checked`, `value=" Work "`, `value="forgejo dump"`, `value="3" selected`, `value="red" checked`,
			`name="folder" value="/storage/home/shared"`, "1 folder · 300 GB",
		} {
			if !strings.Contains(body, kept) {
				t.Errorf("%v: the form has lost %s", tt.err, kept)
			}
		}
	}
	a := newRecorder()
	a.err = errors.New("disk I/O error")
	rec := create(a, typed())
	if body := rec.Body.String(); rec.Code != 500 || !strings.HasPrefix(body, `<hx-partial hx-target="#`+chosenID+`-error"`) || strings.Contains(body, "I/O") {
		t.Errorf("an error of no field is %d %s", rec.Code, body)
	}
}

func TestAdd(t *testing.T) {
	a := newRecorder()
	h := handler(a).choose
	add := func(v url.Values) *httptest.ResponseRecorder {
		return ask(h.Add, "POST", "/collections/{id}/folders/batch", "/collections/ps5/folders/batch", v)
	}
	v := url.Values{fieldFor: {"ps5"}, fieldFolder: {"/storage/cloud", recordings}, fieldInclude: {"false", "true"}}
	if rec := add(v); rec.Code != http.StatusOK || !slices.Equal(a.did, []string{"add ps5[{/storage/cloud true} {" + recordings + " true}]"}) {
		t.Errorf("%d %q: %s", rec.Code, a.did, rec.Body)
	}
	a.err = fault.New(fault.Conflict, "/storage/cloud belongs to PS4. Remove it there first.")
	rec := add(v)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<div id="`+chosenID+`"`) || !strings.Contains(body, "belongs to PS4") || strings.Count(body, `<input type="hidden" name="folder"`) != 2 {
		t.Errorf("a folder that was refused: %d %s", rec.Code, body)
	}
}

func TestPreview(t *testing.T) {
	a := newRecorder()
	_, h := handlers(a)
	v := typed()
	v[fieldFolder] = []string{"/storage/home/shared", "/storage/cloud"}
	preview := func() *httptest.ResponseRecorder {
		return ask(h.Preview, "POST", "/collections/preview", "/collections/preview", v)
	}
	if rec := preview(); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `<div id="`+newPreviewID+`"`) || !strings.Contains(rec.Body.String(), "18,707 files · 610 GB") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if a.asked.Snapshot == nil || *a.asked.Snapshot.ChainTapes != 1 || a.asked.Copies == nil {
		t.Errorf("the preview does not know the settings of the snapshots: %+v", a.asked)
	}
	v = typed()
	v.Set(fieldKind, "archive")
	v[fieldNew], v[fieldInclude] = []string{"later"}, []string{"false"}
	if body := preview().Body.String(); !strings.Contains(body, `<dt>Goes on tape</dt><dd>0 B</dd><dt>Later</dt><dd>300 GB</dd>`) {
		t.Errorf("the preview counts what nobody has ticked:\n%s", body)
	}
	if (*a.asked.Folders)[0].IncludeSubfolders {
		t.Error("the preview counts the subfolders, which the collection would not have")
	}
	v[fieldFolder] = []string{"/storage/nowhere"}
	if rec := preview(); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `There is no folder /storage/nowhere.`) {
		t.Errorf("a folder that does not exist: %d %s", rec.Code, rec.Body)
	}
}
