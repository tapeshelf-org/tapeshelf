package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with a few differences.
type recorder struct {
	*fixture.App
	lost     string // a tape
	empty    int    // how many pages of a list have nothing before the first one that has
	asked    int    // how often a list was asked for
	noTapes  bool
	none     bool // no collection
	selected int  // how often the selection was added up
	err      error
	broken   error
	queued   []job.Spec
	// attributes gives every file some, and nothing else that can be kept.
	attributes bool
}

func (a *recorder) Collections(ctx context.Context) ([]collection.Collection, error) {
	if a.none || a.broken != nil {
		return nil, a.broken
	}
	return a.App.Collections(ctx)
}

func (a *recorder) Tapes(ctx context.Context) ([]library.Tape, error) {
	if a.noTapes {
		return nil, nil
	}
	all, err := a.App.Tapes(ctx)
	for i := range all {
		if all[i].ID == a.lost {
			all[i].Condition, all[i].State = library.Lost, library.State(library.Lost)
		}
	}
	return all, err
}

// lose changes a file as if a tape was lost.
func (a *recorder) lose(f collection.File) collection.File {
	for i := range f.Versions {
		for j, l := range f.Versions[i].Locations {
			if l.Tape.ID == a.lost {
				f.Versions[i].Locations[j].Readable, f.Versions[i].Locations[j].Tape.Condition = false, library.Lost
				f.TapeStatus = "lost"
			}
		}
	}
	return f
}

func (a *recorder) File(ctx context.Context, id int64) (collection.File, error) {
	f, err := a.App.File(ctx, id)
	if a.attributes {
		f.Owner, f.Type = nil, ""
		f.Attributes = filemeta.Attributes{List: []filemeta.Attribute{{Name: "user.a<b\xff", Value: []byte("secret")}, {Name: "user.b", Value: make([]byte, 2000)}}, LeftOut: 2}
	}
	return a.lose(f), err
}

// blank answers with an empty page as long as there have to be some.
func (a *recorder) blank(cursor string) (real, next string, ok bool) {
	a.asked++
	n, rest, _ := strings.Cut(cursor, "|")
	seen, _ := strconv.Atoi(n)
	if seen < a.empty {
		return "", fmt.Sprint(seen+1, "|"), true
	}
	if a.empty > 0 {
		return rest, "", false
	}
	return cursor, "", false
}

func (a *recorder) Files(ctx context.Context, id string, filter collection.FolderFilter, page paging.Request) (paging.Page[collection.Entry], error) {
	cursor, next, empty := a.blank(page.Cursor)
	if empty {
		return paging.Page[collection.Entry]{Next: next}, nil
	}
	page.Cursor = cursor
	return a.App.Files(ctx, id, filter, page)
}

func (a *recorder) Search(ctx context.Context, search collection.Search, page paging.Request) (paging.Page[collection.File], error) {
	cursor, next, empty := a.blank(page.Cursor)
	if empty {
		return paging.Page[collection.File]{Next: next}, nil
	}
	page.Cursor = cursor
	found, err := a.App.Search(ctx, search, page)
	for i := range found.Items {
		found.Items[i] = a.lose(found.Items[i])
	}
	return found, err
}

func (a *recorder) Selected(ctx context.Context, s collection.Selection) (collection.Selected, error) {
	a.selected++
	return a.App.Selected(ctx, s)
}

func (a *recorder) QueueJob(_ context.Context, spec job.Spec) (*job.Job, error) {
	a.queued = append(a.queued, spec)
	return &job.Job{ID: 62}, a.err
}

func newRecorder(s fixture.Scenario) *recorder { return &recorder{App: fixture.Open(s)} }

