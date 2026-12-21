package itemchoice

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// sample is the sample data of which a test can change something.
type sample struct {
	*fixture.App
	change   func(*collection.Collection)
	gone     []int64 // items that are not there any more
	scanning bool
	saved    []collection.ChoiceRequest
	refused  error  // what ChooseItems returns
	root     string // the storage folder, if not that of the samples
}

func (a *sample) RestoreFolders() app.RestoreFolders {
	f := a.App.RestoreFolders()
	if a.root != "" {
		f.Original = a.root
	}
	return f
}

func (a *sample) Collection(ctx context.Context, id string) (*collection.Collection, error) {
	c, err := a.App.Collection(ctx, id)
	if err == nil && a.change != nil {
		copied, archive := *c, *c.Settings.Archive
		c, c.Settings.Archive = &copied, &archive
		a.change(c)
	}
	return c, err
}

func (a *sample) PlanChoice(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	c, err := a.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := fault.CheckVersion(c.Version, request.Version); err != nil {
		return nil, err
	}
	for _, one := range request.Changes {
		if one.Item != nil && slices.Contains(a.gone, *one.Item) {
			gone := fault.New(fault.Conflict, "An item is not there any more.")
			gone.Details = map[string]any{"items": a.gone}
			return nil, gone
		}
	}
	before, _ := a.App.Collection(ctx, id)
	request.Version = before.Version
	return a.App.PlanChoice(ctx, id, request)
}

func (a *sample) ChooseItems(_ context.Context, _ string, request collection.ChoiceRequest) (*collection.Choice, error) {
	a.saved = append(a.saved, request)
	return nil, a.refused
}

func (a *sample) Scan(ctx context.Context) (scan.Status, error) {
	s, err := a.App.Scan(ctx)
	if a.scanning {
		s.State = scan.Reading
	}
	return s, err
}

// visit is a tab with the page. It sends what a browser would send.
type visit struct {
	t      *testing.T
	h      *Handler
	id     string
	caller access.Caller
	rec    *httptest.ResponseRecorder
	body   string     // the last answer
	fields url.Values // of the form in it
}

func visitAs(t *testing.T, caller access.Caller, a App, id string, query url.Values) *visit {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	stream := eventstream.New(events.New(), func(context.Context) error { return nil })
	v := &visit{t: t, h: New(rd, sse.New(rd, fixture.Open(fixture.Everyday), stream), a, func() time.Time { return golden.Now }), id: id, caller: caller}
	v.ask(v.h.Page, "GET", routes.CollectionItems(id)+"?"+query.Encode(), nil)
	return v
}

func open(t *testing.T, a App, id string) *visit {
	t.Helper()
	return visitAs(t, accesstest.Owner, a, id, nil)
}

