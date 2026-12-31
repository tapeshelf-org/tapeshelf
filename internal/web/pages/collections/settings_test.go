package collections

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// settingsApp is a SettingsApp with what the fragment in the sidebar needs.
type settingsApp interface {
	SettingsApp
	ChooserApp
	sse.App
}

func settingsHandler(a settingsApp) *SettingsHandler {
	rd, live := parts(a)
	AddScan(live, a, now)
	return NewSettings(rd, live, a, NewChooser(rd, live, a, now), now)
}

// settingsPage returns the page of a collection, without the id of the last event.
func settingsPage(t *testing.T, a settingsApp, id string) string {
	t.Helper()
	rec := ask(settingsHandler(a).Page, "GET", "/collections/{id}/settings", "/collections/"+id+"/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status %d", id, rec.Code)
	}
	return golden.WithoutStream(rec.Body.String())
}

func TestSettingsPage(t *testing.T) {
	for name, tt := range map[string]struct {
		collection string
		scenario   fixture.Scenario
		change     func(c *collection.Collection)
	}{
		"settings":          {collection: "retro-games"}, // the mockup
		"settings-copies":   {collection: "ps4"},         // one volume lacks its copy, and an item is kept for later
		"settings-photos":   {collection: "photos"},
		"settings-snapshot": {collection: "projects-docs"},
		"settings-new":      {collection: "photos", scenario: fixture.FreshInstall}, // the kind can change
		"settings-stopped":  {collection: "retro-games", change: func(c *collection.Collection) { c.State = collection.Stopped }},
		"settings-empty": {collection: "family-archive", change: func(c *collection.Collection) {
			c.State, c.Folders, c.Volumes, c.Statistics = collection.Later, nil, nil, catalog.Statistics{}
		}},
	} {
		a := newRecorder()
		a.change = tt.change
		if tt.scenario != "" {
			a.App = fixture.Open(tt.scenario)
		}
		page := settingsPage(t, a, tt.collection)
		for _, id := range []string{headID, foldersID, settingsID, countsID, sideID} {
			if id == countsID && tt.collection == "projects-docs" {
				continue // a snapshot has no items
			}
			if n := strings.Count(page, ` id="`+sse.ID(id, tt.collection)+`"`); n != 1 {
				t.Errorf("%s has the fragment %s %d times", name, id, n)
			}
		}
		golden.Check(t, name, templ.Raw(page))
	}
}

func TestSettingsFragments(t *testing.T) {
	h := settingsHandler(newRecorder())
	for name, load := range map[string]func(context.Context, string) (templ.Component, error){
		"settings-head": h.head, "settings-folders": h.folders, "settings-form": h.form, "settings-counts": h.counts, "settings-side": h.side,
	} {
		c, err := load(t.Context(), "retro-games")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		golden.Check(t, name, c)
		if _, err := load(t.Context(), "none"); err == nil {
			t.Errorf("%s of a collection that does not exist", name)
		}
	}
}

