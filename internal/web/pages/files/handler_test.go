package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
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

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with a few differences.
type recorder struct {
	past func(*collection.PastPage) // changes every list of a snapshot
	*fixture.App
	lost     string // a tape
	tooOld   string // a tape that no drive reads
	empty    int    // how many pages of a list have nothing before the first one that has
	asked    int    // how often a list was asked for
	noTapes  bool
	none     bool // no collection
	selected int  // how often the selection was added up
	err      error
	broken   error
	queued   []job.Spec
	plans    []string        // the parameters of the dry runs
	plan     *restoring.Plan // instead of that of the samples
	refusal  error           // of a dry run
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

func (a *recorder) CannotRead(t library.Tape) bool { return t.ID == a.tooOld || a.App.CannotRead(t) }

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

func (a *recorder) PastFiles(ctx context.Context, id string, filter collection.PastFilter, page paging.Request) (collection.PastPage, error) {
	list, err := a.App.PastFiles(ctx, id, filter, page)
	if a.past != nil {
		a.past(&list)
	}
	return list, err
}

func (a *recorder) QueueJob(_ context.Context, spec job.Spec) (*job.Job, error) {
	a.queued = append(a.queued, spec)
	return &job.Job{ID: 62}, a.err
}

func (a *recorder) DryRunJob(ctx context.Context, kind string, params json.RawMessage) (*restoring.Plan, error) {
	a.plans = append(a.plans, kind+" "+string(params))
	if a.refusal != nil {
		return nil, a.refusal
	}
	if a.plan != nil {
		return a.plan, nil
	}
	return a.App.DryRunJob(ctx, kind, params)
}

// pages is what the pages of this package need.
type pages interface {
	RestoreApp
	sse.App
	StillAllowed(context.Context) error
}

func newRecorder(s fixture.Scenario) *recorder { return &recorder{App: fixture.Open(s)} }

func (a *recorder) serve(r *http.Request) *httptest.ResponseRecorder {
	return serve(a, func() time.Time { return golden.Now }, r)
}

func serve(a pages, now func() time.Time, r *http.Request) *httptest.ResponseRecorder {
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	h := New(rd, live, a, now)
	restore := NewRestore(rd, live, a, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files", h.Page)
	mux.HandleFunc("GET /collections/{id}/files", h.Page)
	mux.HandleFunc("GET /files/tape", h.Tape)
	mux.HandleFunc("GET /tapes/{id}/files", h.Tape)
	mux.HandleFunc("GET /restore", restore.Page)
	mux.HandleFunc("GET /restore/plan", restore.Plan)
	mux.HandleFunc("POST /jobs", restore.Queue)
	mux.HandleFunc("GET /frag/{name}", live.ServeFragment)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
	return rec
}

func (a *recorder) get(address string) *httptest.ResponseRecorder {
	return a.serve(httptest.NewRequest("GET", address, nil))
}

// form asks for the form of the page Find and restore only, as a change of it does.
func (a *recorder) form(address string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", address, nil)
	r.Header.Set("HX-Request", "true")
	return a.serve(r)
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

// thing returns the key of a game of the samples.
func thing(group string) string {
	e := collection.SummaryEntry{Collection: "retro-games"}
	e.Group = group
	return collection.SummaryThing{Versions: []collection.SummaryEntry{e}}.Key()
}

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
		"collection-deleted": {fixture.Everyday, inPSX(routes.FilesView{Status: "deleted", Open: "Tomba! (USA)", File: 3_196_321}), nil},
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
		"restore-plan":       {fixture.Everyday, routes.RestorePlan(routes.RestoreView{Files: []string{raw2019, "3196325"}, To: "/storage"}), nil},
		"restore-path":       {fixture.Everyday, routes.RestorePath("photos/2019/07/DSC_0144.NEF"), nil},
		"restore-past":       {fixture.Everyday, routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: midYear, Only: "deleted", Path: "/storage/docs", Files: []string{"6500004"}}), nil},
		"restore-summaries":  {fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomb", Versions: thing("psx Tomb Raider II"), Folders: []string{"retro-games:" + psx + "/Tomba! (USA)"}}), nil},
		"restore-one-thing":  {fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomba", Folders: []string{"retro-games:" + psx + "/Tomba! (USA)"}}), nil},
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

// The reason stands in place of the button. Another tape can have the same files, so they can
// still be restored.
func TestNoDriveCanCheck(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	const reason = "No drive here can read T007, so it cannot be checked."
	for _, tt := range []struct {
		lost, tooOld            string
		button, reason, restore bool
	}{
		{"", "", true, false, true},
		{"", "T007", false, true, true},
		{"T007", "T007", false, false, false},
	} {
		a.lost, a.tooOld = tt.lost, tt.tooOld
		body := a.get(routes.TapeFiles("T007")).Body.String()
		if strings.Contains(body, routes.TapeCheck("T007")) != tt.button || strings.Contains(body, reason) != tt.reason || strings.Contains(body, "Restore from this tape") != tt.restore {
			t.Errorf("%+v: the page is\n%s", tt, body)
		}
	}
}

// The link is also there for a tape that nothing can be restored from.
func TestLinkToTheSummary(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	link := func(tape string) bool {
		return strings.Contains(a.get(routes.TapeFiles(tape)).Body.String(), `href="/collections/retro-games/summary?tape=`+tape+`"`)
	}
	if !link("T007") || link("T001") {
		t.Error("the link is not where the summary has an entry")
	}
	a.lost = "T007"
	if body := a.get(routes.TapeFiles("T007")).Body.String(); !link("T007") || strings.Contains(body, "Restore from this tape") {
		t.Errorf("the lost tape has %s", body)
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
		routes.RestoreWith(routes.RestoreView{Text: "dsc_0144"}) + "&cursor=wrong":               {200, "5 results"},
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
	if got := body(a, routes.Restore()+"?q=tomba"); !strings.Contains(got, "5 results") {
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
		{"all that is shown", "q=vagrant&all=1&file=" + raw2019, "file=3196325 file=4020208", "Restore 2 files 736 MB"},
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
	// "Select all shown" never leads there. It selects everything or nothing more.
	q["file"] = q["file"][:routes.MaxSelected-1]
	body = a.form(routes.Restore() + "?q=dsc_0144&all=1&" + q.Encode()).Body.String()
	if n := strings.Count(ticked(body), "file="); n != routes.MaxSelected-1 || !strings.Contains(body, copy.RestoreNotAll("100")) || !strings.Contains(body, copy.RestoreButton) {
		t.Errorf("with everything shown, there would be too many, and %d are selected", n)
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
		for _, m := range regexp.MustCompile(`<th scope="row" class="restore-what">.*?<code>([^<]*)</code>`).FindAllStringSubmatch(strings.NewReplacer("\n", "", "<wbr>", "").Replace(body), -1) {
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
	if body := a.form(routes.RestoreWith(routes.RestoreView{Tape: "T005", Text: "dsc_0144"}) + "&anywhere=1").Body.String(); !strings.Contains(body, "5 results") {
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
		{"also from a damaged tape", "file=1&to=/storage&allow_damaged_tapes=true", `{"files":[{"id":1}],"items":[],"folders":[],"as_of":null,"to":"/storage","on_conflict":"rename","allow_damaged_tapes":true}`},
		{"items and folders", "item=7&folder=photos:/storage/photos/&to=/storage", `{"files":[],"items":[7],"folders":[{"collection":"photos","path":"/storage/photos"}],"as_of":null,"to":"/storage","on_conflict":"rename"}`},
		{"another folder", "file=1&to=other&other=/storage/x+y+", `{"files":[{"id":1}],"items":[],"folders":[],"as_of":null,"to":"/storage/x y","on_conflict":"rename"}`},
		{"a snapshot", "was=d&collection=d&then=2026-09-30T00:00:00Z&folder=d:/storage/docs&as_of=2026-09-30T00:00:00Z&to=/storage", `{"files":[],"items":[],"folders":[{"collection":"d","path":"/storage/docs"}],"as_of":"2026-09-30T00:00:00Z","to":"/storage","on_conflict":"rename"}`},
		{"a part of a snapshot", "folder=d.deleted:/storage&as_of=2026-09-30T00:00:00Z&to=/storage", `{"files":[],"items":[],"folders":[{"collection":"d","path":"/storage","only":"deleted"}],"as_of":"2026-09-30T00:00:00Z","to":"/storage","on_conflict":"rename"}`},
	} {
		a := newRecorder(fixture.Everyday)
		r := httptest.NewRequest("POST", "/jobs", strings.NewReader(tt.form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := a.serve(r)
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
	if rec := a.serve(httptest.NewRequest("POST", "/jobs", nil)); rec.Code != 409 || !strings.Contains(rec.Body.String(), "restore-form-error") || !strings.Contains(rec.Body.String(), "No room.") || rec.Header().Get("HX-Redirect") != "" {
		t.Errorf("a refusal answers %d %s", rec.Code, rec.Body)
	}
}

// What is wrong with a field stands next to it.
func TestRefused(t *testing.T) {
	full := fault.New(fault.Conflict, "Only 3 MB are free at /storage.")
	full.Details = map[string]any{"field": "to", "free_bytes": 3_000_000}
	for name, tt := range map[string]struct {
		form   string
		err    error
		place  string
		text   string
		queues bool
	}{
		"no folder typed": {"file=1&to=other&other=+", nil, toErrorID, copy.RestoreOtherMissing, false},
		"a bad folder":    {"file=1&to=other&other=/storage/a%26b", fault.Invalid("to", "is in /storage/a, which is a folder of a collection."), toErrorID, "/storage/a&amp;b is in /storage/a, which", true},
		"a full disk":     {"file=1&to=/storage", full, toErrorID, "Only 3 MB are free at /storage.", true},
		"nothing":         {"to=/storage", fault.Invalid("files", "must have something, or items or folders."), filesErrorID, "must have something", true},
		"another time":    {"file=1&as_of=2026-09-30T00:00:00Z&collection=d&was=d", nil, filesErrorID, copy.RestoreDropped, false},
		"a snapshot":      {"file=1&as_of=2026-09-30T00:00:00Z", fault.Invalid("as_of", "is before the first snapshot of Docs."), filesErrorID, "The date is before the first snapshot of Docs.", true},
	} {
		a := newRecorder(fixture.Everyday)
		a.err = tt.err
		r := httptest.NewRequest("POST", "/jobs", strings.NewReader(tt.form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := a.serve(r)
		body := rec.Body.String()
		if rec.Code < 400 || !strings.Contains(body, `<p id="`+tt.place+`"`) || !strings.Contains(body, tt.text) || rec.Header().Get("X-Tapeshelf-Typed") == "" || (len(a.queued) > 0) != tt.queues {
			t.Errorf("%s: %d %s, queued %v", name, rec.Code, body, a.queued)
		}
	}
}

// The button on the page Snapshots has one place for everything that is wrong.
func TestRefusedOnAnotherPage(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	a.err = fault.Invalid("as_of", "is before the first snapshot of Docs.")
	r := httptest.NewRequest("POST", "/jobs", strings.NewReader("folder=docs:/storage&as_of=2026-09-30T00:00:00Z"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Target", "section#snapshots-plan")
	rec := a.serve(r)
	if body := rec.Body.String(); rec.Code < 400 || !strings.Contains(body, "snapshots-plan-error") || strings.Contains(body, restoreID) || !strings.Contains(body, "The date is before the first snapshot of Docs.") {
		t.Errorf("a refusal answers %d %s", rec.Code, body)
	}
}

var planOf = regexp.MustCompile(`<section id="(restore-plan-\w+)"[^>]* hx-get="([^"]+)"`)

// The dry run asks the drives and the disks, so it runs once for each selection and folder.
func TestPlan(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	plan := func(query string) (id, address string) {
		t.Helper()
		m := planOf.FindStringSubmatch(a.form(routes.Restore() + "?" + query).Body.String())
		if m == nil {
			return "", ""
		}
		return m[1], html.UnescapeString(m[2])
	}
	id, address := plan("q=dsc&file=" + raw2019)
	for query, same := range map[string]bool{
		"q=dsc_01&file=" + raw2019: true,
		"file=" + raw2019 + "&collection=retro-games&include=nas&to=/storage/restore/2026-12-18": true,
		"file=" + raw2019 + "&other=/storage/typed":                                              true,
		"file=" + raw2019 + "&file=99999999&item=12":                                             true, // these are in no catalog
		"file=" + raw2019 + "&to=/storage":                                                       false,
		"file=" + raw2019 + "&to=other&other=/storage/x":                                         false,
		"file=" + raw2019 + "&file=" + xmp2019:                                                   false,
	} {
		if got, _ := plan(query); got == "" || (got == id) != same {
			t.Errorf("%s: the plan is %q, and was %q", query, got, id)
		}
	}
	for _, query := range []string{"q=dsc", "file=" + raw2019 + "&to=other", "q=umowa", "file=99999999"} {
		if got, _ := plan(query); got != "" {
			t.Errorf("%s loads a plan", query)
		}
	}
	if len(a.plans) != 0 {
		t.Errorf("the form itself asks for %v", a.plans)
	}

	body := a.form(address).Body.String()
	if want := `restore {"files":[{"id":` + raw2019 + `}],"items":[],"folders":[],"as_of":null,"to":"","on_conflict":"rename"}`; len(a.plans) != 1 || a.plans[0] != want {
		t.Errorf("the dry run is for %v, want %s", a.plans, want)
	}
	if !strings.Contains(body, `<section id="`+id+`"`) || !strings.Contains(body, "3.20 TB free at /storage/restore/2026-12-18") || !strings.Contains(body, "T003") {
		t.Errorf("the plan is %s", body)
	}

	// The tapes are in the order of the job. Nobody has to bring the one in the drive.
	tapes, err := a.Tapes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	on := func(number string) collection.OnTapes {
		i := slices.IndexFunc(tapes, func(one library.Tape) bool { return one.ID == number })
		return collection.OnTapes{Tape: tapes[i], Amount: catalog.Amount{Files: 1, Bytes: 5_000_000}}
	}
	a.plan = &restoring.Plan{To: "/storage", Tapes: []collection.OnTapes{on("T008"), on("T001")}, InDrive: []string{"T008"}, Missing: 2}
	body = a.form(address).Body.String()
	if strings.Index(body, "<code>T008") > strings.Index(body, "<code>T001") || !strings.Contains(body, copy.RestoreInDrive) || !strings.Contains(body, "to insert T001;") || !strings.Contains(body, "2 of the selected entries are left out") || strings.Contains(body, "free at") {
		t.Errorf("the plan for two tapes is %s", body)
	}
	a.plan.Tapes = a.plan.Tapes[:1]
	if body = a.form(address).Body.String(); !strings.Contains(body, "begins by itself") {
		t.Errorf("the plan for the tape in the drive is %s", body)
	}

	// Nobody is asked for a tape that no drive here can read.
	a.plan.Tapes, a.plan.CannotRead = []collection.OnTapes{on("T008"), on("T002"), on("T001")}, []string{"T001"}
	if body = a.form(address).Body.String(); !strings.Contains(body, "· no drive here can read it ·") || !strings.Contains(body, "No drive here can read T001, so what only this tape has does not come back.") || !strings.Contains(body, "to insert T002;") || strings.Contains(body, "restore-never") {
		t.Errorf("the plan with a tape that is too old is %s", body)
	}
	a.plan.Tapes = a.plan.Tapes[2:]
	if body = a.form(address).Body.String(); strings.Contains(body, "goes into the queue") || strings.Contains(body, "does not come back") || !strings.Contains(body, "· no drive here can read it ·") ||
		!strings.Contains(body, `<p class="text-bad restore-never" role="alert">No drive here can read T001, and only this tape has what is selected. To restore it, connect a drive that can read the tape.</p>`) {
		t.Errorf("the plan without a tape that can be read is %s", body)
	}
	a.plan.Tapes, a.plan.CannotRead = []collection.OnTapes{on("T002"), on("T001")}, []string{"T002", "T001"}
	if body = a.form(address).Body.String(); !strings.Contains(body, "No drive here can read T002 and T001, and only these tapes have what is selected.") {
		t.Errorf("the plan with two tapes that nobody can read is %s", body)
	}

	// A refusal still shows the tapes.
	a.refusal = fault.Invalid("to", "must be a folder in /storage.")
	_, address = plan("file=" + raw2019 + "&to=other&other=/tmp/%3Cb%3E")
	rec := a.form(address)
	if body = rec.Body.String(); rec.Code != 200 || !strings.Contains(body, "/tmp/&lt;b&gt; must be a folder in /storage.") || !strings.Contains(body, "T003") {
		t.Errorf("a refused folder answers %d %s", rec.Code, body)
	}
	a.refusal = errors.New("disk on fire")
	if rec = a.form(address); rec.Code != 500 || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(rec.Body.String(), `id="restore-plan-`) {
		t.Errorf("an error answers %d %s", rec.Code, rec.Body)
	}
}

// The plan for a snapshot is exact, and names what does not come back.
func TestPlanAsOf(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	address := func(asOf string) string {
		return routes.RestorePlan(routes.RestoreView{AsOf: asOf, Folders: []string{"projects-docs:/storage/docs"}})
	}
	body := a.form(address("2026-12-01T00:00:00Z")).Body.String()
	if !strings.Contains(body, "from the snapshot of Sep 30, 02:00.") || !strings.Contains(body, "free at /storage/restore/projects-docs-2026-09-30-020000") || strings.Contains(body, "<details") {
		t.Errorf("the plan is %s", body)
	}
	// The time is in the zone of the page, as every other time on it, and not in that of the process.
	east := func() time.Time { return golden.Now.In(time.FixedZone("UTC+5", 5*60*60)) }
	if body := serve(a, east, httptest.NewRequest("GET", address("2026-12-01T00:00:00Z"), nil)).Body.String(); !strings.Contains(body, "from the snapshot of Sep 30, 06:00.") {
		t.Errorf("the plan in another zone is %s", body)
	}
	if body = a.form(address("2020-01-01T00:00:00Z")).Body.String(); !strings.Contains(body, "The date is before the first snapshot") {
		t.Errorf("the plan for a time before the first one is %s", body)
	}

	tapes, err := a.Tapes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a.plan = &restoring.Plan{
		Amount: catalog.Amount{Files: 1200, Bytes: 5_000_000}, To: "/storage/x", Tapes: []collection.OnTapes{{Tape: tapes[0], Amount: catalog.Amount{Files: 1200, Bytes: 5_000_000}}},
		AsOf: new(fixture.Now.AddDate(-1, 0, 0)), LeftOut: 1234, LeftOutFiles: []string{"/storage/docs/<a>", "/storage/docs/b\n"}, OnNoTape: 3, Missing: 1,
	}
	body = a.form(address("2026-12-01T00:00:00Z")).Body.String()
	for _, want := range []string{"1,200 files, 5.0 MB from the snapshot of Dec 18, 2025, ", "1,234 files are not in the snapshot: they could not be read", "The first 2<", "<code>/storage/docs/&lt;a&gt;</code>", "<code>/storage/docs/b␊</code>", "3 files of the snapshot do not come back"} {
		if !strings.Contains(body, want) {
			t.Errorf("the plan does not have %q: %s", want, body)
		}
	}
	if strings.Contains(body, "selected entr") {
		t.Errorf("the plan counts the same twice: %s", body)
	}
}

func TestPathLink(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for _, tt := range []struct{ path, ticked, text string }{
		{"/storage/photos/2019/07/DSC_0144.NEF", "file=" + raw2019, "Restore 1 file"},
		{"photos/2019/07/DSC_0144.NEF", "file=" + raw2019, "Restore 1 file"},
		{psx + "/Metal Gear Solid (USA)/", "folder=retro-games:" + psx + "/Metal Gear Solid (USA)", "Restore 2 files"},
		{"games/none/dsc_0144.xmp", "", "The catalog has nothing at games/none/dsc_0144.xmp."},
		{"games/none/dsc_0144.xmp", "", `name="q" value="dsc_0144.xmp"`},
		{"/elsewhere/<b>\n", "", "The catalog has nothing at /elsewhere/&lt;b&gt;␊."},
		{"../..", "", "The catalog has nothing at"},
	} {
		body := a.get(routes.RestorePath(tt.path)).Body.String()
		if got := ticked(body); got != tt.ticked || !strings.Contains(body, tt.text) {
			t.Errorf("%q selects %q, want %q and %q", tt.path, got, tt.ticked, tt.text)
		}
	}
}

// midYear is when the second snapshot of the samples was taken.
const midYear = "2026-06-30T01:00:00Z"

func TestDestination(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	chosen := regexp.MustCompile(`type="radio" name="to" value="([^"]*)" checked`)
	for to, want := range map[string]string{
		"": "", "/storage/restore/": "", "/storage/restore/2026-12-18": "", "/storage": "/storage", "/storage/": "/storage",
		"other": "other", "/storage/elsewhere/": "other",
	} {
		body := a.form(routes.RestoreWith(routes.RestoreView{To: to})).Body.String()
		if m := chosen.FindStringSubmatch(body); m == nil || m[1] != want {
			t.Errorf("%q chooses %v, want %q", to, m, want)
		}
		if !strings.Contains(body, "/storage/restore/2026-12-18/") || to == "/storage/elsewhere/" && !strings.Contains(body, `name="other" value="/storage/elsewhere"`) {
			t.Errorf("%q: the folders are wrong", to)
		}
	}
	// What was typed waits for the choice.
	if body := a.form(routes.Restore() + "?to=/storage&other=/storage/typed").Body.String(); !strings.Contains(body, `name="other" value="/storage/typed"`) {
		t.Error("the typed folder is gone")
	}

	// A link from the snapshots.
	address := routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: "2026-09-30T00:00:00Z", Path: "/storage/docs/", To: "/storage/restore/"})
	if body := a.get(address + "&folder=projects-docs:/storage/docs").Body.String(); !strings.HasSuffix(ticked(body), " folder=projects-docs:/storage/docs") || !strings.Contains(body, "A folder for this snapshot in /storage/restore/") {
		t.Errorf("a snapshot selects %q", ticked(body))
	}
}

func TestFoldersWithAnyName(t *testing.T) {
	// A path with bytes that are not UTF-8 comes back as it was.
	for _, path := range []string{"/storage/a:b%c", "/storage/a\xffb ü%:", "/storage/two\r\nlines", "/storage/%2F", ""} {
		value := selectFolder("retro", path)
		if got := selectedFolder(value); got != (collection.SelectedFolder{Collection: "retro", Path: path}) || !utf8.ValidString(value) {
			t.Errorf("%q becomes %q, and then %+v", path, value, got)
		}
		part := collection.SelectedFolder{Collection: "retro", Path: path, Only: catalog.OnlyDeleted}
		if got := selectedFolder(folderValue(part)); got != part {
			t.Errorf("a part of %q becomes %q, and then %+v", path, folderValue(part), got)
		}
		if field := fieldPath(path); pathOf(field) != path || strings.ContainsAny(field, "\r\n") {
			t.Errorf("%q becomes the field %q, and then %q", path, field, pathOf(field))
		}
	}
	if selectFolder("a", "/b") != "a:/b" {
		t.Error("an ordinary path is encoded")
	}
}