func (v *visit) ask(h http.HandlerFunc, method, address string, form url.Values) {
	v.t.Helper()
	r := httptest.NewRequest(method, address, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if method == "POST" {
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Target", "form#"+formID)
	}
	r.SetPathValue("id", v.id)
	v.rec = httptest.NewRecorder()
	accesstest.As(v.caller, h).ServeHTTP(v.rec, r)
	v.body = v.rec.Body.String()
	if strings.Contains(v.body, `<form id="`+formID+`"`) {
		v.fields = readForm(v.body)
	}
}

var (
	input     = regexp.MustCompile(`<input ([^>]*)>`)
	choices   = regexp.MustCompile(`(?s)<select ([^>]*)>(.*?)</select>`)
	selected  = regexp.MustCompile(`<option value="([^"]*)" selected`)
	attribute = regexp.MustCompile(`([a-z-]+)(?:="([^"]*)")?`)
)

func attributes(tag string) map[string]string {
	all := map[string]string{}
	for _, m := range attribute.FindAllStringSubmatch(tag, -1) {
		all[m[1]] = html.UnescapeString(m[2])
	}
	return all
}

// readForm returns what the form sends when nobody has changed anything.
func readForm(body string) url.Values {
	v := url.Values{}
	for _, m := range input.FindAllStringSubmatch(body, -1) {
		a := attributes(m[1])
		_, ticked := a["checked"]
		_, disabled := a["disabled"]
		if !disabled && (a["type"] != "checkbox" || ticked) {
			v.Add(a["name"], a["value"])
		}
	}
	for _, m := range choices.FindAllStringSubmatch(body, -1) {
		if s := selected.FindStringSubmatch(m[2]); s != nil {
			v.Add(attributes(m[1])["name"], html.UnescapeString(s[1]))
		}
	}
	return v
}

// tick changes some boxes and sends the form.
func (v *visit) tick(keys ...string) {
	v.t.Helper()
	for _, key := range keys {
		if i := slices.Index(v.fields[fieldTick], key); i >= 0 {
			v.fields[fieldTick] = slices.Delete(v.fields[fieldTick], i, i+1)
		} else {
			v.fields.Add(fieldTick, key)
		}
	}
	v.send()
}

func (v *visit) set(field, value string) {
	v.t.Helper()
	v.fields.Set(field, value)
	v.send()
}

func (v *visit) press(do string) {
	v.t.Helper()
	if !strings.Contains(v.body, `value="`+html.EscapeString(do)+`"`) && !strings.Contains(v.body, html.EscapeString(`"`+do+`"`)) {
		v.t.Fatalf("there is no button that does %q", do)
	}
	v.set(fieldDo, do)
}

func (v *visit) send() {
	v.t.Helper()
	v.ask(v.h.Choose, "POST", routes.CollectionItems(v.id), v.fields)
	if v.rec.Code != http.StatusOK {
		v.t.Fatalf("status %d: %s", v.rec.Code, v.body)
	}
}

func (v *visit) save() {
	v.t.Helper()
	v.ask(v.h.Save, "POST", routes.CollectionChoice(v.id), v.fields)
}

func (v *visit) draft() string { return v.fields.Get(fieldChanges) }

func (v *visit) wantText(texts ...string) {
	v.t.Helper()
	for _, text := range texts {
		if !strings.Contains(v.body, html.EscapeString(text)) {
			v.t.Errorf("the page does not say %q", text)
		}
	}
}

func (v *visit) wantNo(texts ...string) {
	v.t.Helper()
	for _, text := range texts {
		if strings.Contains(v.body, html.EscapeString(text)) {
			v.t.Errorf("the page says %q", text)
		}
	}
}

// mockup is what somebody has changed on the mockup.
var mockup = url.Values{
	fieldFolder:  {"/storage/movies/family"},
	fieldChanges: {`[{"path":"/storage/projects/old-2015","choice":"later"},{"item":1,"path":"/storage/movies/family/2026","choice":"later"}]`},
}

func everyday() *sample { return &sample{App: fixture.Open(fixture.Everyday)} }

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, tt := range []struct {
		name, id string
		query    url.Values
		caller   access.Caller
	}{
		{"page", "family-archive", mockup, accesstest.Owner},
		{"page-being-written", "ps5", nil, accesstest.Owner},
		{"page-for-readers", "retro-games", url.Values{fieldFolder: {"/storage/games/retro/Saturn"}, fieldShow: {"on_tape"}, fieldNames: {"disc-02"}}, access.Caller{Name: "reader", Via: access.ViaProxy, Scope: access.Read}},
	} {
		v := visitAs(t, tt.caller, everyday(), tt.id, tt.query)
		if v.rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", tt.name, v.rec.Code, v.body)
		}
		golden.Check(t, tt.name, templ.Raw(dropStream.ReplaceAllString(v.body, "")))
	}
}

func TestNoSuchPage(t *testing.T) {
	for id, want := range map[string]string{
		"projects-docs": "Projects & docs is a collection of snapshots.",
		"unknown":       "no collection",
	} {
		v := open(t, everyday(), id)
		if v.rec.Code != http.StatusNotFound || !strings.Contains(v.body, `<nav class="sidebar"`) {
			t.Errorf("%s: %d %s", id, v.rec.Code, v.body)
		}
		v.wantText(want)
	}
}

