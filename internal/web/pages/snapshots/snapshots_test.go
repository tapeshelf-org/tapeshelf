package snapshots

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// broken is the sample data without the tapes.
type broken struct{ *fixture.App }

func (broken) Tapes(context.Context) ([]library.Tape, error) {
	return nil, errors.New("disk I/O error")
}

type source interface {
	App
	sse.App
	StillAllowed(context.Context) error
}

// get asks for the page with the rest of an address, such as "projects-docs/snapshots".
func get(t *testing.T, a source, address string) *httptest.ResponseRecorder {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/snapshots", h.Page)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/collections/"+address, nil))
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios[:2] { // Migration has the same snapshots as Everyday
		rec := get(t, fixture.Open(s), "projects-docs/snapshots")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		golden.Check(t, "page-"+string(s), templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
	for _, tt := range []struct {
		address, want string
		status        int
	}{
		{"projects-docs/snapshots?as_of=2026-06-30T01:00:00Z", `value="2026-06-30T01:00:00Z" selected`, 200},
		{"projects-docs/snapshots?as_of=nonsense", "Jun 30, 2026", 200},
		{"ps5/snapshots", "PS5 is not a collection of snapshots.", 404},
		{"nothing/snapshots", "There is no collection", 404},
	} {
		if rec := get(t, fixture.Open(fixture.Everyday), tt.address); rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%s: status %d, want %d with %s:\n%s", tt.address, rec.Code, tt.status, tt.want, rec.Body)
		}
	}
	if rec := get(t, broken{fixture.Open(fixture.Everyday)}, "projects-docs/snapshots"); rec.Code != 500 || strings.Contains(rec.Body.String(), "I/O") {
		t.Errorf("without the tapes: %d %s", rec.Code, rec.Body)
	}
}

// taking records which snapshots somebody wants now.
type taking struct {
	*fixture.App
	of  []string
	err error
}

func (a *taking) TakeSnapshot(_ context.Context, id string) (*job.Job, error) {
	a.of = append(a.of, id)
	return nil, a.err
}

func TestTake(t *testing.T) {
	a := &taking{App: fixture.Open(fixture.Everyday)}
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	h := New(rd, live, a, func() time.Time { return golden.Now })
	live.Add("overview-collections", access.Read, func(context.Context) (templ.Component, error) {
		return templ.Raw(`<section id="overview-collections"></section>`), nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /collections/{id}/snapshot", h.Take)
	for _, tt := range []struct {
		target string
		err    error
		status int
		want   string
	}{
		{"div#snapshots-changed", nil, 200, `<div id="snapshots-changed" hidden></div>`},
		{"section#overview-collections", nil, 200, `<section id="overview-collections"></section>`},
		{"section#overview-collections", fault.New(fault.Conflict, "Job 62 takes one."), 409, `<hx-partial hx-target="#overview-collections-error"`},
	} {
		a.of, a.err = nil, tt.err
		r := httptest.NewRequest(http.MethodPost, "/collections/projects-docs/snapshot", nil)
		r.Header.Set("HX-Target", tt.target)
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
		if body := rec.Body.String(); rec.Code != tt.status || !strings.HasPrefix(body, tt.want) || tt.err != nil && !strings.Contains(body, "Job 62 takes one.") || !slices.Equal(a.of, []string{"projects-docs"}) {
			t.Errorf("%s: %d %s, and %q was asked for", tt.target, rec.Code, body, a.of)
		}
	}
}

// docs is a collection with two folders. Each of its tapes has room for 1000 GB.
func docs(set collection.SnapshotSettings) *collection.Collection {
	return &collection.Collection{
		ID: "docs", Name: "Docs", LabelName: "Docs", Kind: collection.Snapshot, Copies: 1, Settings: collection.Settings{Snapshot: &set},
		Folders: []collection.Folder{{Path: "/storage/a"}, {Path: "/storage/b"}}, Volumes: []library.Volume{{Number: 1}},
	}
}

func tapeWith(id string, volume int, used int64, place string) library.Tape {
	return library.Tape{ID: id, Name: "Docs Vol. 1", Volume: volume, Place: place, Usage: tape.Usage{Capacity: 1000e9, Free: (1000 - used) * 1e9}}
}

var places = []library.Place{{ID: "home", Name: "Home", HasDrive: true}, {ID: "office", Name: "Office"}}

func snapshot(id int64, tape string, month time.Month, gb int64, full bool) app.Snapshot {
	return app.Snapshot{ID: id, Tape: tape, TakenAt: time.Date(2026, month, 1, 2, 0, 0, 0, golden.Now.Location()), Full: full, SizeBytes: gb * 1e9, Files: 1000, Changed: 1, New: 2, Deleted: 3}
}

// Two volumes, the first of which also has a copy, which is a chain of its own.
func TestChains(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 1, Mode: "incremental"})
	c.Copies, c.CopyPlaces = 2, []string{"office"}
	all := app.Snapshots{
		Taken: []app.Snapshot{
			snapshot(7, "T003", time.December, 400, true),
			snapshot(6, "T102", time.November, 10, false), snapshot(5, "T001", time.November, 20, false),
			snapshot(4, "T001", time.October, 30, false), snapshot(3, "T001", time.September, 10, false),
			snapshot(2, "T102", time.August, 300, true), snapshot(1, "T001", time.August, 300, true),
		},
		Next: &app.NextSnapshot{At: time.Date(2027, time.January, 1, 2, 0, 0, 0, golden.Now.Location()), SizeBytes: 100e9}, EachBytes: 100e9, Room: 6,
	}
	tapes := []library.Tape{tapeWith("T001", 1, 360, "home"), tapeWith("T003", 2, 400, "home"), tapeWith("T009", 1, 400, "home"), tapeWith("T102", 1, 310, "office")}
	vm := newPage(c, all, tapes, places, "", golden.Now)
	var got []string
	for _, chain := range vm.Chains {
		got = append(got, chain.Tape)
		if (chain.Pace != "") != (chain.Tape == "T003") {
			t.Errorf("%s says %q about the next one", chain.Tape, chain.Pace)
		}
	}
	if strings.Join(got, " ") != "T003 T001 T102" {
		t.Errorf("the chains are %v", got)
	}
	if vm.Chains[0].NextVolume != "Docs Vol. 3" || !strings.Contains(vm.Chains[0].Pace, "6 more snapshots, roughly 6 months") {
		t.Errorf("the pace is %q %q", vm.Chains[0].Pace, vm.Chains[0].NextVolume)
	}
	first := vm.Chains[1]
	if want := (PartVM{PartChanges, "31.00%", "3.00%", "Changes, Oct 1 · 30 GB"}); len(first.Parts) != 4 || first.Parts[2] != want {
		t.Errorf("the parts are %+v", first.Parts)
	}
	if len(first.Legend) != 2 || first.Legend[1].Text != "Changes, 3 from Sep 1 to Nov 1 · about 20 GB each" {
		t.Errorf("the legend is %+v", first.Legend)
	}
	if vm.Risk != "" || vm.Settings.Copies != "2 · also at Office" || vm.Restore.Button != "Restore" || vm.Restore.AsOf[1].Label != "Nov 1, 2026 · T102" {
		t.Errorf("with two copies: %q, %q, %+v", vm.Risk, vm.Settings.Copies, vm.Restore)
	}
	golden.Check(t, "content-three-chains", Content(vm))
}