func (a *recorder) serve(r *http.Request, canRestore bool) *httptest.ResponseRecorder {
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	now := func() time.Time { return golden.Now }
	h := New(rd, live, a, now)
	var restores RestoreApp
	if canRestore {
		restores = a
	}
	restore := NewRestore(rd, live, a, restores, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files", h.Page)
	mux.HandleFunc("GET /collections/{id}/files", h.Page)
	mux.HandleFunc("GET /files/tape", h.Tape)
	mux.HandleFunc("GET /tapes/{id}/files", h.Tape)
	mux.HandleFunc("GET /restore", restore.Page)
	mux.HandleFunc("POST /jobs", restore.Queue)
	mux.HandleFunc("GET /frag/{name}", live.ServeFragment)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
	return rec
}

func (a *recorder) get(address string) *httptest.ResponseRecorder {
	return a.serve(httptest.NewRequest("GET", address, nil), true)
}

// form asks for the form of the page Find and restore only, as a change of it does.
func (a *recorder) form(address string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", address, nil)
	r.Header.Set("HX-Request", "true")
	return a.serve(r, true)
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

const (
	psx = "/storage/games/retro/psx"
	cue = 3_196_255 // Final Fantasy VII (USA) (Disc 1).cue
)

// The numbers of sample files.
const (
	raw2019, xmp2019, raw2018 = "4020208", "4020209", "4019349"
	radv                      = 6_016_178 // versions 1 and 2 are on T009, and 3 waits
)

func TestPages(t *testing.T) {
	inPSX := func(v routes.FilesView) string {
		v.Folder = psx
		return routes.CollectionFilesWith("retro-games", v)
	}
	for name, tt := range map[string]struct {
		scenario fixture.Scenario
		address  string
		change   func(a *recorder)
	}{
		"collection":         {fixture.Everyday, inPSX(routes.FilesView{Open: "Final Fantasy VII (USA)", File: cue}), nil},
		"collection-deleted": {fixture.Everyday, inPSX(routes.FilesView{Status: "deleted", Open: "Tomba! (USA)", File: 3_196_263}), nil},
		"collection-later":   {fixture.Everyday, routes.CollectionFilesWith("ps4", routes.FilesView{Status: "later"}), nil},
		"collection-all":     {fixture.Everyday, routes.CollectionFiles("projects-docs"), nil},
		"collection-none":    {fixture.FreshInstall, routes.Files(), func(a *recorder) { a.none = true }},
		"versions":           {fixture.Everyday, routes.CollectionFilesWith("projects-docs", routes.FilesView{Folder: "/storage/projects/mesa-ps4/build", File: radv}), nil},
		"details":            {fixture.Everyday, inPSX(routes.FilesView{Open: "Final Fantasy VII (USA)", File: cue}), func(a *recorder) { a.attributes = true }},
		"tape":               {fixture.Everyday, routes.TapeFiles("T007"), nil},
		"tape-written":       {fixture.Everyday, routes.TapeFilesWith("T007", routes.TapeFilesView{Folder: psx + "/Final Fantasy VII (USA)", Order: "written"}), nil},
		"tape-lost":          {fixture.Everyday, routes.TapeFiles("T001"), func(a *recorder) { a.lost = "T001" }},
		"tape-none":          {fixture.Everyday, routes.FilesOnTape(), func(a *recorder) { a.noTapes = true }},
		"restore":            {fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "DSC_0144", Files: []string{raw2019, xmp2019}}), nil},
		"restore-empty":      {fixture.FreshInstall, routes.Restore(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			a := newRecorder(tt.scenario)
			if tt.change != nil {
				tt.change(a)
			}
			rec := a.get(tt.address)
			if rec.Code != 200 {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
		})
	}
}

func TestWhatDoesNotExist(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for address, want := range map[string]struct {
		status int
		text   string
	}{
		routes.CollectionFiles("none"): {404, "There is no collection none."},
		routes.TapeFiles("T999"):       {404, "There is no tape T999."},
		routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/none"}):     {200, "There is no such folder in the catalog."},
		routes.CollectionFilesWith("retro-games", routes.FilesView{Cursor: "wrong"}):             {200, "cursor"},
		routes.CollectionFilesWith("retro-games", routes.FilesView{File: 12}):                    {200, "There is no such file."},
		routes.TapeFilesWith("T007", routes.TapeFilesView{Folder: "/storage/none"}):              {200, "There is no such folder in the catalog."},
		routes.RestoreWith(routes.RestoreView{Collection: "retro-games", Path: "/storage/none"}): {200, "There is no such folder in the catalog."},
		routes.RestoreWith(routes.RestoreView{Files: []string{"12", "x"}, Items: []string{"y"}}): {200, "3 of the selected entries are not in the catalog any more."},
		routes.RestoreWith(routes.RestoreView{Text: "dsc_0144"}) + "&cursor=wrong":               {200, "3 results"},
		routes.Files() + "?collection=photos":                                                    {200, `<option value="photos" selected>`},
		routes.FilesOnTape() + "?tape=T009":                                                      {200, `<option value="T009" selected>`},
	} {
		if rec := a.get(address); rec.Code != want.status || !strings.Contains(rec.Body.String(), want.text) {
			t.Errorf("%s answers %d without %q", address, rec.Code, want.text)
		}
	}
	a.broken = errors.New("disk on fire")
	for _, address := range []string{routes.Files(), routes.Restore()} {
		if rec := a.get(address); rec.Code != 500 || strings.Contains(rec.Body.String(), "fire") {
			t.Errorf("%s with an error answers %d", address, rec.Code)
		}
	}
	if rec := a.form(routes.Restore() + "?q=what+I+typed"); rec.Code != 500 || !strings.Contains(rec.Body.String(), `value="what I typed"`) || !strings.Contains(rec.Body.String(), `role="alert"`) {
		t.Errorf("the form with an error answers %d %s", rec.Code, rec.Body)
	}
}

// A request reads only a part of the catalog, so many pages can be empty before one is not.
func TestEmptyPagesAreNotTheEnd(t *testing.T) {
	nothing := []string{copy.FilesEmpty, copy.FilesNoMatch, copy.RestoreNothing}
	body := func(a *recorder, address string) string {
		t.Helper()
		a.asked = 0
		rec := a.get(address)
		for _, text := range nothing {
			if strings.Contains(rec.Body.String(), text) {
				t.Errorf("%s says %q, although there is more", address, text)
			}
		}
		return rec.Body.String()
	}
	list := routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: psx, Status: "deleted"})

	a := newRecorder(fixture.Everyday)
	a.empty = 5
	if got := body(a, list); !strings.Contains(got, "Tomba!") {
		t.Error("the list does not go on by itself")
	}
	if got := body(a, routes.Restore()+"?q=tomba"); !strings.Contains(got, "4 results") {
		t.Error("the search does not go on by itself")
	}

	a.empty = 100_000
	if got := body(a, list); !strings.Contains(got, copy.FilesLooking) || !strings.Contains(got, copy.FilesGoOn) || a.asked > 3*requests {
		t.Errorf("after %d requests, the list does not say that it is not at its end", a.asked)
	}

	// The search goes on by itself for some time. Then somebody has to say so.
	address, rounds := routes.Restore()+"?q=tomba&file="+raw2019, 0
	looking := regexp.MustCompile(`id="restore-looking-(\d+)"[^>]*hx-get="([^"]+)"`)
	for ; rounds < 100; rounds++ {
		got := body(a, address)
		m := looking.FindStringSubmatch(got)
		if m == nil {
			if !strings.Contains(got, copy.RestoreStopped) || !strings.Contains(got, `name="next"`) || !strings.Contains(got, copy.FilesGoOn) {
				t.Errorf("after %d rounds, the page has no button to go on", rounds)
			}
			break
		}
		if a.asked != requests || m[1] != strconv.Itoa(rounds+1) || !strings.Contains(got, copy.RestoreStop) || !strings.Contains(got, "Restore 1 file") {
			t.Errorf("round %d asks %d times and is called %s", rounds, a.asked, m[1])
		}
		address = strings.ReplaceAll(m[2], "&amp;", "&")
	}
	if rounds != maxRounds {
		t.Errorf("the page goes on %d times by itself, want %d", rounds, maxRounds)
	}
	if got := body(a, address+"&stop=1"); looking.MatchString(got) {
		t.Error("the page goes on after Stop")
	}

	// Going on finds what is there in the end.
	a.empty = 3 * requests
	address = routes.Restore() + "?q=tomba"
	for range 3 {
		address = strings.ReplaceAll(looking.FindStringSubmatch(body(a, address))[2], "&amp;", "&")
	}
	if got := body(a, address); !strings.Contains(got, "Tomba! (USA).cue") {
		t.Error("the search does not find what is at its end")
	}

	// With nothing left to look at, nothing is there.
	a.empty = 0
	if got := a.get(routes.Restore() + "?q=no-such-thing&include=nas").Body.String(); !strings.Contains(got, copy.RestoreNothing) || !strings.Contains(got, copy.RestoreNothingGone) {
		t.Error("an empty list does not say so")
	}
}

