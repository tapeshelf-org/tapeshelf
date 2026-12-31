package setup

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// dataApp is the sample household, in which a test changes what it is about.
type dataApp struct {
	*fixture.App
	nodes  map[string][]storage.Node // in place of the tree
	listed error
	none   bool // no collection, no mount and no scan
	// unscanned means that PS5 is newer than the last scan.
	unscanned bool
	status    *scan.Status
	// suggested and refuses are what the methods about suggestions answer, and asked is
	// what they were called with.
	suggested *collection.Suggestions
	refuses   error
	asked     []string
	started   []scan.Options
}

func (a *dataApp) StorageTree(ctx context.Context, path string) ([]storage.Node, error) {
	if path != "" && a.listed != nil {
		return nil, a.listed
	}
	if a.none {
		return nil, nil
	}
	if a.nodes != nil {
		return a.nodes[path], nil
	}
	return a.App.StorageTree(ctx, path)
}

func (a *dataApp) Storage(ctx context.Context) (app.Storage, error) {
	if a.none {
		return app.Storage{}, nil
	}
	return a.App.Storage(ctx)
}

func (a *dataApp) Collections(ctx context.Context) ([]collection.Collection, error) {
	if a.none {
		return nil, nil
	}
	all, err := a.App.Collections(ctx)
	for i := range all {
		if a.unscanned && all[i].ID == "ps5" {
			all[i].Folders = []collection.Folder{{Path: "/storage/games/ps5"}}
		}
	}
	return all, err
}

func (a *dataApp) Changes(ctx context.Context) (*collection.NASChanges, error) {
	if a.none {
		return &collection.NASChanges{}, nil
	}
	return a.App.Changes(ctx)
}

func (a *dataApp) Exclusions(ctx context.Context) (*app.Exclusions, error) {
	if a.none {
		return &app.Exclusions{}, nil
	}
	return a.App.Exclusions(ctx)
}

func (a *dataApp) Suggestions(ctx context.Context) (*collection.Suggestions, error) {
	if a.suggested != nil {
		return a.suggested, nil
	}
	if a.none {
		return &collection.Suggestions{}, nil
	}
	return a.App.Suggestions(ctx)
}

func (a *dataApp) Scan(ctx context.Context) (scan.Status, error) {
	if a.status != nil {
		return *a.status, nil
	}
	if a.none {
		return scan.Status{State: scan.Idle}, nil
	}
	return a.App.Scan(ctx)
}

func (a *dataApp) StartScan(_ context.Context, o scan.Options) (scan.Status, error) {
	a.started = append(a.started, o)
	return scan.Status{}, nil
}

func (a *dataApp) AcceptSuggestion(_ context.Context, id string) (*collection.Collection, bool, error) {
	a.asked = append(a.asked, "accept "+id)
	return &collection.Collection{}, true, a.refuses
}

func (a *dataApp) UndoSuggestion(_ context.Context, id string) error {
	a.asked = append(a.asked, "undo "+id)
	return a.refuses
}

func evening() time.Time { return time.Date(2026, time.December, 18, 19, 50, 0, 0, time.UTC) }

func newDataHandler(a *dataApp) *DataHandler {
	rd, live := newLive(a.App)
	collections.AddLeftOut(live, a, evening)
	return NewData(rd, live, a, collections.NewChooser(rd, live, a, evening), evening)
}

func TestDataPage(t *testing.T) {
	all := []string{scanID, collectionsID, dataUndecidedID, leftID, collections.PlacesID, collections.ChooserPlaceID}
	for _, s := range fixture.Scenarios {
		h := newDataHandler(&dataApp{App: fixture.Open(s)})
		checkPage(t, "data-page-"+string(s), ask(h.Page, "GET", routes.SetupData()), all...)
	}
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall), none: true})
	checkPage(t, "data-page-nothing", ask(h.Page, "GET", routes.SetupData()), all...)
}