// What is changed and not saved is still there in another folder, on another page of the
// list and after a filter, and every request says what it gives.
func TestTheChoiceStays(t *testing.T) {
	a := everyday()
	v := open(t, a, "family-archive")
	v.wantText("474 GB")
	v.wantNo(copy.ChooseNotSaved)

	v.tick("tree:/storage/projects/old-2015")
	const projects = `{"path":"/storage/projects/old-2015","choice":"later"}`
	if got := v.draft(); got != "["+projects+"]" {
		t.Errorf("after a folder, the draft is %s", got)
	}
	v.wantText("none of 40 items · 84 GB", "40 items changed · not saved yet", "6,479 items · it was 474 GB")

	v.press(doOpen + "/storage/home/scans")
	v.wantText("home / scans /", "Tick all 6,460", "page 1 · newest first", "40 items changed")
	if n := len(v.fields[fieldTick]); n != pageSize+2 { // and two folders
		t.Errorf("%d boxes are ticked", n)
	}
	first := v.fields[fieldTick][2]
	v.press(doOlder)
	v.wantText("page 2 · newest first", "40 items changed")
	if slices.Contains(v.fields[fieldTick], first) {
		t.Errorf("page 2 has %s, too", first)
	}
	item := v.fields[fieldTick][4]
	v.tick(item)
	v.wantText("41 items changed", "page 2 · newest first", "6,459 of 6,460 items")
	v.press(doNewer)
	v.wantText("page 1 · newest first", "41 items changed")
	if !slices.Contains(v.fields[fieldTick], first) {
		t.Errorf("page 1 does not have %s", first)
	}

	v.press(doOlder)
	v.set(fieldNames, " scan-0007 ") // begins at page 1
	v.wantText("1 item with “scan-0007”", "Tick all 1", "41 items changed")
	v.press(doNone)
	v.wantText("42 items changed")
	v.set(fieldNames, "nothing like this")
	v.wantText("Nothing here has “nothing like this” in its name.", "42 items changed")
	v.wantNo(copy.ChooseUntickAll)

	// Another folder begins at its first page, without the filter.
	v.press(doOpen + "/storage/movies/family")
	if v.fields.Get(fieldNames) != "" || v.fields.Get(fieldCursor) != "" {
		t.Errorf("the other folder has %v", v.fields)
	}
	v.wantText("42 items changed")

	// A folder as a whole makes the entries below it superfluous, and everything as it was
	// is no change.
	v.tick("tree:/storage/home/scans")
	if got := v.draft(); got != "["+projects+`,{"path":"/storage/home/scans","choice":"now"}]` {
		t.Errorf("after the box of the other folder, the draft is %s", got)
	}
	v.tick("tree:/storage/projects/old-2015")
	if got := v.draft(); got != "" {
		t.Errorf("with everything as before, the draft is %s", got)
	}
	v.wantNo(copy.ChooseNotSaved)

	// One box there and back, next to another change.
	v.tick("item:1:/storage/movies/family/2026", "item:2:/storage/movies/family/2025")
	v.tick("item:2:/storage/movies/family/2025")
	if got := v.draft(); got != `[{"item":1,"path":"/storage/movies/family/2026","choice":"later"}]` {
		t.Errorf("after a box there and back, the draft is %s", got)
	}

	// The list goes by what is saved, so no row disappears when somebody unticks it.
	v.set(fieldShow, "later")
	v.wantText(copy.ChooseNoneLater, "1 item changed")
	v.set(fieldShow, "nonsense")
	v.wantText("2026/", "later", copy.ChooseNotSaved)
	if len(a.saved) != 0 {
		t.Errorf("without Save, %+v is saved", a.saved)
	}
}

