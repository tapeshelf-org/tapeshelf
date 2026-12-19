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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// dataApp is the sample household, in which a test changes what it is about.
type dataApp struct {
	*fixture.App
	nodes   map[string][]storage.Node // in place of the tree
	listed  error
	none    bool // no collection, no mount and no scan
	status  *scan.Status
	started []scan.Options
	made    []collection.NewFolder
	set     collection.Changes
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
	return a.App.Collections(ctx)
}

func (a *dataApp) Changes(ctx context.Context) (*collection.NASChanges, error) {
	if a.none {
		return &collection.NASChanges{}, nil
	}
	return a.App.Changes(ctx)
}

func (a *dataApp) Exclusions(ctx context.Context) ([]string, error) {
	if a.none {
		return nil, nil
	}
	return a.App.Exclusions(ctx)
}

func (a *dataApp) Suggestions(ctx context.Context) (app.Suggestions, error) {
	if a.none {
		return app.Suggestions{}, nil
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

func (a *dataApp) CreateCollection(_ context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error) {
	a.set, a.made = set, folders
	return &collection.Collection{}, nil
}

func evening() time.Time { return time.Date(2026, time.December, 18, 19, 50, 0, 0, time.UTC) }

func newDataHandler(a *dataApp) *DataHandler {
	rd, live := newLive(a.App)
	return NewData(rd, live, a, evening)
}

func TestDataPage(t *testing.T) {
	all := []string{scanID, collectionsID, dataUndecidedID, leftID, foldersPlaceID}
	for _, s := range fixture.Scenarios {
		h := newDataHandler(&dataApp{App: fixture.Open(s)})
		checkPage(t, "data-page-"+string(s), ask(h.Page, "GET", routes.SetupData()), all...)
	}
	h := newDataHandler(&dataApp{App: fixture.Open(fixture.FreshInstall), none: true})
	rec := ask(h.Page, "GET", routes.SetupData())
	checkPage(t, "data-page-nothing", rec, all...)
	if strings.Contains(rec.Body.String(), "suggest") {
		t.Error("the page speaks of suggestions, and there are none")
	}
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
		{"reading", mounts, scan.Status{State: scan.Reading, StartedAt: &begun, Report: scan.Report{Found: found, Expected: 240_000}}},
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

	rec := send(h.Create, "POST", chosenID, url.Values{
		fieldFolder: {"/storage/cloud"}, fieldName: {"Cloud"}, fieldKind: {"snapshot"}, fieldInclude: {"false"}, "copies": {"1"},
	})
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" {
		t.Errorf("a new collection: %d, redirect %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	if len(a.made) != 1 || a.made[0] != (collection.NewFolder{Path: "/storage/cloud"}) || *a.set.Name != "Cloud" || *a.set.Kind != collection.Snapshot {
		t.Errorf("created %+v with %+v", a.set, a.made)
	}

	// The sample data refuses the others, and the message has its place in the fragment.
	for target, action := range map[string]http.HandlerFunc{scanID: h.CancelScan, dataUndecidedID: h.LeaveOut} {
		if rec := send(action, "POST", target, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), target+"-error") {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body)
		}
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
	} {
		if got := newDataLeft(&tt.changes); got != tt.want {
			t.Errorf("%+v, want %+v", got, tt.want)
		}
	}
}

var errUnreachable = fault.New(fault.Conflict, "/storage/games does not answer.")