func TestDataScan(t *testing.T) {
	mounts := []storage.Mount{{Path: "/storage/games", Kind: storage.Network}, {Path: "/storage/docs", Kind: storage.Local}}
	begun, ended := evening().Add(-10*time.Minute), evening().Add(-4*time.Minute)
	found := catalog.Amount{Files: 120_000, Bytes: 4e12}
	problem := func(i int) scan.Problem {
		return scan.Problem{Path: fmt.Sprintf("/storage/games/%d", i), Reason: scan.Forbidden, Message: fmt.Sprintf("tapeshelf is not allowed to read /storage/games/%d.", i)}
	}
	for _, tt := range []struct {
		name   string
		mounts []storage.Mount
		status scan.Status
	}{
		{"never", mounts, scan.Status{State: scan.Idle}},
		{"first", mounts, scan.Status{State: scan.Walking, StartedAt: &begun, Report: scan.Report{Found: found}}},
		{"again", mounts, scan.Status{State: scan.Walking, StartedAt: &begun, WaitsForJob: 57, Report: scan.Report{Found: found, Expected: 240_000}}},
		{"quiet", mounts, scan.Status{State: scan.Walking, StartedAt: &begun, Folder: "/storage/games/retro", QuietSince: new(evening().Add(-3 * time.Minute)), Report: scan.Report{Found: found}}},
		{"reading", mounts, scan.Status{State: scan.Reading, StartedAt: &begun, Folder: "/storage/games/ps5", Report: scan.Report{Found: found, Expected: 240_000, ToRead: catalog.Amount{Files: 12, Bytes: 9e9}, Read: catalog.Amount{Files: 3, Bytes: 4e9}}}},
		{"stopped", mounts, scan.Status{State: scan.Idle, StartedAt: &begun, FinishedAt: &ended, Report: scan.Report{Result: scan.Cancelled, Found: found}}},
		{"problems", mounts, scan.Status{State: scan.Idle, StartedAt: &begun, FinishedAt: &ended, Report: scan.Report{
			Result: scan.Incomplete, Found: found, Problems: []scan.Problem{problem(1), problem(2), problem(3), problem(4), problem(5), problem(6)}, MoreProblems: 3,
		}}},
		{"no-mount", nil, scan.Status{State: scan.Idle}},
	} {
		html := check(t, "data-scan-"+tt.name, DataScan(newDataScan(tt.status, tt.mounts, evening())))
		if tt.status.State != scan.Idle && strings.Contains(strings.SplitAfter(html, "</p>")[0], "120,000") {
			t.Errorf("%s: a screen reader reads out a number that changes every second", tt.name)
		}
	}
}

// Who may only look sees the same as everybody, and nothing to press that would be refused.
// The controls of a collection are in a fieldset that is disabled as a whole.
func TestDataForReaders(t *testing.T) {
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall), unscanned: true, suggested: suggested()})
	for name, address := range map[string]string{"page": routes.SetupData(), "dialog": routes.ChooseFolders(routes.SetupData(), routes.FoldersToNew)} {
		rec := ask(func(w http.ResponseWriter, r *http.Request) {
			h.Page(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" })))
		}, "GET", address)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "PS5") || !strings.Contains(body, "Films &amp; games") {
			t.Fatalf("%s: %d %s", name, rec.Code, body)
		}
		for _, action := range []string{`hx-method="p`, `hx-method="d`, "hx-post", "hx-put", "hx-patch", "hx-delete", copy.DataScanNow} {
			if strings.Contains(body, action) {
				t.Errorf("%s: the page has %s", name, action)
			}
		}
		if forms, off := strings.Count(body, `<fieldset class="quick"`), strings.Count(body, `<fieldset class="quick" disabled>`); forms == 0 || forms != off {
			t.Errorf("%s: %d of %d cards can be changed", name, forms-off, forms)
		}
	}
}

// A collection that was made after the scan has no numbers. Then the button is the way to get
// them, and not only a repetition.
func TestDataScanWithoutAFolder(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
	ended := evening()
	a.status = &scan.Status{State: scan.Idle, StartedAt: &ended, FinishedAt: &ended, Report: scan.Report{Result: scan.Complete}}
	page := func() string {
		t.Helper()
		c, err := newDataHandler(a).scan(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var html strings.Builder
		if err := c.Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		return html.String()
	}
	if got := page(); strings.Contains(got, "No scan has gone through") || strings.Contains(got, copy.DataScanNow) {
		t.Errorf("with a complete scan it says\n%s", got)
	}
	a.unscanned = true
	if got := page(); !strings.Contains(got, "No scan has gone through all folders of PS5") || !strings.Contains(got, copy.DataScanNow) {
		t.Errorf("with a new folder it says\n%s", got)
	}
}

// The folders of collections are counted while a scan runs, so a size is not the last word.
func TestCollectionsDuringAScan(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall), status: &scan.Status{State: scan.Walking, StartedAt: new(evening())}}
	c, err := newDataHandler(a).collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var html strings.Builder
	if err := c.Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html.String(), "4.10 TB so far") {
		t.Error("PS5 does not say that its size can still grow")
	}
}

func TestCountsAreLoadedAgainOnlyForAnotherState(t *testing.T) {
	ended := evening()
	c := collection.Collection{ID: "ps5", Version: 3, Folders: []collection.Folder{{ID: 1}}}
	status := scan.Status{FinishedAt: &ended}
	first := countsKey(c, status)
	if again := countsKey(c, status); again != first {
		t.Errorf("the same state has the keys %s and %s", first, again)
	}
	later := ended.Add(time.Hour)
	changed, folders := c, c
	changed.Version = 4
	folders.Folders = []collection.Folder{{ID: 1}, {ID: 2}}
	for what, key := range map[string]string{
		"a change": countsKey(changed, status), "a folder": countsKey(folders, status), "a scan": countsKey(c, scan.Status{FinishedAt: &later}),
	} {
		if key == first || !strings.HasPrefix(key, "ps5.") {
			t.Errorf("after %s the key is %s, and was %s", what, key, first)
		}
	}
}