func TestSave(t *testing.T) {
	a := everyday()
	v := open(t, a, "family-archive")
	v.save()
	if v.rec.Header().Get("HX-Redirect") != routes.Collections() || len(a.saved) != 0 {
		t.Errorf("nothing changed: %d, saved %+v", v.rec.Code, a.saved)
	}

	// A box that was ticked a moment ago counts, also if no request has sent it yet.
	v.set(fieldNew, later)
	v.wantText("new items changed · not saved yet")
	v.fields.Del(fieldTick)
	v.save()
	if v.rec.Header().Get("HX-Redirect") != routes.Collections() || len(a.saved) != 1 {
		t.Fatalf("%d, saved %+v", v.rec.Code, a.saved)
	}
	if got := a.saved[0]; got.NewItems != later || len(got.Changes) < 3 || got.Version != 1 {
		t.Errorf("saved %+v", got)
	}

	a.refused = fault.New(fault.Conflict, "Not now.")
	v.save()
	if v.rec.Code != http.StatusConflict || !strings.Contains(v.body, "Not now.") || strings.Contains(v.body, "<form") {
		t.Errorf("refused: %d %s", v.rec.Code, v.body)
	}
}

// Somebody else was faster. Nothing is overwritten, and nothing that was chosen is lost.
func TestSomebodyElseHasSaved(t *testing.T) {
	a := everyday()
	v := open(t, a, "family-archive")
	v.press(doOpen + "/storage/movies/family")
	v.tick("item:1:/storage/movies/family/2026", "tree:/storage/projects/old-2015", "item:5:/storage/movies/family/2022")
	draft := v.draft()

	a.change = func(c *collection.Collection) { c.Version, c.Settings.Archive.NewItems = 7, later }
	a.refused = fault.CheckVersion(7, 1)
	v.save()
	if v.rec.Code != http.StatusConflict || v.draft() != draft || v.fields.Get(fieldVersion) != "7" || v.fields.Get(fieldNew) != later {
		t.Errorf("status %d, version %s, new items %s, draft %s", v.rec.Code, v.fields.Get(fieldVersion), v.fields.Get(fieldNew), v.draft())
	}
	v.wantText("Family archive was changed somewhere else", copy.ChooseOutdatedYours, copy.ChooseDiscard, "42 items changed")

	// The notice goes away with the next request, which is about the new state.
	a.gone = []int64{5}
	v.send()
	v.wantNo("was changed somewhere else")
	v.wantText("One item that you had changed is not there any more.", "41 items changed")

	a.refused = nil
	v.save()
	if got := a.saved[len(a.saved)-1]; got.Version != 7 || len(got.Changes) != 2 || got.NewItems != "" {
		t.Errorf("saved %+v", got)
	}

	a.change = func(c *collection.Collection) { c.Version = 8 }
	v.send()
	v.press(doDiscard)
	if v.draft() != "" || v.fields.Get(fieldVersion) != "8" {
		t.Errorf("after Discard: version %s, draft %s", v.fields.Get(fieldVersion), v.draft())
	}
	v.wantNo("was changed somewhere else", copy.ChooseNotSaved)

	// Without changes of one's own there is nothing to discard.
	a.change = func(c *collection.Collection) { c.Version = 9 }
	v.send()
	v.wantText("was changed somewhere else")
	v.wantNo(copy.ChooseDiscard, copy.ChooseOutdatedYours)
}

func TestTooManyChanges(t *testing.T) {
	var d draft
	for i := range maxChanges {
		d = append(d, change{Path: fmt.Sprintf("/storage/home/scans/x%d", i), To: later})
	}
	a := everyday()
	v := visitAs(t, accesstest.Owner, a, "family-archive", url.Values{fieldFolder: {"/storage/movies/family"}, fieldChanges: {d.encode()}})
	// The sample data has nothing there, so this is no change at all.
	if v.draft() != "" {
		t.Fatalf("the draft has %d bytes", len(v.draft()))
	}
	v.fields.Set(fieldChanges, d.encode())
	v.tick("item:1:/storage/movies/family/2026")
	v.wantText("more than 1,000 single changes")
	v.fields.Set(fieldChanges, d.encode())
	v.fields[fieldTick] = slices.DeleteFunc(v.fields[fieldTick], func(key string) bool { return strings.HasPrefix(key, "item:2:") })
	v.save()
	v.wantText("more than 1,000 single changes")
	if len(a.saved) != 0 {
		t.Error("a part of the choice is saved")
	}
	// A whole folder takes the place of its entries.
	v.fields.Set(fieldChanges, d.encode())
	v.tick("tree:/storage/home/scans")
	v.wantNo("more than 1,000 single changes")
	v.wantText("none of 6,460 items", "6,460 items changed")
}

