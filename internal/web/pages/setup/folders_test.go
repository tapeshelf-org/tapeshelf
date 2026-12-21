package setup

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

const recordings = "/storage/home/mikolaj/recordings"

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

func TestFoldersDialog(t *testing.T) {
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall)})
	address := routes.SetupFoldersWith(routes.FoldersView{Collection: "family-archive", Folder: recordings})
	alone := askFor(h.Folders, foldersPlaceID, address)
	checkPage(t, "folders-dialog", alone, foldersID, chosenID)
	if body := alone.Body.String(); strings.Contains(body, "<html") || strings.Contains(body, "data-page=") {
		t.Error("a button gets a page, want only the dialog")
	}

	// The same address opened by itself is the page with the dialog over it, and closing
	// the dialog leads to the address of the page.
	page := askFor(h.Folders, "", address).Body.String()
	for _, want := range []string{"<html", `id="` + foldersID + `"`, `data-page="` + routes.SetupData() + `"`, `id="` + collectionsID + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Count(page, ` id="`+chosenID+`"`) != 1 {
		t.Error("want the chosen folder once")
	}

	// So does the dialog that a typed path brings there.
	if again := askFor(h.Folders, foldersID, address+"&own=true").Body.String(); strings.Contains(again, "<html") || !strings.Contains(again, `data-page="`+routes.SetupData()+`"`) {
		t.Error("the dialog for a typed path does not know that its address is in the browser")
	}

	for name, view := range map[string]routes.FoldersView{
		"folders-dialog-new":   {Collection: routes.FoldersToNew},
		"folders-dialog-wrong": {Folder: "/storage/none"},
	} {
		checkPage(t, name, askFor(h.Folders, foldersPlaceID, routes.SetupFoldersWith(view)), foldersID, chosenID)
	}
	nothing := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall), none: true})
	checkPage(t, "folders-dialog-nothing", askFor(nothing.Folders, foldersPlaceID, routes.SetupFolders()), foldersID, chosenID)
}

func chosenWith(t *testing.T, a *dataApp, c choice) ChosenVM {
	t.Helper()
	vm, err := newDataHandler(a).chosen(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return vm
}

// Whatever stands in the way of a folder is there before anybody presses the button.
func TestChosenFolder(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
	for _, tt := range []struct {
		name    string
		choice  choice
		says    string // in a note or as the reason why nobody can have it
		to      string // what is chosen
		url     string // "" if the button does nothing
		summary string
	}{
		{name: "nothing"},
		{name: "quiet", choice: choice{folder: recordings}, says: "Our guess: Family archive", to: "family-archive", url: routes.CollectionFolders("family-archive"), summary: "It fits without another tape"},
		{name: "other", choice: choice{folder: recordings, from: "ps5", to: "ps4"}, says: "Our guess", to: "ps4", url: routes.CollectionFolders("ps4"), summary: "Adds 38 GB to PS4"},
		{name: "new-guess", choice: choice{folder: "/storage/home/shared"}, says: "a new collection", to: routes.FoldersToNew, url: routes.Collections(), summary: "Nothing is written yet"},
		{name: "owned", choice: choice{folder: "/storage/games/ps5", from: "ps4"}, says: "belongs to PS5. Remove it there first."},
		{name: "around", choice: choice{folder: "/storage/games", from: "ps5"}, says: "PS5, PS4, Retro Games keep their folders"},
		{name: "left-out", choice: choice{folder: "/storage/movies", from: "ps5"}, says: "left out on purpose"},
		{name: "cloud", choice: choice{folder: "/storage/cloud", from: "ps5"}, says: "It is on a cloud mount", to: "ps5", url: routes.CollectionFolders("ps5"), summary: "Nothing is written yet"},
	} {
		vm := chosenWith(t, a, tt.choice)
		check(t, "folder-chosen-"+tt.name, FolderChosen(vm))
		said := vm.Refused
		for _, n := range vm.Notes {
			said += " " + n.Text
		}
		if !strings.Contains(said, tt.says) {
			t.Errorf("%s: it says %q, want %q", tt.name, said, tt.says)
		}
		to := ""
		for _, o := range append(slices.Clone(vm.To), vm.Others...) {
			if o.Checked {
				to += o.Value
				if o.Disabled {
					t.Errorf("%s: %s is chosen and cannot have it", tt.name, o.Title)
				}
			}
		}
		if to != tt.to || vm.Action.Disabled != (tt.url == "") || tt.url != "" && vm.Action.URL != tt.url {
			t.Errorf("%s: chosen %q, and the button is %+v", tt.name, to, vm.Action)
		}
		if !strings.Contains(vm.Summary, tt.summary) {
			t.Errorf("%s: the summary is %q, want %q", tt.name, vm.Summary, tt.summary)
		}
	}

	// PS5 cannot have the folder around its own, unless it is without the subfolders.
	for _, top := range []bool{false, true} {
		vm := chosenWith(t, a, choice{folder: "/storage/games", from: "ps5", to: "ps5", top: top})
		if vm.Action.Disabled == top {
			t.Errorf("without subfolders %t: the button is %+v", top, vm.Action)
		}
	}
}

// The collection of the dialog, the guess and a new one are on top with what they are; the
// others are a short list of names, so that the question about the subfolders stays in sight
// in a window 800 px high.
func TestOnlyTheLikelyOnesAreOnTop(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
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
		name        string
		choice      choice
		top, others string
	}{
		{"the guess", choice{folder: recordings}, "family-archive new", "ps5 ps4 retro-games photos projects-docs"},
		{"the guess and the collection of the dialog", choice{folder: recordings, from: "ps5"}, "ps5 family-archive new", "ps4 retro-games photos projects-docs"},
		{"chosen from the others", choice{folder: recordings, to: "ps4"}, "family-archive new", "ps5 ps4 retro-games photos projects-docs"},
		{"a new one first", choice{folder: "/storage/home/shared"}, "new", "ps5 ps4 retro-games photos family-archive projects-docs"},
	} {
		vm := chosenWith(t, a, tt.choice)
		top, others := strings.Join(values(vm.To, true), " "), strings.Join(values(vm.Others, false), " ")
		top = strings.ReplaceAll(top, routes.FoldersToNew, "new")
		if top != tt.top || others != tt.others {
			t.Errorf("%s: on top %q, then %q; want %q, then %q", tt.name, top, others, tt.top, tt.others)
		}
	}
}