func TestSettingsOfNoCollection(t *testing.T) {
	rec := ask(settingsHandler(newRecorder()).Page, "GET", "/collections/{id}/settings", "/collections/none/settings", nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "There is no collection none.") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// Somebody who may only read sees every setting, and nothing that could change one.
func TestSettingsForReaders(t *testing.T) {
	h := settingsHandler(newRecorder())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/settings", func(w http.ResponseWriter, r *http.Request) {
		h.Page(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" })))
	})
	rec := httptest.NewRecorder()
	accesstest.As(access.Caller{Scope: access.Read}, mux).ServeHTTP(rec, httptest.NewRequest("GET", "/collections/retro-games/settings", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `class="collection-settings" disabled>`) || !strings.Contains(body, "not to change them") || !strings.Contains(body, `value="Retro Games"`) {
		t.Errorf("the settings are not there, or can be changed:\n%s", body)
	}
	for _, wrong := range []string{"hx-patch", `hx-method="post"`, `hx-method="delete"`, `type="submit"`, "+ Add folder", "hx-confirm"} {
		if strings.Contains(body, wrong) {
			t.Errorf("the page has %s", wrong)
		}
	}
}

var (
	inputs  = regexp.MustCompile(`<input[^>]*>`)
	selects = regexp.MustCompile(`(?s)<select[^>]* name="([^"]*)".*?</select>`)
	chosen  = regexp.MustCompile(`<option value="([^"]*)" selected>`)
	attrs   = regexp.MustCompile(` (name|value|type)="([^"]*)"`)
)

// fieldsOf returns what a browser would send of the form that begins with an id.
func fieldsOf(t *testing.T, html, id string) url.Values {
	t.Helper()
	_, form, ok := strings.Cut(html, `<form id="`+id+`"`)
	if !ok {
		t.Fatalf("there is no form %s in\n%s", id, html)
	}
	form, _, _ = strings.Cut(form, "</form>")
	v := url.Values{}
	for _, input := range inputs.FindAllString(form, -1) {
		at := map[string]string{}
		for _, m := range attrs.FindAllStringSubmatch(input, -1) {
			at[m[1]] = m[2]
		}
		if at["name"] != "" && (at["type"] != "checkbox" && at["type"] != "radio" || strings.Contains(input, " checked")) {
			v.Add(at["name"], strings.NewReplacer("&lt;", "<", "&amp;", "&").Replace(at["value"]))
		}
	}
	for _, s := range selects.FindAllStringSubmatch(form, -1) {
		if c := chosen.FindStringSubmatch(s[0]); c != nil {
			v.Add(s[1], c[1])
		} else {
			t.Errorf("nothing of %s is selected", s[1])
		}
	}
	return v
}

// retroForm is the form of the collection that the mockup shows.
var retroForm = sse.ID(settingsID, "retro-games")

func save(h *SettingsHandler, id string, form url.Values) *httptest.ResponseRecorder {
	return ask(h.Save, "PATCH", "/collections/{id}", "/collections/"+id, form)
}

func TestSave(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
	form.Set(fieldName, "Old Games")
	form.Set(fieldCopies, "2")
	form[fieldCopyPlaces] = []string{"family-house"}
	form.Set(fieldDepth, "3")
	rec := save(h, "retro-games", form)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(body, `<form id="`+retroForm+`"`) || !strings.Contains(body, "Saved at 21:24.") {
		t.Errorf("%d %s", rec.Code, body)
	}
	if !slices.Equal(a.did, []string{"update retro-games"}) || a.version != 7 {
		t.Errorf("did %q with version %d", a.did, a.version)
	}
	s := a.set
	if *s.Name != "Old Games" || *s.Copies != 2 || !slices.Equal(*s.CopyPlaces, []string{"family-house"}) || *s.Archive.ItemDepth != 3 || !*s.Archive.FillGaps || *s.LabelName != "Retro Games" {
		t.Errorf("the settings are %+v %+v", s, s.Archive)
	}
	// What this collection does not have is not sent.
	if s.Snapshot != nil || s.Photos != nil || s.State != nil {
		t.Errorf("other settings are %+v %+v %v", s.Snapshot, s.Photos, s.State)
	}
}

// An error leaves everything that was typed, says what is wrong at its field, and leads
// there from the top.
func TestSaveFails(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		field  string
		want   string
	}{
		{fault.Invalid("name", "is required."), 400, "name", "Name is required."},
		{fault.Invalid("label_name", "must be one line."), 400, "label", "Name on the labels must be one line."},
		{fault.Invalid("copy_places", "must be a place for each copy."), 400, "place-2", "Copy 2 belongs at must be a place for each copy."},
		{fault.Invalid("archive.item_depth", "must be from 1 to 10."), 400, "archive-item_depth", "Items must be from 1 to 10."},
	} {
		a := newRecorder()
		h := settingsHandler(a)
		form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
		form.Set(fieldLabelName, "Mine")
		a.err = tt.err
		rec := save(h, "retro-games", form)
		body := rec.Body.String()
		id := retroForm + "-" + tt.field
		if rec.Code != tt.status || !strings.Contains(body, `id="`+id+`-error" class="text-bad" role="alert">`+tt.want) || !strings.Contains(body, `<a href="#`+id+`">`+tt.want) {
			t.Errorf("%v: %d, want %q at %s in\n%s", tt.err, rec.Code, tt.want, id, body)
		}
		if !strings.Contains(body, `value="Mine"`) || strings.Contains(body, "Saved at") {
			t.Errorf("%v: the form has lost what was typed", tt.err)
		}
	}
	a := newRecorder()
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
	a.err = errors.New("disk I/O error")
	rec := save(settingsHandler(a), "retro-games", form)
	if body := rec.Body.String(); rec.Code != 500 || !strings.HasPrefix(body, "<hx-partial") || strings.Contains(body, "I/O") {
		t.Errorf("an error of no field is %d %s", rec.Code, body)
	}
}