func TestFolders(t *testing.T) {
	v := open(t, everyday(), "retro-games")
	v.wantText("games / retro /", "all 27 items · 81 GB · 229 on tape", "Items are 2 levels deep")
	v.tick("list:/storage/games/retro/Amiga")
	v.wantText("none of 27 items · 81 GB · 229 on tape", "27 items changed")
	v.press(doOpen + "/storage/games/retro/Amiga")
	v.wantText("games / retro / Amiga /", "disc-0005/")
	v.tick(itemKey(5, "/storage/games/retro/Amiga/disc-0005"))
	v.wantText("1 of 27 items", `data-mixed`)

	// The way to the folder begins below the storage folder, whatever that is.
	other := everyday()
	other.root = "/storage/games"
	v = visitAs(t, accesstest.Owner, other, "retro-games", url.Values{fieldFolder: {"/storage/games/retro/Amiga"}})
	v.wantText("retro / Amiga /")
	v.wantNo("games / retro")

	// A folder that is not there opens the first one.
	v = visitAs(t, accesstest.Owner, everyday(), "retro-games", url.Values{fieldFolder: {"/storage/elsewhere"}})
	if got := v.fields.Get(fieldFolder); got != "/storage/games/retro" {
		t.Errorf("open is %s", got)
	}
}

func TestManyFolders(t *testing.T) {
	a := &manyFolders{sample: everyday(), n: treeSize + 50}
	v := visitAs(t, accesstest.Owner, a, "retro-games", url.Values{fieldFolder: {"/storage/games/retro/f349"}})
	v.wantText("And 49 more. Filter by name to find what is in them.", "f000/", "f299/", "f349/")
	if n := strings.Count(v.body, `class="choose-folder"`); n != treeSize+2 {
		t.Errorf("the page has %d folders", n)
	}
}

// manyFolders has n folders in the one of Retro Games.
type manyFolders struct {
	*sample
	n int
}

func (a *manyFolders) CollectionItems(ctx context.Context, id string, filter collection.ItemFilter, page paging.Request) (paging.Page[collection.ItemEntry], error) {
	if filter.Folder == "" {
		return a.sample.CollectionItems(ctx, id, filter, page)
	}
	if filter.Folder != "/storage/games/retro" {
		return paging.Page[collection.ItemEntry]{}, nil
	}
	var from struct{ N int }
	if err := page.After(&from); err != nil {
		return paging.Page[collection.ItemEntry]{}, err
	}
	var all []collection.ItemEntry
	for i := from.N; i < a.n; i++ {
		at := fmt.Sprintf("%s/f%03d", filter.Folder, i)
		all = append(all, collection.ItemEntry{Path: at, Folder: &catalog.Folder{Path: at, ItemCounts: catalog.ItemCounts{Items: 2}}})
	}
	return paging.Cut(all, page.Limit, func(collection.ItemEntry) any { return struct{ N int }{from.N + page.Limit} }), nil
}