// The name of a new collection follows the folder until somebody types another one.
func TestNewCollectionKeepsWhatWasTyped(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
	for _, tt := range []struct{ typed, suggested, want string }{
		{"", "", "Recordings"},
		{"Shared", "Shared", "Recordings"},
		{"Voices", "Shared", "Voices"},
	} {
		vm := chosenWith(t, a, choice{folder: recordings, to: routes.FoldersToNew, name: tt.typed, suggested: tt.suggested, kind: collection.Snapshot})
		if vm.New == nil || vm.New.Name != tt.want {
			t.Errorf("%+v: %+v", tt, vm.New)
		}
		for _, k := range vm.New.Kinds {
			if k.Checked != (k.Value == "snapshot") {
				t.Errorf("the kind %s is chosen: %t", k.Value, k.Checked)
			}
		}
	}
}

func TestSummary(t *testing.T) {
	const tb = 1_000_000_000_000
	with := func(waiting int64, volumes ...library.Volume) collection.Collection {
		return collection.Collection{Name: "PS5", Kind: collection.Archive, Statistics: catalog.Statistics{Totals: catalog.Totals{WaitingBytes: waiting}}, Volumes: volumes}
	}
	open := library.Volume{State: library.VolumeOpen, Usage: tape.Usage{Capacity: 2 * tb, Free: tb}}
	suspect := open
	suspect.Suspect = true
	snapshot := with(0)
	snapshot.Kind = collection.Snapshot
	for _, tt := range []struct {
		what   string
		c      collection.Collection
		amount *catalog.Amount
		tape   int64
		want   string
	}{
		{"the first folder", with(0), &catalog.Amount{Bytes: tb / 2}, tb, "Adds 500 GB to PS5. It takes about 1 more tape."},
		{"room on the tape that is needed anyway", with(tb / 4), &catalog.Amount{Bytes: tb / 2}, tb, "Adds 500 GB to PS5. It fits without another tape."},
		{"room in the open volume", with(0, open), &catalog.Amount{Bytes: tb / 2}, tb, "Adds 500 GB to PS5. It fits without another tape."},
		{"no room on a suspect tape", with(0, suspect), &catalog.Amount{Bytes: tb / 2}, tb, "Adds 500 GB to PS5. It takes about 1 more tape."},
		{"more than is free", with(0, open), &catalog.Amount{Bytes: 5 * tb / 2}, tb, "Adds 2.50 TB to PS5. It takes about 2 more tapes."},
		{"a snapshot", snapshot, &catalog.Amount{Bytes: tb / 2}, tb, "Adds 500 GB to PS5."},
		{"without a drive", with(0), &catalog.Amount{Bytes: tb / 2}, 0, "Adds 500 GB to PS5."},
		{"nobody has counted it", with(0), nil, tb, "Nothing is written yet, and nothing on the NAS changes."},
	} {
		if got := summary(tt.c, tt.amount, tt.tape); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.what, got, tt.want)
		}
	}
}

// A folder with thousands of others comes in parts, and the first one reaches to the
// folder that is chosen.
func TestLongFolder(t *testing.T) {
	var many []storage.Node
	for i := range 1000 {
		many = append(many, storage.Node{Name: fmt.Sprintf("%04d", i), Path: fmt.Sprintf("/storage/many/%04d", i)})
	}
	a := &dataApp{App: fixture.Open(fixture.FreshInstall), nodes: map[string][]storage.Node{
		"": {{Name: "many", Path: "/storage/many"}}, "/storage/many": many,
	}}
	h := newDataHandler(a)
	lines := func(address string) (items int, more bool) {
		body := askFor(h.FolderTree, "", address).Body.String()
		return strings.Count(body, `type="radio"`), strings.Contains(body, "data-more")
	}
	for _, tt := range []struct {
		from, items int
		more        bool
	}{{0, 200, true}, {200, 200, true}, {800, 200, false}, {900, 100, false}, {5000, 0, false}} {
		if items, more := lines(routes.SetupFolderTree("/storage/many", tt.from)); items != tt.items || more != tt.more {
			t.Errorf("from %d: %d folders, more %t", tt.from, items, more)
		}
	}

	tr, err := h.tree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	level, err := tr.level(t.Context(), "", 0, "/storage/many/0437")
	if err != nil {
		t.Fatal(err)
	}
	inside := level.Items[0].Inside
	if !level.Items[0].Open || inside == nil || len(inside.Items) != 438 || !inside.Items[437].Checked || !inside.Items[437].First || level.Items[0].First {
		t.Errorf("the chosen folder is not there, or it does not get the focus: %+v", level.Items[0].TreeItemProps)
	}
}