func TestOneChain(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 6, Mode: "full"})
	tapes := []library.Tape{tapeWith("T001", 1, 800, "home")}
	all := app.Snapshots{
		Taken: []app.Snapshot{snapshot(2, "T001", time.July, 400, true), snapshot(1, "T001", time.January, 400, true)},
		Next:  &app.NextSnapshot{At: golden.Now.AddDate(0, 0, 12), SizeBytes: 400e9}, EachBytes: 400e9,
	}
	vm := newPage(c, all, tapes, places[:1], "", golden.Now)
	chain := vm.Chains[0]
	if len(chain.Parts) != 2 || !strings.HasPrefix(chain.Pace, "The next snapshot does not fit") || chain.Legend[0].Text != "Full copies, Jan 1 and Jul 1 · about 400 GB each" {
		t.Errorf("a tape without room: %+v", chain)
	}
	if vm.Settings.Write != "a full copy every time" || vm.Settings.Every != "every 6 months" || !strings.HasSuffix(vm.Risk, "to a second chain.") || !strings.Contains(vm.Risk, "all 2 snapshots") {
		t.Errorf("the settings are %+v, the risk is %q", vm.Settings, vm.Risk)
	}

	all = app.Snapshots{Taken: all.Taken[1:]}
	vm = newPage(c, all, tapes, places, "", golden.Now)
	if vm.Chains[0].Pace != "" || !strings.Contains(vm.Risk, "its snapshot goes with it") || vm.Chains[0].Legend[0].Text != "Full copy, Jan 1 · 400 GB" {
		t.Errorf("one snapshot and nothing scheduled: %+v, %q", vm.Chains[0], vm.Risk)
	}

	// Without a schedule, the last changes say how many more there is room for.
	all = app.Snapshots{Taken: []app.Snapshot{snapshot(2, "T001", time.July, 10, false), snapshot(1, "T001", time.January, 400, true)}, EachBytes: 10e9, Room: 59}
	all.Taken[0].LeftOut = 4
	chain = newPage(c, all, tapes, places, "", golden.Now).Chains[0]
	if len(chain.Parts) != 2 || len(chain.Legend) != 2 || !strings.Contains(chain.Pace, "about 59 more snapshots, roughly 30 years") || chain.NextVolume != "Docs Vol. 2" {
		t.Errorf("with changes and nothing scheduled: %+v", chain)
	}
	if got := chain.Rows[0].Files; got != "1,000 files, without 4 that changed meanwhile" {
		t.Errorf("a snapshot without some files has %q", got)
	}
	all.Room = 1000
	if chain = newPage(c, all, tapes, places, "", golden.Now).Chains[0]; !strings.Contains(chain.Pace, "room for more than 100 more snapshots. When") {
		t.Errorf("with room for a thousand: %q", chain.Pace)
	}

	c.Volumes = nil
	if vm := newPage(c, app.Snapshots{}, nil, places, "", golden.Now); vm.Empty == "" || vm.EmptyJobs || len(vm.Chains) > 0 || vm.Risk != "" {
		t.Errorf("a collection whose first snapshot has not begun: %+v", vm)
	}
}

func TestSpan(t *testing.T) {
	for months, want := range map[int]string{1: "1 month", 11: "11 months", 12: "1 year", 17: "1 year", 18: "2 years", 108: "9 years"} {
		if got := span(months); got != want {
			t.Errorf("%d months are %q, want %q", months, got, want)
		}
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	body := get(t, fixture.Open(fixture.Everyday), "projects-docs/snapshots").Body.String()
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}