func TestNow(t *testing.T) {
	jobs := []job.Job{
		{ID: 57, Collection: "ps5", Kind: collection.WriteJob, State: job.Running, ItemsFixed: true, Tapes: []string{"T008"}},
		{ID: 58, Collection: "ps5", Kind: collection.WriteJob, State: job.Queued, Tapes: []string{"T009"}},
		{ID: 59, Collection: "ps4", Kind: collection.WriteJob, State: job.Stopped, ItemsFixed: true, Tapes: []string{"T010"}},
		{ID: 61, Collection: "ps5", Kind: collection.WriteJob, State: job.Waiting, Tapes: []string{"T012"}}, // it follows the choice
		{ID: 60, Collection: "ps5", Kind: "copy", State: job.Running, Tapes: []string{"T011"}},
	}
	vm := newNow("ps5", scan.Status{State: scan.Reading}, jobs)
	if want := []string{copy.ChooseScanning, copy.ChooseWriting("Job #57", "T008")}; !slices.Equal(vm.Lines, want) {
		t.Errorf("got %q", vm.Lines)
	}
	if vm := newNow("retro-games", scan.Status{State: scan.Idle}, jobs); len(vm.Lines) != 0 {
		t.Errorf("without a scan and a job: %q", vm.Lines)
	}

	a := everyday()
	a.scanning = true
	open(t, a, "family-archive").wantText(copy.ChooseScanning)
}

// TestFirst follows a collection from its beginning to its first items.
func TestFirst(t *testing.T) {
	a := everyday()
	size := (*int64)(nil)
	a.change = func(c *collection.Collection) {
		c.Statistics = catalog.Statistics{}
		c.Folders = []collection.Folder{{ID: 1, Path: "/storage/movies/family", Size: size}}
	}
	first := func() string {
		t.Helper()
		v := open(t, a, "family-archive")
		c, err := v.h.first(t.Context(), "family-archive")
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := c.Render(ui.WithMay(t.Context(), func(string, string) bool { return true }), &b); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), "collections-choose-again") && !strings.Contains(v.body, b.String()) {
			t.Errorf("the page does not have the fragment:\n%s", b.String())
		}
		return b.String()
	}
	films, running := collection.Collection{ID: "films", Folders: []collection.Folder{{}}}, scan.Status{State: scan.Walking}
	running.Found = catalog.Amount{Files: 1, Bytes: 5e9}
	golden.Check(t, "first-none", First(newFirst(films, scan.Status{State: scan.Idle})))
	golden.Check(t, "first-scan", First(newFirst(films, running)))
	golden.Check(t, "first-done", First(FirstVM{ID: "collections-choose-first-films", URL: "/collections/films/items", Done: true}))
	for _, step := range []struct {
		name   string
		change func()
		has    string
		hasNot string
	}{
		{"no scan yet", func() {}, copy.ChooseNothingFound, "collections-choose-again"},
		{"no scan yet, and a button", func() {}, copy.DataScanNow, copy.ChooseFirstScan},
		{"a scan runs", func() { a.scanning = true }, copy.ChooseFirstScan, copy.DataScanNow},
		{"a scan has found the first items", func() { a.change = withItems(a.change, 5) }, copy.ChooseFirstScan, "collections-choose-again"},
		{"it has seen everything", func() { size = new(int64(100)) }, "collections-choose-again", copy.ChooseFirstScan},
		{"nothing runs any more", func() { a.scanning = false }, "collections-choose-again", copy.DataScanNow},
	} {
		step.change()
		if got := first(); !strings.Contains(got, step.has) || strings.Contains(got, step.hasNot) {
			t.Errorf("%s: want %q and no %q in\n%s", step.name, step.has, step.hasNot, got)
		}
	}
}

// A collection whose folders are all there and empty can be scanned again, and one without a
// folder has nothing to scan.
func TestNothingToChoose(t *testing.T) {
	a := everyday()
	a.change = func(c *collection.Collection) {
		c.Statistics = catalog.Statistics{}
		c.Folders = []collection.Folder{{ID: 1, Path: "/storage/movies/family", Size: new(int64(0))}}
	}
	open(t, a, "family-archive").wantText(copy.DataScanNow)
	if isFirstScan(collection.Collection{}, scan.Status{State: scan.Reading}) {
		t.Error("a scan is said to look into a collection without a folder")
	}
}

func withItems(change func(*collection.Collection), n int64) func(*collection.Collection) {
	return func(c *collection.Collection) {
		change(c)
		c.Statistics.Items, c.Statistics.LaterItems = n, n
	}
}