// What somebody else has changed is not overwritten by a form that was loaded before.
func TestSaveAfterSomebodyElse(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)

	// The state is not in the form, so nobody loses anything.
	a.change = func(c *collection.Collection) { c.Version, c.State = 8, collection.Stopped }
	if rec := save(h, "retro-games", form); rec.Code != 200 || a.version != 8 || a.set.State != nil {
		t.Errorf("%d with version %d and state %v", rec.Code, a.version, a.set.State)
	}

	a.change = func(c *collection.Collection) { c.Version, c.Name, c.Copies = 9, "Classics", 2 }
	a.err = fault.CheckVersion(9, 7)
	form.Set(fieldLabelName, "Mine")
	rec := save(h, "retro-games", form)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict || a.version != 7 || !strings.Contains(body, "changed: Name, Copies. Nothing of yours is lost") {
		t.Errorf("%d with version %d: %s", rec.Code, a.version, body)
	}
	if !strings.Contains(body, " data-unsaved") {
		t.Error("the form does not say that something in it is not saved")
	}
	// The answer has both changes, and the second attempt stores them.
	form = fieldsOf(t, body, retroForm)
	a.err = nil
	rec = save(h, "retro-games", form)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), " data-unsaved") || a.version != 9 || *a.set.Name != "Classics" || *a.set.Copies != 2 || *a.set.LabelName != "Mine" {
		t.Errorf("%d with version %d: %s, %d, %s", rec.Code, a.version, *a.set.Name, *a.set.Copies, *a.set.LabelName)
	}
}

// The first tape came after the page was loaded, so the kind is fixed. The form comes back
// with the kind as it is, and with everything else that was typed.
func TestKindThatCanNoLongerChange(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	form := fieldsOf(t, settingsPage(t, a, "family-archive"), sse.ID(settingsID, "family-archive"))
	form.Set(fieldKind, "snapshot")
	form.Set(fieldLabelName, "Mine")
	a.err = fault.New(fault.KindImmutable, "Family archive has a tape, so its kind cannot change.")
	rec := save(h, "family-archive", form)
	body := rec.Body.String()
	if rec.Code != a.err.(*fault.Error).Code.Status() || !strings.Contains(body, "its kind cannot change. It is still Archive, and nothing is saved yet.") {
		t.Errorf("%d %s", rec.Code, body)
	}
	again := fieldsOf(t, body, sse.ID(settingsID, "family-archive"))
	if again.Get(fieldKind) != "archive" || again.Get(fieldLabelName) != "Mine" {
		t.Errorf("the form has %v", again)
	}
}

// How the second copy is made depends on the kind that is chosen, and not on the one that is
// saved. The style sheet shows the right one of the two.
func TestNoteAboutCopies(t *testing.T) {
	for id, want := range map[string]string{"family-archive": "archive snapshot", "projects-docs": "snapshot", "ps5": "archive"} {
		page := settingsPage(t, newRecorder(), id)
		got := ""
		for _, kind := range []string{"archive", "snapshot"} {
			if strings.Contains(page, `<span class="for-`+kind+`">`) {
				got = strings.TrimSpace(got + " " + kind)
			}
		}
		if got != want {
			t.Errorf("%s has the notes for %q, want %q", id, got, want)
		}
	}
}

