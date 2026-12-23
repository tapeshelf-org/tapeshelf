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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	previewing "github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// broken is the sample data without the tapes and the photos.
type broken struct{ *fixture.App }

func (broken) Tapes(context.Context) ([]library.Tape, error) {
	return nil, errors.New("disk I/O error")
}
func (broken) PhotoMonths(context.Context, string, app.PhotoFilter, string) (paging.Page[app.PhotoMonth], error) {
	return paging.Page[app.PhotoMonth]{}, errors.New("disk I/O error")
}

type source interface {
	App
	sse.App
	StillAllowed(context.Context) error
}

func get(t *testing.T, a source, address string) *httptest.ResponseRecorder {
	t.Helper()
	return send(t, a, httptest.NewRequest(http.MethodGet, address, nil))
}

func send(t *testing.T, a source, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	h := New(rd, live, a, func() time.Time { return golden.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /frag/{name}", live.ServeFragment)
	mux.HandleFunc("GET /collections/{id}/photos", h.Page)
	mux.HandleFunc("GET /collections/{id}/photos/months", h.Months)
	mux.HandleFunc("GET /collections/{id}/photos/files", h.Files)
	mux.HandleFunc("GET /previews/{id}", h.Preview)
	mux.HandleFunc("GET /collections/{id}/previews/delete", h.AskDelete)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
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
	var counted struct{ Items []map[string]any }
	ask("/months?q=2019%2F12", &counted)
	months := counted.Items
	if len(months) != 1 || months[0]["month"] != "2019-12" || months[0]["tape"] != "T003" || months[0]["files"] != 412. || months[0]["previews"] != "local" || months[0]["size_bytes"].(float64) <= 0 {
		t.Errorf("the months are %v", months)
	}
	counted.Items = nil
	ask("/months?q=nothing-like-this", &counted)
	if counted.Items == nil || len(counted.Items) != 0 {
		t.Errorf("without a photo: %v", counted)
	}

	type answer struct {
		Items []struct {
			Day     string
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
	if video.File["path"] != "/storage/photos/2019/12/MOV_3997.MP4" || meta["duration_seconds"].(float64) <= 0 || !strings.HasPrefix(video.Day, "2019-12-") ||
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
	// The address has the tag of the picture, so the browser never has to ask again.
	if h := picture.Header(); h.Get("Cache-Control") != "private, max-age=31536000, immutable" || h.Get("X-Content-Type-Options") != "nosniff" || len(h.Get("ETag")) < 3 {
		t.Errorf("the preview has the headers %v", h)
	}
	r := httptest.NewRequest(http.MethodGet, strings.Split(video.Preview["url"].(string), "?")[0], nil)
	r.Header.Set("If-None-Match", picture.Header().Get("ETag"))
	if rec := send(t, a, r); rec.Code != 304 || rec.Body.Len() > 0 || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Errorf("a picture that the browser has: status %d, %v", rec.Code, rec.Header())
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

// The text above the grid and the box about the previews follow the collection without the rest
// of the page.
func TestFragments(t *testing.T) {
	a := fixture.Open(fixture.Everyday)
	page := get(t, a, "/collections/photos/photos").Body.String()
	for id, want := range map[string]string{
		"photos-head-photos":     "48,211 photos and videos",
		"photos-previews-photos": `data-photogrid-load="T003"`,
	} {
		rec := get(t, a, "/frag/"+id)
		if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `id="`+id+`"`) || !strings.Contains(body, want) {
			t.Errorf("%s: status %d: %s", id, rec.Code, body)
		}
		if !strings.Contains(page, `id="`+id+`"`) || !strings.Contains(page, id+",") {
			t.Errorf("the page does not have %s, or does not follow it", id)
		}
	}
	for _, id := range []string{"photos-head-nothing", "photos-previews-ps5"} {
		if rec := get(t, a, "/frag/"+id); rec.Code != 404 {
			t.Errorf("%s: status %d: %s", id, rec.Code, rec.Body)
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
	d.collection.Statistics.WaitingBytes = 5e6
	return d
}

func TestNewPage(t *testing.T) {
	d := someData()
	vm := newPage(d, nil, golden.Now)
	if !vm.Empty || vm.Intro != "" || vm.Previews.Here != "none yet" || vm.Previews.OnTape != "" || vm.Previews.Delete.URL != "" || vm.Previews.GPS != "saved" || vm.Previews.Size != "96 px" {
		t.Errorf("without photos: %+v", vm)
	}

	d.months = []app.PhotoMonth{{Month: "2026-02", Files: 1, Bytes: 5e6, Previews: app.PreviewLocal}}
	vm = newPage(d, nil, golden.Now)
	if vm.Empty || vm.Intro != "5.0 MB · 1 photo or video · 2026 · find what you need by looking. Nothing is on tape yet." || len(vm.Filter.Tapes) != 1 || vm.Grid.Data.Root != "/storage/trips/" {
		t.Errorf("one photo that waits: %+v", vm)
	}
	if vm.Grid.Data.Texts.Waits != "waits for 100 GB" {
		t.Errorf("the photo says %q", vm.Grid.Data.Texts.Waits)
	}

	d.months = append(d.months, app.PhotoMonth{Month: "2012-02", Tape: "T002", Files: 9, Gone: 9, Previews: app.PreviewOnTape, PreviewsTape: "T102"}, app.PhotoMonth{Month: "2012-01", Tape: "T002", Files: 3, Gone: 2, Previews: app.PreviewOnTape, PreviewsTape: "T102"})
	d.previews.Usage = []previewing.Usage{{Collection: "trips", Bytes: 2e6}}
	d.collection.Folders = append(d.collection.Folders, collection.Folder{Path: "/storage/more"})
	vm = newPage(d, url.Values{"tape": {"none"}}, golden.Now)
	if !strings.Contains(vm.Intro, "5.0 MB · 2 photos and videos · 2012–2026 · 11 more only on tape") {
		t.Errorf("the introduction is %q", vm.Intro)
	}
	if want := []GridTape{{"T002", "Trips Vol. 1", "Home"}}; !slices.Equal(vm.Grid.Data.Tapes, want) || vm.Grid.Data.Root != "" {
		t.Errorf("the grid has %+v", vm.Grid.Data)
	}
	if want := (OptionVM{"none", "Not on tape yet", true}); len(vm.Filter.Tapes) != 3 || vm.Filter.Tapes[2] != want || vm.Filter.Tapes[0].Selected {
		t.Errorf("the tapes in the filter are %+v", vm.Filter.Tapes)
	}
	if load := vm.Previews.Load; len(load) != 1 || load[0].Tape != "T102" || load[0].Action.Value != "T102" || load[0].Maybe || !strings.HasPrefix(vm.Grid.Data.Texts.OnTape, "These previews are only on {tape}.") {
		t.Errorf("the previews on the tape: %+v, %q", vm.Previews.Load, vm.Grid.Data.Texts.OnTape)
	}
	d.months[2].Previews = app.PreviewNone
	if load := newPage(d, nil, golden.Now).Previews.Load; len(load) != 1 || !load[0].Maybe {
		t.Errorf("nobody knows what the tape has: %+v", load)
	}
	if vm.Previews.Here != "2.0 MB · 2026" || vm.Previews.OnTape != "T002" || vm.Previews.Delete.URL == "" {
		t.Errorf("the previews: %+v", vm.Previews)
	}
}

func TestProgress(t *testing.T) {
	for _, tt := range []struct {
		status *previewing.Status
		want   string
	}{
		{nil, ""},
		{&previewing.Status{State: previewing.Idle, Files: 5, Done: 5}, ""},
		{&previewing.Status{State: previewing.Making, Files: 4000, Done: 1000}, "Making previews: 1,000 of 4,000 photos and videos. They appear here by themselves. 25%"},
		{&previewing.Status{State: previewing.Making, Files: 4000, Done: 1000, WaitsForJob: 57}, "3,000 previews are still missing. The work goes on after job #57 /jobs/57, so that both do not need the disk at once."},
		{&previewing.Status{State: previewing.Idle, Files: 5, Done: 3}, "2 previews are still missing, because some files could not be read. tapeshelf tries again after the next scan."},
	} {
		vm := newProgress(tt.status)
		got := vm.Text
		if vm.Job.Label != "" {
			got += vm.Job.Label + " " + vm.Job.Href + vm.After
		}
		if vm.Percent >= 0 {
			got += " " + strconv.Itoa(vm.Percent) + "%"
		}
		if got != tt.want {
			t.Errorf("%+v:\n got %q\nwant %q", tt.status, got, tt.want)
		}
		var html strings.Builder
		if err := Progress(vm).Render(t.Context(), &html); err != nil || strings.Contains(html.String(), "<p") != (tt.want != "") {
			t.Errorf("%+v is %s, %v", tt.status, html.String(), err)
		}
	}
}

func TestWaitsFor(t *testing.T) {
	full := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Tape: "T004"}}}
	open := library.Volume{Number: 2, State: library.VolumeOpen, Copies: []library.Copy{{Tape: "T005"}}}
	suspect := open
	suspect.Suspect = true
	for _, tt := range []struct {
		name    string
		volumes []library.Volume
		waiting int64
		want    string
	}{
		{"too little", nil, 5e9, "waits for 100 GB"},
		{"enough, and nothing planned", nil, 100e9, ""},
		{"the last volume is full", []library.Volume{full}, 5e9, "waits for 100 GB"},
		{"the last volume is suspect", []library.Volume{full, suspect}, 5e9, "waits for 100 GB"},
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

// deleter has previews, and a job that may be in the way.
type deleter struct {
	*fixture.App
	d   app.PreviewsToDelete
	err error
}

func (a *deleter) PreviewsToDelete(context.Context, string) (app.PreviewsToDelete, error) {
	return a.d, a.err
}

// The dialog says exactly what goes and what stays, and has a button only if something can go.
func TestDialogToDeletePreviews(t *testing.T) {
	a := &deleter{App: fixture.Open(fixture.Everyday)}
	ask := func(target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/collections/photos/previews/delete", nil)
		if target != "" {
			r.Header.Set("HX-Target", "div#"+target)
		}
		return send(t, a, r)
	}
	const button = `hx-action="/collections/photos/previews"`
	for name, tt := range map[string]struct {
		d      previewing.Deletable
		job    int64
		want   []string
		button bool
	}{
		"some stay": {previewing.Deletable{Files: 12000, Bytes: 150_000_000, StayFiles: 1, StayBytes: 20_000}, 0,
			[]string{"12,000 previews · 150 MB", "1 preview · 20 KB", "nobody could load them back", "only names"}, true},
		"all go":        {previewing.Deletable{Files: 3, Bytes: 1000}, 0, []string{"3 previews · 1.0 KB"}, true},
		"all stay":      {previewing.Deletable{StayFiles: 5, StayBytes: 1000}, 0, []string{"5 previews · 1.0 KB", "so they all stay"}, false},
		"none":          {previewing.Deletable{}, 0, []string{"There are no previews of this collection"}, false},
		"a job is busy": {previewing.Deletable{Files: 3, Bytes: 1000}, 12, []string{"Job #12 loads previews"}, false},
	} {
		a.d = app.PreviewsToDelete{Collection: "Photos", Deletable: tt.d, LoadedBy: tt.job}
		body := ask(DeletePlaceID).Body.String()
		for _, want := range append(tt.want, "<dialog", "Delete the previews of Photos?") {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the dialog does not have %q: %s", name, want, body)
			}
		}
		if strings.Contains(body, button) != tt.button || strings.Contains(body, "Stay here") != (tt.d.StayFiles > 0) || strings.Contains(body, "data-page") {
			t.Errorf("%s: %s", name, body)
		}
	}

	a.d = app.PreviewsToDelete{Collection: "Photos", LoadedBy: 12}
	if body := ask("").Body.String(); !strings.Contains(body, `<nav class="sidebar"`) || !strings.Contains(body, `data-page="/collections/photos/photos"`) || !strings.Contains(body, "Job #12") {
		t.Errorf("the address alone answers with %s", body)
	}
	a.err = fault.New(fault.NotFound, "There is no collection photos.")
	for target, want := range map[string]string{DeletePlaceID: "<dialog", "": `<nav class="sidebar"`} {
		if rec := ask(target); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "There is no collection photos.") || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("without the collection: %d %s", rec.Code, rec.Body)
		}
	}
}