func TestFolderTree(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
	h := newDataHandler(a)
	rec := askFor(h.FolderTree, "", routes.SetupFolderTree("/storage", 0))
	checkPage(t, "folder-tree", rec)

	empty := askFor(h.FolderTree, "", routes.SetupFolderTree("/storage/cloud", 0)).Body.String()
	if !strings.Contains(empty, "There is no folder in it.") {
		t.Errorf("an empty folder says %s", empty)
	}

	// The message takes the place of the folders, and the next try is possible.
	a.listed = errUnreachable
	failed := askFor(h.FolderTree, "", routes.SetupFolderTree("/storage/games", 0))
	if failed.Code != http.StatusConflict || !strings.Contains(failed.Body.String(), "does not answer") || !strings.Contains(failed.Body.String(), "data-again") {
		t.Errorf("a share that is gone: %d %s", failed.Code, failed.Body)
	}
}

func TestTreeNotes(t *testing.T) {
	tr := &tree{
		names:    map[string]string{"ps5": "PS5", "ps4": "PS4"},
		kinds:    map[string]collection.Kind{"ps5": collection.Archive, "ps4": collection.Archive},
		excluded: []string{"/storage/movies"}, broken: map[string]bool{"/storage/secret": true}, root: "/storage",
	}
	seen := &storage.Totals{Bytes: 1, Files: 1}
	for want, n := range map[string]storage.Node{
		"PS5":                    {Path: "/storage/a", Facts: storage.Facts{Totals: seen, Collection: "ps5"}},
		"PS5, parts in PS4":      {Path: "/storage/a", Facts: storage.Facts{Totals: seen, Collection: "ps5", CollectionsInside: []string{"ps4"}}},
		"parts in PS5, PS4":      {Path: "/storage/a", Facts: storage.Facts{Totals: seen, CollectionsInside: []string{"ps5", "ps4"}}},
		"left out":               {Path: "/storage/movies/old", Facts: storage.Facts{Totals: seen}},
		"left out, parts in PS5": {Path: "/storage/movies", Facts: storage.Facts{Totals: seen, CollectionsInside: []string{"ps5"}}},
		"cannot be read":         {Path: "/storage/secret"},
		"not scanned":            {Path: "/storage/a/b/c"},
		"no collection":          {Path: "/storage/a/b/c/d"}, // too far down to have a size
	} {
		if got := tr.item(n); got.Note != want {
			t.Errorf("%s says %q, want %q", n.Path, got.Note, want)
		}
	}
}

func TestFolderChosenAsksForTheFolder(t *testing.T) {
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall)})
	q := url.Values{"folder": {" " + recordings + "/ "}, "to": {"ps5"}, "include_subfolders": {"false", "true"}}
	rec := askFor(h.FolderChosen, chosenID, routes.SetupFolderChosen()+"?"+q.Encode())
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, "Add to PS5") || !strings.Contains(body, `name="include_subfolders" value="true" checked`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	if rec := askFor(h.FolderChosen, chosenID, routes.SetupFolderChosen()+"?folder=/storage/none"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `id="`+chosenID+`"`) {
		t.Errorf("a folder that is gone: %d %s", rec.Code, rec.Body)
	}
}

// What the buttons of the page open is the dialog that begins with it.
func TestGuessesLeadToTheDialog(t *testing.T) {
	a := fixture.Open(fixture.FreshInstall)
	changes, err := a.Changes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all, _ := a.Collections(t.Context())
	s, _ := a.Suggestions(t.Context())
	known, _ := a.Storage(t.Context())
	vm := newDataUndecided(changes, all, nil, s, known.Mounts)
	if len(vm.Rows) != 4 {
		t.Fatalf("%d rows, want 4", len(vm.Rows))
	}
	for _, row := range vm.Rows {
		cloud := row.Path == "/storage/cloud"
		if (row.Scan != nil) != cloud || row.Guess == "" || row.Choose.URL != routes.SetupFoldersWith(routes.FoldersView{Folder: row.Path}) {
			t.Errorf("%s: %+v", row.Path, row)
		}
	}
	if bare := newDataUndecided(&collection.NASChanges{}, nil, nil, &collection.Suggestions{}, nil); !strings.Contains(bare.None, "when the first scan has ended") {
		t.Errorf("before the first scan it says %q", bare.None)
	}
}