func TestSettingsActions(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	for _, tt := range []struct {
		handler               http.HandlerFunc
		method, pattern, path string
		form                  url.Values
		did                   string
		fragment              string
	}{
		{h.Stop, "POST", "/collections/{id}/stop", "/collections/ps4/stop", nil, "stop ps4", sideID},
		{h.Save, "PATCH", "/collections/{id}", "/collections/ps4", url.Values{fieldVersion: {"5"}, fieldState: {"active"}}, "update ps4", sideID},
		{h.RemoveFolder, "DELETE", "/collections/{id}/folders/{fid}", "/collections/ps4/folders/12", nil, "remove ps4 12", foldersID},
		{h.RemoveFolder, "DELETE", "/collections/{id}/folders/{fid}", "/collections/ps4/folders/x", nil, "remove ps4 0", foldersID},
	} {
		a.did, a.err = nil, nil
		rec := ask(tt.handler, tt.method, tt.pattern, tt.path, tt.form)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ` id="`+sse.ID(tt.fragment, "ps4")+`"`) || !slices.Equal(a.did, []string{tt.did}) {
			t.Errorf("%d %q, want %q and %s:\n%s", rec.Code, a.did, tt.did, tt.fragment, rec.Body)
		}
		a.err = fault.New(fault.Conflict, "A job writes it now.")
		rec = ask(tt.handler, tt.method, tt.pattern, tt.path, tt.form)
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, "<hx-partial") || !strings.Contains(body, "A job writes it now.") {
			t.Errorf("%s: an error is %d %s", tt.did, rec.Code, body)
		}
	}
	// Only the state is changed by its button, and only if it still is what the page shows.
	if a.version != 5 || a.set.State == nil || *a.set.State != collection.Active || a.set.Name != nil || a.set.Archive != nil {
		t.Errorf("version %d, %+v", a.version, a.set)
	}
}

func TestDelete(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	rec := ask(h.Delete, "DELETE", "/collections/{id}", "/collections/family-archive", nil)
	if rec.Code != 200 || rec.Header().Get("HX-Redirect") != "/collections" || !slices.Equal(a.did, []string{"delete family-archive"}) {
		t.Errorf("%d to %q, did %q", rec.Code, rec.Header().Get("HX-Redirect"), a.did)
	}
	a.err = fault.New(fault.Conflict, "Tapes belong to it.")
	rec = ask(h.Delete, "DELETE", "/collections/{id}", "/collections/family-archive", nil)
	if rec.Code != http.StatusConflict || rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Body.String(), "Tapes belong to it.") {
		t.Errorf("an error is %d %s", rec.Code, rec.Body)
	}
}

// The dialog for a new collection has the same button; see TestPreview.
func TestPreviewOfSettings(t *testing.T) {
	a := newRecorder()
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
	form.Set(fieldDepth, "3")
	h := settingsHandler(a).Preview
	rec := ask(h, "POST", "/collections/preview", routes.CollectionPreviewOf("retro-games"), form)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(body, `<section id="`+sse.ID(countsID, "retro-games")+`"`) || !strings.Contains(body, "not saved yet") || !strings.Contains(body, "2,046 items") {
		t.Errorf("%d %s", rec.Code, body)
	}
	if a.asked.Collection != "retro-games" || a.asked.Folders != nil || *a.asked.Archive.ItemDepth != 3 {
		t.Errorf("asked for %+v", a.asked)
	}
	rec = ask(h, "POST", "/collections/preview", routes.CollectionPreviewOf("none"), nil)
	if rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Body.String(), "<hx-partial") {
		t.Errorf("no collection is %d %s", rec.Code, rec.Body)
	}
}