// send asks an action of the page, as a button in the fragment target.
func send(h http.HandlerFunc, method, target string, fields url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/", strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("HX-Target", "div#"+target)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, r)
	return rec
}

func TestDataActions(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall)}
	h := newDataHandler(a)

	if rec := send(h.StartScan, "POST", scanID, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="`+scanID+`"`) {
		t.Errorf("a scan: %d %s", rec.Code, rec.Body)
	}
	send(h.StartScan, "POST", dataUndecidedID, url.Values{fieldCloud: {"true"}})
	if len(a.started) != 2 || a.started[0].IncludeCloud || !a.started[1].IncludeCloud {
		t.Errorf("the scans were %+v, want the second one with the cloud mounts", a.started)
	}

	if rec := send(h.CancelScan, "POST", scanID, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), scanID+"-error") {
		t.Errorf("a refusal: %d %s", rec.Code, rec.Body)
	}
}

// suggested has one suggestion that can be accepted and one that is.
func suggested() *collection.Suggestions {
	at := evening()
	games := collection.Suggestion{
		ID: "00112233", Name: "Films & games", Kind: collection.Archive, Folders: []string{"/storage/films", "/storage/games"}, Reason: collection.SmallFolders,
		Settings: collection.Settings{Archive: &collection.ArchiveSettings{ItemDepth: 2, PackBelow: 1 << 20, PackMax: 1 << 30, StartVolumeAt: 50e9, FillGaps: true, NewItems: collection.ItemsNow}},
		Facts:    collection.Facts{Amount: catalog.Amount{Files: 1200, Bytes: 340e9}},
	}
	atelier := collection.Suggestion{
		ID: "8899aabb", Name: "Atelier", Kind: collection.Archive, Folders: []string{"/storage/\uf021atelier"}, Reason: collection.Replaced, Settings: games.Settings,
		Facts: collection.Facts{Amount: catalog.Amount{Files: 9000, Bytes: 910e9}, LastQuarter: 6300},
		Apart: []collection.Apart{{Path: "/storage/\uf021atelier/shoots", Bytes: 300e9, Kind: collection.Photos}, {Path: "/storage/\uf021atelier/incoming", Bytes: 250e9}},
	}
	letters := collection.Suggestion{ID: "44556677", Name: "Letters", Kind: collection.Snapshot, Folders: []string{"/storage/docs"}, Reason: collection.OftenChanged,
		Settings: collection.Settings{Snapshot: &collection.SnapshotSettings{EveryMonths: 3, Mode: "incremental"}},
		Facts:    collection.Facts{Amount: catalog.Amount{Files: 100, Bytes: 5e9}, LastQuarter: 62}}
	half := func(path string, bytes int64) collection.FolderGuess {
		return collection.FolderGuess{Path: path, Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive, Suggestion: games.ID, Facts: collection.Facts{Amount: catalog.Amount{Files: 600, Bytes: bytes}}}
	}
	return &collection.Suggestions{
		ScannedAt: &at, New: []collection.Suggestion{atelier, games}, Folders: []collection.FolderGuess{half("/storage/films", 180e9), half("/storage/games", 160e9)},
		Accepted: []collection.AcceptedSuggestion{{Suggestion: letters, Collection: "projects-docs", CanUndo: true}},
	}
}

func TestSuggestionsOnThePage(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall), suggested: suggested()}
	h := newDataHandler(a)
	rec := ask(h.Page, "GET", routes.SetupData())
	checkPage(t, "data-page-suggestions", rec)
	body := rec.Body.String()
	for _, want := range []string{
		"Films &amp; games", "/storage/films", "180 GB", "items 2 levels deep", "files below 1 MB in packs", "a tape starts when 50 GB wait", "each of these small folders would need one of its own",
		"Check this first", "/storage/*atelier/shoots (300 GB)", "own as Photos", `aria-label="Leave out, /storage/*atelier/incoming"`, "{&#34;leave_out&#34;:&#34;/storage/\uf021atelier/incoming&#34;}",
		"62 % of the files changed in the last 3 months",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not say %q", want)
		}
	}

	if rec := send(h.Accept, "POST", collectionsID, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="`+collectionsID+`"`) {
		t.Errorf("accept: %d %s", rec.Code, rec.Body)
	}
	if rec := send(h.Undo, "DELETE", collectionsID, nil); rec.Code != http.StatusOK {
		t.Errorf("undo: %d %s", rec.Code, rec.Body)
	}
	if len(a.asked) != 2 || a.asked[0] != "accept " || a.asked[1] != "undo " {
		t.Errorf("asked for %q", a.asked)
	}
	a.refuses = errUnreachable
	if rec := send(h.Accept, "POST", collectionsID, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "/storage/games does not answer.") {
		t.Errorf("a refusal: %d %s", rec.Code, rec.Body)
	}
}

