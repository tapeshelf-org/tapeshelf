package photos

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	previewing "github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// broken is the sample data without the tapes and the photos.
type broken struct{ *fixture.App }

func (broken) Tapes(context.Context) ([]library.Tape, error) {
	return nil, errors.New("disk I/O error")
}
func (broken) PhotoMonths(context.Context, string, app.PhotoFilter) ([]app.PhotoMonth, error) {
	return nil, errors.New("disk I/O error")
}

type source interface {
	App
	sse.App
	StillAllowed(context.Context) error
}

func get(t *testing.T, a source, address string) *httptest.ResponseRecorder {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/photos", h.Page)
	mux.HandleFunc("GET /collections/{id}/photos/months", h.Months)
	mux.HandleFunc("GET /collections/{id}/photos/files", h.Files)
	mux.HandleFunc("GET /previews/{id}", h.Preview)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, address, nil))
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios[:2] { // Migration has the same photos as Everyday
		rec := get(t, fixture.Open(s), "/collections/photos/photos")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		golden.Check(t, "page-"+string(s), templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
	for _, tt := range []struct {
		address, want string
		status        int
	}{
		{"photos/photos?tape=T005", `<option value="T005" selected>T005 · Photos Vol. 2</option>`, 200},
		{"photos/photos?tape=T999", `<option value="" selected>All tapes</option>`, 200},
		{"photos/photos?size=large", `<option value="large" selected>`, 200},
		{"photos/photos?q=%22%3E", `name="q" value="&#34;&gt;"`, 200},
		{"ps5/photos", "PS5 is not a collection of photos.", 404},
		{"nothing/photos", "There is no collection", 404},
	} {
		if rec := get(t, fixture.Open(fixture.Everyday), "/collections/"+tt.address); rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%s: status %d, want %d with %s:\n%s", tt.address, rec.Code, tt.status, tt.want, rec.Body)
		}
	}
	for _, address := range []string{"", "/months"} {
		rec := get(t, broken{fixture.Open(fixture.Everyday)}, "/collections/photos/photos"+address)
		if rec.Code != 500 || strings.Contains(rec.Body.String(), "I/O") {
			t.Errorf("%s of a broken catalog: %d %s", address, rec.Code, rec.Body)
		}
	}
}

// The lists have the names that docs/api.md gives them.
func TestJSON(t *testing.T) {
	a := fixture.Open(fixture.Everyday)
	ask := func(address string, into any) {
		t.Helper()
		rec := get(t, a, "/collections/photos/photos"+address)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s: status %d: %s", address, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	var months []map[string]any
	ask("/months?q=2019%2F12", &months)
	if len(months) != 1 || months[0]["month"] != "2019-12" || months[0]["tape"] != "T003" || months[0]["files"] != 412. || months[0]["previews"] != "local" || months[0]["size_bytes"].(float64) <= 0 {
		t.Errorf("the months are %v", months)
	}
	ask("/months?q=nothing-like-this", &months)
	if months == nil || len(months) != 0 {
		t.Errorf("without a photo: %v", months)
	}

	type answer struct {
		Items []struct {
			File    map[string]any
			Preview map[string]any
		}
		NextCursor *string `json:"next_cursor"`
	}
	var first, second, rest answer
	ask("/files?month=2019-12&tape=T003&limit=10", &first)
	if len(first.Items) != 10 || first.NextCursor == nil {
		t.Fatalf("the first page has %d photos", len(first.Items))
	}
	video := first.Items[3]
	meta, _ := video.File["meta"].(map[string]any)
	if video.File["path"] != "/storage/photos/2019/12/MOV_3997.MP4" || meta["duration_seconds"].(float64) <= 0 || !strings.HasPrefix(meta["taken_at"].(string), "2019-12-") ||
		video.File["nas_status"] != "present" || video.File["tape_status"] != "on_tape" || video.Preview["available"] != "local" {
		t.Errorf("the video is %v", video)
	}
	ask("/files?month=2019-12&tape=T003&limit=410&cursor="+url.QueryEscape(*first.NextCursor), &second)
	if len(second.Items) != 402 || second.NextCursor != nil || second.Items[0].File["id"] == first.Items[9].File["id"] {
		t.Errorf("the second page has %d photos", len(second.Items))
	}
	ask("/files?month=2014-03&limit=1", &rest)
	if p := rest.Items[0].Preview; p["url"] != "" || p["available"] != "on_tape" {
		t.Errorf("an old preview is %v", p)
	}

	picture := get(t, a, video.Preview["url"].(string))
	if picture.Code != 200 || picture.Header().Get("Content-Type") != "image/jpeg" || http.DetectContentType(picture.Body.Bytes()) != "image/jpeg" {
		t.Errorf("the preview: status %d, %v", picture.Code, picture.Header())
	}
	for address, want := range map[string]string{
		"/previews/7":                                    `"message":"There is no file with the number 7."`,
		"/previews/something":                            `"code":"not_found"`,
		"/collections/ps5/photos/months":                 `"message":"PS5 is not a collection of photos."`,
		"/collections/ps5/photos/files":                  `"code":"not_found"`,
		"/collections/photos/photos/files?cursor=broken": `"error"`,
	} {
		if rec := get(t, a, address); rec.Code < 400 || rec.Code >= 500 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: status %d, want %s: %s", address, rec.Code, want, rec.Body)
		}
	}
}