// hidden are the fields of the form that a browser sends without anybody seeing them.
func hidden(body string) url.Values {
	v := url.Values{}
	for _, m := range regexp.MustCompile(`type="hidden" name="(\w+)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		v.Add(m[1], strings.ReplaceAll(m[2], "&#43;", "+"))
	}
	return v
}

// ticked are the checkboxes that are on, in their order.
func ticked(body string) string {
	var all []string
	for _, m := range regexp.MustCompile(`type="checkbox" name="(\w+)" value="([^"]*)" checked`).FindAllStringSubmatch(body, -1) {
		all = append(all, m[1]+"="+m[2])
	}
	return strings.Join(all, " ")
}

var heading = regexp.MustCompile(`<h2>(Restore [^<]*|Nothing selected|\d+ entries)</h2>(?:<span class="caption">([^<]*)</span>)?`)

func TestSelectionStays(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for _, tt := range []struct {
		name, query string
		ticked      string
		heading     string
	}{
		{"nothing", "q=dsc_0144", "", "Nothing selected "},
		{"two files", "q=dsc_0144&file=" + raw2019 + "&file=" + xmp2019, "file=4020208 file=4020209", "Restore 2 files 46 MB"},
		{"another search", "q=castlevania&file=" + raw2019, "file=4020208", "Restore 1 file 46 MB"},
		{"no search", "file=" + raw2019, "file=4020208", "Restore 1 file 46 MB"},
		{"another collection", "was=photos&collection=ps5&file=" + raw2019, "file=4020208", "Restore 1 file 46 MB"},
		{"a file, an item and a folder", "file=" + raw2018 + "&item=1004020207&folder=retro-games:" + psx + "/Metal+Gear+Solid+(USA)",
			"file=4019349 item=1004020207 folder=retro-games:" + psx + "/Metal Gear Solid (USA)", "Restore 215 files 4.5 GB"},
		{"an old version", "file=" + fmt.Sprint(radv) + ":1", "file=6016178:1", "Restore 1 file 1.2 GB"},
		{"the same twice", "file=" + raw2019 + "&file=" + raw2019, "file=4020208", "Restore 1 file 46 MB"},
		{"a file in its item", "file=" + raw2019 + "&item=1004020207", "file=4020208 item=1004020207", "Restore 212 files 3.1 GB"},
		{"all that is shown", "q=vagrant&all=1&file=" + raw2019, "file=3196267 item=1003196266 file=4020208", "Restore 2 files 736 MB"},
		{"nothing any more", "clear=1&file=" + raw2019, "", "Nothing selected "},
		{"only on the NAS", "q=umowa", "", "Nothing selected "},
	} {
		body := a.form(routes.Restore() + "?" + strings.ReplaceAll(tt.query, " ", "+")).Body.String()
		if got := ticked(body); got != tt.ticked {
			t.Errorf("%s: ticked are %q, want %q", tt.name, got, tt.ticked)
		}
		m := heading.FindStringSubmatch(body)
		if m == nil || m[1]+" "+m[2] != tt.heading {
			t.Errorf("%s: the panel says %q, want %q", tt.name, m, tt.heading)
		}
	}
}