// TestSettingsWithTheRealApplication changes a collection from two pages at once, and
// looks at what the real errors become.
func TestSettingsWithTheRealApplication(t *testing.T) {
	s := newShelf(t, "games/ps5", "games/ps4", "photos", "work")
	h := settingsHandler(s)
	ctx := t.Context()
	name, kind := "Games", collection.Archive
	if _, err := s.CreateCollection(ctx, collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: s.root + "/games", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	id := sse.ID(settingsID, "games")
	get := func() *collection.Collection {
		t.Helper()
		c, err := s.Collection(ctx, "games")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	page := settingsPage(t, s, "games")
	if !strings.Contains(page, "some folders were not scanned yet") || strings.Contains(page, "no item waits now") || !strings.Contains(page, `href="/collections/games/items"`) || !strings.Contains(page, "Delete Games") {
		t.Errorf("the page is\n%s", page)
	}

	// The untouched form changes nothing, also if it is saved twice from the same page.
	before, untouched := *get(), fieldsOf(t, page, id)
	for range 2 {
		if rec := save(h, "games", untouched); rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if after := *get(); after.Settings.Archive == nil || *after.Settings.Archive != *before.Settings.Archive || after.Name != before.Name || after.Copies != before.Copies || after.Colour != before.Colour {
		t.Errorf("the untouched form has made %+v of %+v", after, before)
	}

	// Two pages that were loaded at the same time.
	first, second := fieldsOf(t, page, id), fieldsOf(t, page, id)
	first.Set(fieldDepth, "2")
	second.Set(fieldLabelName, "Box")
	if rec := save(h, "games", first); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec := save(h, "games", second)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "changed: Items. Nothing") {
		t.Fatalf("the second page: %d %s", rec.Code, rec.Body)
	}
	if c := get(); c.LabelName != "Games" || c.Settings.Archive.ItemDepth != 2 {
		t.Errorf("after the conflict: %+v", c)
	}
	if rec = save(h, "games", fieldsOf(t, rec.Body.String(), id)); rec.Code != 200 {
		t.Fatalf("again: %d %s", rec.Code, rec.Body)
	}
	if c := get(); c.LabelName != "Box" || c.Settings.Archive.ItemDepth != 2 {
		t.Errorf("after both: %+v", c)
	}

	later := fieldsOf(t, settingsPage(t, s, "games"), id)
	later.Set(fieldNew, "later")
	if rec := save(h, "games", later); rec.Code != 200 || get().Settings.Archive.NewItems != collection.ItemsLater || !strings.Contains(rec.Body.String(), `value="later" selected`) {
		t.Errorf("new items: %d %s", rec.Code, rec.Body)
	}

	// Errors of the domain.
	for field, value := range map[string]string{fieldNew: "never", fieldName: " ", fieldDepth: "99", fieldCopyPlaces: "nowhere", fieldLabelName: strings.Repeat("x", 300)} {
		form := fieldsOf(t, settingsPage(t, s, "games"), id)
		form.Set(field, value)
		if field == fieldCopyPlaces {
			form.Set(fieldCopies, "2")
		}
		rec := save(h, "games", form)
		if body := rec.Body.String(); rec.Code != 400 || !strings.HasPrefix(body, `<form id="`+id+`"`) || !strings.Contains(body, `<a href="#`+id+"-") {
			t.Errorf("%s: %d %s", field, rec.Code, body)
		}
	}

	// Another kind, then stop, archive again, folders.
	form := fieldsOf(t, settingsPage(t, s, "games"), id)
	form.Set(fieldKind, "snapshot")
	if rec := save(h, "games", form); rec.Code != 200 || get().Kind != collection.Snapshot {
		t.Fatalf("another kind: %d %s", rec.Code, rec.Body)
	}
	// The number of tapes for a chain. What was typed stays next to the message.
	for _, tt := range []struct {
		typed string
		want  int
	}{{"32", 32}, {"0", 32}, {"33", 32}, {"abc", 32}, {"", 32}, {"1", 1}, {"2", 2}} {
		form := fieldsOf(t, settingsPage(t, s, "games"), id)
		form.Set(fieldChain, tt.typed)
		rec := save(h, "games", form)
		body := rec.Body.String()
		code, wrong := 200, ""
		if tt.typed != strconv.Itoa(tt.want) {
			code, wrong = 400, "Tapes for a chain must be a whole number from 1 to 32."
		}
		if rec.Code != code || !strings.Contains(body, `name="snapshot.chain_tapes" value="`+tt.typed+`"`) ||
			strings.Contains(body, `id="`+id+`-snapshot-chain_tapes-error" class="text-bad" role="alert">`+wrong) != (wrong != "") {
			t.Errorf("%q tapes: %d %s", tt.typed, rec.Code, body)
		}
		if got := get().Settings.Snapshot.ChainTapes; got != tt.want {
			t.Errorf("%q tapes: stored %d, want %d", tt.typed, got, tt.want)
		}
	}
	form = fieldsOf(t, settingsPage(t, s, "games"), id)
	form.Set(fieldKind, "archive")
	if rec := save(h, "games", form); rec.Code != 200 || get().Kind != collection.Archive {
		t.Fatalf("back again: %d %s", rec.Code, rec.Body)
	}
	if rec := ask(h.Stop, "POST", "/collections/{id}/stop", "/collections/games/stop", nil); rec.Code != 200 || get().State != collection.Stopped || !strings.Contains(rec.Body.String(), "Archive again") {
		t.Errorf("stop: %d %s", rec.Code, rec.Body)
	}
	side := fieldsOf(t, settingsPage(t, s, "games"), sse.ID(sideID, "games"))
	side.Set(fieldState, "active")
	if rec := save(h, "games", side); rec.Code != 200 || get().State != collection.Active {
		t.Errorf("archive again: %d %s", rec.Code, rec.Body)
	}
	if rec := save(h, "games", side); rec.Code != http.StatusConflict {
		t.Errorf("the same button of an old page: %d %s", rec.Code, rec.Body)
	}
	add := func(folder string) *httptest.ResponseRecorder {
		return ask(h.choose.Add, "POST", "/collections/{id}/folders/batch", "/collections/games/folders/batch", url.Values{fieldFolder: {folder}})
	}
	if rec := add(s.root + "/work"); rec.Code != 200 || len(get().Folders) != 2 {
		t.Errorf("add: %d %s", rec.Code, rec.Body)
	}
	if rec := add(s.root + "/none"); rec.Code != 400 || !strings.Contains(rec.Body.String(), "There is no folder") {
		t.Errorf("add nothing: %d %s", rec.Code, rec.Body)
	}
	remove := ask(h.RemoveFolder, "DELETE", "/collections/{id}/folders/{fid}", "/collections/games/folders/"+strconv.FormatInt(get().Folders[1].ID, 10), nil)
	if remove.Code != 200 || len(get().Folders) != 1 {
		t.Errorf("remove: %d %s", remove.Code, remove.Body)
	}

	// With files and a tape, the kind stays and the collection cannot be deleted.
	if err := os.WriteFile(s.root+"/games/ps5/a", []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.scan()
	counts, err := h.counts(ctx, "games")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := counts.Render(ctx, &b); err != nil || !strings.Contains(b.String(), "1 item ") {
		t.Errorf("the counts are %s, %v", b.String(), err)
	}
	s.tape("games")
	page = settingsPage(t, s, "games")
	if strings.Contains(page, "Delete Games") || !strings.Contains(page, "change any more, because something is on tape") || !strings.Contains(page, "<code>T001</code>") {
		t.Errorf("with a tape, the page is\n%s", page)
	}
	form.Set(fieldKind, "photos") // from a page that is older than the tape
	if rec := save(h, "games", form); rec.Code < 400 || get().Kind != collection.Archive {
		t.Errorf("another kind with a tape: %d, %s", rec.Code, get().Kind)
	}
	if rec := ask(h.Delete, "DELETE", "/collections/{id}", "/collections/games", nil); rec.Code != http.StatusConflict {
		t.Errorf("delete with a tape: %d %s", rec.Code, rec.Body)
	}
}