func someData() data {
	d := data{
		collection: &collection.Collection{
			ID: "trips", Name: "Trips", Kind: collection.Photos, Folders: []collection.Folder{{Path: "/storage/trips/"}},
			Settings: collection.Settings{Photos: &collection.PhotoSettings{PreviewPx: 96, KeepLocal: "5y", SaveGPS: true}, Archive: &collection.ArchiveSettings{StartVolumeAt: 100e9}},
		},
		tapes:  []library.Tape{{ID: "T002", Name: "Trips Vol. 1", Place: "home"}},
		places: []library.Place{{ID: "home", Name: "Home"}},
	}
	d.collection.Statistics.Files, d.collection.Statistics.Bytes, d.collection.Statistics.WaitingBytes = 1, 5e6, 5e6
	return d
}

func TestNewPage(t *testing.T) {
	d := someData()
	vm := newPage(d, nil, golden.Now)
	if !vm.Empty || vm.Intro != "" || vm.Previews.Here != "none yet" || vm.Previews.OnTape != "" || vm.Previews.Delete.URL != "" || vm.Previews.GPS != "saved" || vm.Previews.Size != "96 px" {
		t.Errorf("without photos: %+v", vm)
	}

	d.months = []app.PhotoMonth{{Month: "2026-02", Files: 1, Previews: app.PreviewLocal}}
	vm = newPage(d, nil, golden.Now)
	if vm.Empty || vm.Intro != "5.0 MB · 1 photo or video · 2026 · find what you need by looking. Nothing is on tape yet." || len(vm.Filter.Tapes) != 1 || vm.Grid.Data.Root != "/storage/trips/" {
		t.Errorf("one photo that waits: %+v", vm)
	}
	if vm.Grid.Data.Texts.Waits != "waits for 100 GB" {
		t.Errorf("the photo says %q", vm.Grid.Data.Texts.Waits)
	}

	d.months = append(d.months, app.PhotoMonth{Month: "2012-02", Tape: "T002", Files: 9, Previews: app.PreviewOnTape}, app.PhotoMonth{Month: "2012-01", Tape: "T002", Files: 3, Previews: app.PreviewOnTape}, app.PhotoMonth{Tape: "T002", Files: 1})
	d.catalog.Previews = []previewing.Usage{{Collection: "trips", Bytes: 2e6}}
	d.collection.Folders = append(d.collection.Folders, collection.Folder{Path: "/storage/more"})
	vm = newPage(d, url.Values{"tape": {"none"}}, golden.Now)
	if !strings.Contains(vm.Intro, "2012–2026 · 13 more only on tape") {
		t.Errorf("the introduction is %q", vm.Intro)
	}
	if want := []GridTape{{"T002", "Trips Vol. 1", "Home"}}; !slices.Equal(vm.Grid.Data.Tapes, want) || vm.Grid.Data.Root != "" {
		t.Errorf("the grid has %+v", vm.Grid.Data)
	}
	if want := (OptionVM{"none", "Not on tape yet", true}); len(vm.Filter.Tapes) != 3 || vm.Filter.Tapes[2] != want || vm.Filter.Tapes[0].Selected {
		t.Errorf("the tapes in the filter are %+v", vm.Filter.Tapes)
	}
	if len(vm.Grid.Load) != 1 || vm.Grid.Load[0].Action.Value != "T002" || !strings.HasPrefix(vm.Grid.Data.Texts.OnTape, "Previews older than 5 years are only on {tape}") {
		t.Errorf("the previews on the tape: %+v, %q", vm.Grid.Load, vm.Grid.Data.Texts.OnTape)
	}
	if vm.Previews.Here != "2.0 MB · 2026" || vm.Previews.OnTape != "T002" || vm.Previews.Delete.URL == "" {
		t.Errorf("the previews: %+v", vm.Previews)
	}
}

func TestWaitsFor(t *testing.T) {
	full := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Tape: "T004"}}}
	open := library.Volume{Number: 2, State: library.VolumeOpen, Copies: []library.Copy{{Tape: "T005"}}}
	for _, tt := range []struct {
		name    string
		volumes []library.Volume
		waiting int64
		want    string
	}{
		{"too little", nil, 5e9, "waits for 100 GB"},
		{"enough, and nothing planned", nil, 100e9, ""},
		{"the last volume is full", []library.Volume{full}, 5e9, "waits for 100 GB"},
		{"the last volume is open", []library.Volume{full, open}, 5e9, "goes to T005"},
	} {
		c := someData().collection
		c.Volumes, c.Statistics.WaitingBytes = tt.volumes, tt.waiting
		if got := waitsFor(c); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A misspelt class does nothing in a browser. Those that the script sets count too.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../static/photogrid.js")
	if err != nil {
		t.Fatal(err)
	}
	var classes []string
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(get(t, fixture.Open(fixture.Everyday), "/collections/photos/photos").Body.String(), -1) {
		classes = append(classes, strings.Fields(m[1])...)
	}
	for _, m := range regexp.MustCompile(`create\("\w+", "([\w-]+)"`).FindAllStringSubmatch(string(script), -1) {
		classes = append(classes, m[1])
	}
	for _, class := range classes {
		if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
			t.Errorf("app.css has no rule for .%s", class)
		}
	}
}