func TestTooMany(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	q := url.Values{}
	for i := range routes.MaxSelected + 1 {
		q.Add("file", strconv.Itoa(4_017_231+i))
	}
	body := a.form(routes.Restore() + "?" + q.Encode()).Body.String()
	if a.selected != 0 || strings.Contains(body, copy.RestoreButton) || !strings.Contains(body, copy.RestoreTooMany("100")) {
		t.Error("too large a selection is added up")
	}
	if n := strings.Count(ticked(body), "file="); n != routes.MaxSelected+1 {
		t.Errorf("%d files are left of the selection", n)
	}
	q.Del("file")
	for i := range 40 {
		q.Add("folder", "photos:/storage/"+strings.Repeat("long", 50)+strconv.Itoa(i))
	}
	if body := a.form(routes.Restore() + "?" + q.Encode()).Body.String(); !strings.Contains(body, copy.RestoreTooMany("100")) {
		t.Error("an address can have 8 KB")
	}
}

// A cursor belongs to one list. It must not skip the beginning of another one.
func TestListOfRestore(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	names := func(body string) (all []string) {
		for _, m := range regexp.MustCompile(`<th scope="row" class="restore-what">.*?<code>([^<]*)</code>`).FindAllStringSubmatch(strings.ReplaceAll(body, "\n", ""), -1) {
			all = append(all, m[1])
		}
		return all
	}
	first := a.form(routes.RestoreWith(routes.RestoreView{Collection: "retro-games", Path: psx}))
	if first.Header().Get("HX-Push-Url") != "" {
		t.Error("a change of the form adds to the history")
	}
	if got := names(first.Body.String()); len(got) != atOnce || got[0] != "Ape Escape (USA)/" {
		t.Fatalf("the folder has %d entries: %v", len(got), got)
	}
	q := hidden(first.Body.String())
	q.Set("collection", "retro-games")
	next := regexp.MustCompile(`name="next" value="([^"]+)"`).FindStringSubmatch(first.Body.String())
	q.Set("next", next[1])
	second := a.form(routes.Restore() + "?" + q.Encode())
	if got := names(second.Body.String()); len(got) != atOnce || got[0] == "Ape Escape (USA)/" || second.Header().Get("HX-Push-Url") != "true" {
		t.Errorf("the next page has %d entries: %v", len(got), got)
	}
	if !strings.Contains(second.Body.String(), `name="first"`) {
		t.Error("there is no way back to the beginning")
	}

	// A tick on the second page stays there.
	q = hidden(second.Body.String())
	q.Set("collection", "retro-games")
	q.Set("file", raw2019)
	if got := names(a.form(routes.Restore() + "?" + q.Encode()).Body.String()); !slices.Equal(got, names(second.Body.String())) {
		t.Errorf("after a tick, the list has %v", got)
	}
	// Another word begins a new list, in the same folder.
	q.Set("q", "vagrant")
	if got := strings.Join(names(a.form(routes.Restore()+"?"+q.Encode()).Body.String()), " "); got != psx+"/Vagrant Story (USA)/Vagrant Story (USA).bin "+psx+"/Vagrant Story (USA)/" {
		t.Errorf("a search from the second page finds %s", got)
	}
	// So does another collection, and it has no such folder.
	q.Set("collection", "photos")
	q.Del("q")
	if got := names(a.form(routes.Restore() + "?" + q.Encode()).Body.String()); len(got) != 17 || got[0] != "2010/" {
		t.Errorf("another collection shows %v", got)
	}
	// A button opens a folder.
	q = hidden(first.Body.String())
	q.Set("collection", "retro-games")
	q.Set("open", psx+"/Final Fantasy VII (USA)")
	opened := a.form(routes.Restore() + "?" + q.Encode())
	if got := names(opened.Body.String()); len(got) != 7 || opened.Header().Get("HX-Push-Url") != "true" {
		t.Errorf("the folder that was opened has %v", got)
	}
	// On a tape, and then everywhere.
	onTape := a.form(routes.RestoreWith(routes.RestoreView{Tape: "T007"})).Body.String()
	if got := strings.Join(names(onTape), " "); got != "gba/ n64/ nes/ psx/ snes/" {
		t.Errorf("T007 has %s", got)
	}
	if body := a.form(routes.RestoreWith(routes.RestoreView{Tape: "T005", Text: "dsc_0144"})).Body.String(); !strings.Contains(body, copy.RestoreNothing) {
		t.Error("the search on T005 finds files of T003")
	}
	if body := a.form(routes.RestoreWith(routes.RestoreView{Tape: "T005", Text: "dsc_0144"}) + "&anywhere=1").Body.String(); !strings.Contains(body, "3 results") {
		t.Error("the search everywhere finds nothing")
	}
}