func TestSuggestNote(t *testing.T) {
	at := evening()
	idle, runs := scan.Status{State: scan.Idle, StartedAt: &at}, scan.Status{State: scan.Walking, StartedAt: &at}
	nothing := &collection.Suggestions{ScannedAt: &at, Folders: []collection.FolderGuess{{Reason: collection.Unclear}}}
	for _, tt := range []struct {
		name   string
		s      *collection.Suggestions
		status scan.Status
		want   string
	}{
		{"before the first scan", &collection.Suggestions{}, scan.Status{State: scan.Idle}, copy.SuggestNever},
		{"while it runs", &collection.Suggestions{}, runs, copy.SuggestScanning},
		{"after it was interrupted", &collection.Suggestions{}, idle, copy.SuggestUnfinished},
		{"with suggestions", suggested(), idle, ""},
		{"while the next one runs", suggested(), runs, copy.SuggestOlder},
		{"nothing is clear", nothing, idle, copy.SuggestNothing},
		{"everything has a place", &collection.Suggestions{ScannedAt: &at}, idle, ""},
	} {
		if got := suggestNote(tt.s, tt.status, false); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	if got := suggestNote(nothing, idle, true); got != "" {
		t.Errorf("with a collection it says %q", got)
	}
}

func TestLeftOver(t *testing.T) {
	at := evening()
	folders := func(n int) collection.Unassigned {
		return collection.Unassigned{Folders: make([]collection.UnassignedFolder, n)}
	}
	for _, tt := range []struct {
		changes collection.NASChanges
		want    DataLeftVM
	}{
		{collection.NASChanges{}, DataLeftVM{}},
		{collection.NASChanges{ScannedAt: &at}, DataLeftVM{Text: "Every folder has a place"}},
		{collection.NASChanges{ScannedAt: &at, NotInCollection: folders(1)}, DataLeftVM{"1 folder still undecided", true}},
		{collection.NASChanges{ScannedAt: &at, NotInCollection: folders(4)}, DataLeftVM{"4 folders still undecided", true}},
		{collection.NASChanges{ScannedAt: &at, NotInCollection: collection.Unassigned{Folders: make([]collection.UnassignedFolder, 2), More: 40}}, DataLeftVM{"42 folders still undecided", true}},
		// Nobody can decide anything about files that are in no folder.
		{collection.NASChanges{ScannedAt: &at, NotInCollection: collection.Unassigned{Loose: catalog.Amount{Files: 3}}}, DataLeftVM{Text: "Every folder has a place"}},
	} {
		if got := newDataLeft(&tt.changes); got != tt.want {
			t.Errorf("%+v, want %+v", got, tt.want)
		}
	}
}

var errUnreachable = fault.New(fault.Conflict, "/storage/games does not answer.")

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
		if (row.Scan != nil) != cloud || row.Guess == "" || row.Choose.URL != routes.ChooseFolders(routes.SetupData(), "", row.Path) {
			t.Errorf("%s: %+v", row.Path, row)
		}
	}
	if bare := newDataUndecided(&collection.NASChanges{}, nil, nil, &collection.Suggestions{}, nil); !strings.Contains(bare.None, "when the first scan has ended") {
		t.Errorf("before the first scan it says %q", bare.None)
	}
}

// The step has the dialog of the package collections, also at an address of its own.
func TestDialogOverTheStep(t *testing.T) {
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall)})
	address := routes.ChooseFolders(routes.SetupData(), "family-archive")
	page := ask(h.Page, "GET", address).Body.String()
	for _, want := range []string{"<html", "Add folders to Family archive", `data-page="` + routes.SetupData() + `"`, `id="` + collectionsID + `"`, `id="dialog:` + address + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
}

// The step has what the last scan could not read as well, as Collections has it.
func TestNotReadInTheSetup(t *testing.T) {
	a := &dataApp{App: fixture.Open(fixture.FreshInstall), status: &scan.Status{State: scan.Idle, Report: scan.Report{
		Result: scan.Complete, NotRead: []scan.NotRead{{Path: "/storage/closed", Reason: scan.Forbidden, At: evening()}},
	}}}
	c, err := newDataHandler(a).undecided(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var html strings.Builder
	if err := c.Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html.String(), "1 folder could not be read") || !strings.Contains(html.String(), "/storage/closed") {
		t.Errorf("the box is %s", &html)
	}
}