func TestWhatCannotBeRestored(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for address, want := range map[string]string{
		"q=umowa":    copy.RestoreNotYet,
		"q=radv":     "still on the NAS · only version 2 of Sep 9 is on a tape, not the last one",
		"q=tomba":    copy.RestoreOnlyTape,
		"q=mov_2101": "moved on the NAS to /storage/photos/2019/08-trip/MOV_2101.MP4",
	} {
		if body := a.form(routes.Restore() + "?" + address).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s does not say %q", address, want)
		}
	}
	a.lost = "T003"
	body := a.form(routes.Restore() + "?q=dsc_0144.xmp").Body.String()
	if !strings.Contains(body, copy.RestoreLostTapes) || strings.Contains(body, `value="`+xmp2019) {
		t.Error("a file on a lost tape can be selected")
	}
	if body := a.get(routes.CollectionFilesWith("photos", routes.FilesView{File: 4_018_633})).Body.String(); !strings.Contains(body, copy.FilesLostTape) || strings.Contains(body, "file="+xmp2019+`" class="btn`) || !strings.Contains(body, copy.FilesCannotYet) {
		t.Error("the details of a file on a lost tape do not say so")
	}
}

func TestQueue(t *testing.T) {
	for _, tt := range []struct {
		name, form string
		want       string
	}{
		{"files", "file=1&file=2:1&to=/storage/restore/2026-12-18", `{"files":[{"id":1},{"id":2,"version":1}],"items":[],"folders":[],"as_of":null,"to":"/storage/restore/2026-12-18","on_conflict":"rename"}`},
		{"items and folders", "item=7&folder=photos:/storage/photos/&to=/storage", `{"files":[],"items":[7],"folders":[{"collection":"photos","path":"/storage/photos"}],"as_of":null,"to":"/storage","on_conflict":"rename"}`},
		{"another folder", "file=1&to=other&other=/storage/x+y+", `{"files":[{"id":1}],"items":[],"folders":[],"as_of":null,"to":"/storage/x y","on_conflict":"rename"}`},
		{"a snapshot", "was=d&folder=d:/storage/docs&as_of=2026-09-30T00:00:00Z&to=/storage", `{"files":[],"items":[],"folders":[{"collection":"d","path":"/storage/docs"}],"as_of":"2026-09-30T00:00:00Z","to":"/storage","on_conflict":"rename"}`},
	} {
		a := newRecorder(fixture.Everyday)
		r := httptest.NewRequest("POST", "/jobs", strings.NewReader(tt.form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := a.serve(r, true)
		if rec.Code != 200 || rec.Header().Get("HX-Redirect") != routes.Jobs() || len(a.queued) != 1 || a.queued[0].Kind != "restore" {
			t.Errorf("%s: %d %s, queued %v", tt.name, rec.Code, rec.Body, a.queued)
			continue
		}
		if got := string(a.queued[0].Params); got != tt.want || !json.Valid(a.queued[0].Params) {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}
	a := newRecorder(fixture.Everyday)
	a.err = fault.New(fault.Conflict, "No room.")
	if rec := a.serve(httptest.NewRequest("POST", "/jobs", nil), true); rec.Code != 409 || !strings.Contains(rec.Body.String(), "restore-form-error") || !strings.Contains(rec.Body.String(), "No room.") || rec.Header().Get("HX-Redirect") != "" {
		t.Errorf("a refusal answers %d %s", rec.Code, rec.Body)
	}
}

func TestDestination(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	chosen := regexp.MustCompile(`type="radio" name="to" value="([^"]*)" checked`)
	for to, want := range map[string]string{
		"": "/storage/restore/2026-12-18", "/storage/restore/": "/storage/restore/2026-12-18", "/storage": "/storage", "/storage/": "/storage",
		"other": "other", "/storage/elsewhere/": "other",
	} {
		body := a.form(routes.RestoreWith(routes.RestoreView{To: to})).Body.String()
		if m := chosen.FindStringSubmatch(body); m == nil || m[1] != want {
			t.Errorf("%q chooses %v, want %s", to, m, want)
		}
		if strings.Contains(body, `id="restore-other"`) != (want == "other") || to == "/storage/elsewhere/" && !strings.Contains(body, `value="/storage/elsewhere/"`) {
			t.Errorf("%q: the field for another folder is wrong", to)
		}
	}

	// A link from the snapshots.
	body := a.get(routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: "2026-09-30T00:00:00Z", Path: "/storage/docs/", To: "/storage/restore/"})).Body.String()
	if got := ticked(body); got != "folder=projects-docs:/storage/docs" || !strings.Contains(body, "As it was on Sep 30, 2026") || !strings.Contains(body, copy.RestoreAsOfNote) {
		t.Errorf("a snapshot selects %q", got)
	}

	// The application of today cannot restore.
	rec := a.serve(httptest.NewRequest("GET", routes.Restore()+"?q=dsc_0144&file="+raw2019, nil), false)
	body = rec.Body.String()
	if !strings.Contains(body, copy.RestoreNotPossible) || strings.Contains(body, copy.RestoreButton) || chosen.MatchString(body) || !strings.Contains(body, "Restore 1 file") || !strings.Contains(body, copy.RestoreTape) {
		t.Error("without a restore, the page does not say what it would need, or offers it")
	}
}

func TestFoldersWithAnyName(t *testing.T) {
	// A path with bytes that are not UTF-8 comes back as it was.
	for _, path := range []string{"/storage/a:b%c", "/storage/a\xffb ü%:", ""} {
		value := selectFolder("retro", path)
		if id, got := selectedFolder(value); id != "retro" || got != path || !utf8.ValidString(value) {
			t.Errorf("%q becomes %q, and then %q of %s", path, value, got, id)
		}
	}
	if selectFolder("a", "/b") != "a:/b" {
		t.Error("an ordinary path is encoded")
	}
}
