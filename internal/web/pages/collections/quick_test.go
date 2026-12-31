package collections

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

func quickContext(all []collection.Collection) QuickContext {
	return QuickContext{All: all, Target: "page-collections", Counts: func(c collection.Collection) string { return "counts-" + c.ID }}
}

// The card has only a few of the settings. Saving it must not touch the others.
func TestQuickChangesOnlyWhatItShows(t *testing.T) {
	a := newRecorder()
	all, err := a.Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	with := quickContext(all)
	if with.Places, err = a.Places(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		var html strings.Builder
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if err := Quick(NewQuick(c, with)).Render(r.Context(), &html); err != nil {
				t.Error(err)
			}
		})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		form := fieldsOf(t, html.String(), "page-collections-"+c.ID+"-form")
		form.Set(fieldName, "Other")
		save(settingsHandler(a), c.ID, form)
		s := a.set
		if *s.Name != "Other" || *s.Copies != c.Copies || a.version != 7 {
			t.Errorf("%s: saved %+v with version %d", c.ID, s, a.version)
		}
		if s.LabelName != nil || s.Colour != nil || *s.Kind != c.Kind || s.State != nil ||
			s.Archive != nil && (s.Archive.FillGaps != nil || s.Archive.KeepOpenAbove != nil) || s.Snapshot != nil && s.Snapshot.PreCommand != nil {
			t.Errorf("%s: the card changes settings that it does not show: %+v %+v %+v", c.ID, s, s.Archive, s.Snapshot)
		}
		if (s.Archive == nil) != (c.Kind == collection.Snapshot) || (s.Photos == nil) != (c.Kind != collection.Photos) {
			t.Errorf("%s: the settings are those of another kind", c.ID)
		}
	}
}

// A card saves every change at once, so nobody can look at a conflict before it is saved. A
// change of another field by somebody else is none. If both have changed the same one, the
// answer has the card as it is now, and the message what was typed.
func TestQuickAfterSomebodyElse(t *testing.T) {
	a := newRecorder()
	all, err := a.Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ps5 := all[slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == "ps5" })]
	old := NewQuick(ps5, quickContext(all))
	form := func(change url.Values) url.Values {
		v := url.Values{fieldVersion: {old.Settings.Version}, fieldKind: {string(ps5.Kind)}, fieldName: {ps5.Name}, fieldCopies: {strconv.Itoa(ps5.Copies)}, fieldDepth: {strconv.Itoa(ps5.Settings.Archive.ItemDepth)}}
		for _, was := range old.Settings.Was {
			v.Set(was.Name, was.Value)
		}
		maps.Copy(v, change)
		return v
	}
	_, h := handlers(a) // the list has the fragment that the request names
	send := func(v url.Values) *httptest.ResponseRecorder {
		a.did, a.set = nil, collection.Changes{}
		return ask(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("HX-Target", "div#"+listID)
			h.Save(w, r)
		}, "PATCH", "/collections/{id}", "/collections/ps5", v)
	}

	a.change = func(c *collection.Collection) {
		c.Version = 9
		if c.ID == "ps5" {
			c.Name = "Classics"
		}
	}
	rec := send(form(url.Values{fieldDepth: {"4"}}))
	if rec.Code != http.StatusOK || a.version != 9 || *a.set.Archive.ItemDepth != 4 || *a.set.Name != "Classics" || a.set.LabelName != nil {
		t.Errorf("another field: %d with version %d: %+v", rec.Code, a.version, a.set)
	}
	rec = send(form(url.Values{fieldName: {"Mine"}}))
	body := rec.Body.String()
	if rec.Code != http.StatusConflict || len(a.did) != 0 || !strings.HasPrefix(body, `<section id="`+listID+`"`) || !strings.Contains(body, "Classics") || !strings.Contains(body, "in the meantime: Name.") || !strings.Contains(body, "You had typed “Mine”.") {
		t.Errorf("the same field: %d, did %q: %s", rec.Code, a.did, body)
	}

	a.change = func(c *collection.Collection) {
		c.Version, c.Kind = 9, collection.Snapshot
		c.Settings = app.DefaultSettings(collection.Snapshot)
	}
	rec = send(form(url.Values{fieldDepth: {"4"}}))
	if rec.Code != http.StatusConflict || len(a.did) != 0 || !strings.Contains(rec.Body.String(), "in the meantime: Kind.") {
		t.Errorf("another kind: %d, did %q: %s", rec.Code, a.did, rec.Body)
	}
}

// Thousands of folders would make the page of the setup several megabytes long.
func TestQuickOfManyFolders(t *testing.T) {
	c := collection.Collection{ID: "x", Name: "X", Kind: collection.Archive, Copies: 1, Settings: collection.Defaults(collection.Archive)}
	for i := range shownFolders {
		c.Folders = append(c.Folders, collection.Folder{ID: int64(i), Path: "/storage/" + strconv.Itoa(i), Size: new(int64(1000))})
	}
	if vm := NewQuick(c, quickContext(nil)); len(vm.Folders) != shownFolders || vm.MoreFolders != "" || vm.Folders[0].Path != format.Path("/storage/0") {
		t.Errorf("of %d folders, the card shows %d and %q", len(c.Folders), len(vm.Folders), vm.MoreFolders)
	}
	c.Folders = append(slices.Insert(c.Folders, 0, collection.Folder{ID: 500, Path: "/storage/unseen"}), collection.Folder{ID: 501, Path: "/storage/large", Size: new(int64(2000))})
	vm := NewQuick(c, quickContext(nil))
	if len(vm.Folders) != shownFolders || vm.MoreFolders != "and 2 more" || vm.Folders[0].Path != format.Path("/storage/large") || slices.ContainsFunc(vm.Folders, func(f OwnFolderVM) bool { return f.Path == format.Path("/storage/unseen") }) {
		t.Errorf("of %d folders, the card shows %d, first %+v, and %q", len(c.Folders), len(vm.Folders), vm.Folders[0].Path, vm.MoreFolders)
	}
	if !strings.HasPrefix(vm.Amount, format.Bytes(0)+" without 1 folder") {
		t.Errorf("the amount is about the shown folders only: %q", vm.Amount)
	}
	if n := len(newFolderList(c, false).Folders); n != len(c.Folders) {
		t.Errorf("Collection settings shows %d of %d folders", n, len(c.Folders))
	}
}

func TestQuickAmount(t *testing.T) {
	size := func(n int64) *int64 { return &n }
	for _, tt := range []struct {
		folders  []collection.Folder
		scanning bool
		want     string
	}{
		{nil, true, "no folder"},
		{[]collection.Folder{{Size: size(5)}}, false, "4.10 TB"},
		{[]collection.Folder{{Size: size(5)}, {}}, true, "4.10 TB so far"},
		{[]collection.Folder{{}}, false, "not scanned yet"},
		{[]collection.Folder{{Size: size(5)}, {}}, false, "4.10 TB without 1 folder not scanned yet"},
	} {
		c := collection.Collection{Folders: tt.folders, Statistics: catalog.Statistics{Totals: catalog.Totals{Bytes: 4_100_000_000_000}}}
		if got := quickAmount(c, tt.scanning); !strings.HasPrefix(got, tt.want) {
			t.Errorf("%d folders, scanning %t: %q, want %q", len(tt.folders), tt.scanning, got, tt.want)
		}
	}
}

// A card that no suggestion made says how it fills its volumes, where a suggestion says why.
func TestQuickGrows(t *testing.T) {
	vol := func(n int, s library.VolumeState) library.Volume { return library.Volume{Number: n, State: s} }
	for _, tt := range []struct {
		kind    collection.Kind
		volumes []library.Volume
		want    string
	}{
		{collection.Archive, nil, "New files are added to Vol. 1 until it's full, then Vol. 2 continues with new files only."},
		{collection.Photos, []library.Volume{vol(1, library.VolumePlanned)}, "New files are added to Vol. 1 until it's full, then Vol. 2"},
		{collection.Archive, []library.Volume{vol(1, library.VolumeClosed), vol(2, library.VolumeOpen)}, "added to Vol. 2 until it's full, then Vol. 3"},
		{collection.Archive, []library.Volume{vol(1, library.VolumeClosed), vol(2, library.VolumeReplaced)}, "added to Vol. 3 until it's full, then Vol. 4"},
		{collection.Snapshot, nil, "Vol. 1 starts with a full copy, then gets only the changes. When the next snapshot doesn't fit, Vol. 2 starts"},
	} {
		c := collection.Collection{ID: "x", Name: "X", Kind: tt.kind, Copies: 1, Volumes: tt.volumes, Settings: collection.Defaults(tt.kind)}
		if got := NewQuick(c, quickContext(nil)).Grows; !strings.Contains(got, tt.want) {
			t.Errorf("%s with %v: %q, want %q", tt.kind, tt.volumes, got, tt.want)
		}
	}
	c := collection.Collection{ID: "x", Name: "X", Kind: collection.Snapshot, Copies: 1, Settings: collection.Defaults(collection.Snapshot)}
	c.Settings.Snapshot.ChainTapes = 3
	if got := NewQuick(c, quickContext(nil)).Grows; !strings.Contains(got, "on up to 3 tapes. When they are full") {
		t.Errorf("a chain on three tapes: %q", got)
	}
}

// The setup has buttons for the same actions. Its page gets its own fragment, and nothing
// leads away from it.
func TestActionsFromAnotherPage(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday)}
	_, s := handlers(a)
	for name, tt := range map[string]struct {
		do      http.HandlerFunc
		method  string
		pattern string
		form    url.Values
	}{
		"delete": {s.Delete, "DELETE", "/collections/{id}", nil},
		"save":   {s.Save, "PATCH", "/collections/{id}", url.Values{"version": {"7"}, fieldKind: {"archive"}, fieldName: {"Other"}}},
	} {
		do := func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("HX-Target", "div#"+undecidedID) // a fragment that is on none of the pages of these actions
			tt.do(w, r)
		}
		rec := ask(do, tt.method, tt.pattern, strings.Replace(tt.pattern, "{id}", "ps5", 1), tt.form)
		if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Body.String(), `id="`+undecidedID+`"`) {
			t.Errorf("%s: %d to %q: %s", name, rec.Code, rec.Header().Get("HX-Redirect"), rec.Body)
		}
	}
	if len(a.did) != 2 {
		t.Errorf("did %q", a.did)
	}
}

// The setup sends the name as soon as it is typed. If it is refused, the message stands next
// to it, and nothing is rendered again, so what was typed stays to be corrected.
func TestNameIsRefusedInTheSetup(t *testing.T) {
	a := newRecorder()
	_, s := handlers(a)
	send := func(do http.HandlerFunc, method, pattern, path string, form url.Values) *httptest.ResponseRecorder {
		return ask(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("HX-Target", "div#"+undecidedID)
			do(w, r)
		}, method, pattern, path, form)
	}
	change := func() *httptest.ResponseRecorder {
		return send(s.Save, "PATCH", "/collections/{id}", "/collections/ps5", url.Values{"version": {"7"}, fieldKind: {"archive"}, fieldName: {"PS4"}})
	}

	a.err = fault.Invalid("name", "is already taken by the collection PS4.")
	const message = "Name is already taken by the collection PS4."
	rec := change()
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || rec.Header().Get("X-Tapeshelf-Typed") != "keep" {
		t.Errorf("status %d, headers %v", rec.Code, rec.Header())
	}
	if !strings.HasPrefix(body, `<hx-partial hx-target="#`+NameErrorID("ps5")+`"`) || !strings.Contains(body, message) || strings.Contains(body, undecidedID) {
		t.Errorf("%s", body)
	}
	if !strings.Contains(body, "this card") {
		t.Errorf("it does not say what is saved: %s", body)
	}

	// What has nothing to do with the name is above the list, with what is stored.
	a.err = fault.Invalid("copies", "must be from 1 to 3.")
	rec = change()
	if body := rec.Body.String(); rec.Header().Get("X-Tapeshelf-Typed") != "" || strings.Contains(body, "collection-name-error") || !strings.Contains(body, undecidedID) {
		t.Errorf("%v: %s", rec.Header(), body)
	}
}

func TestInsideOf(t *testing.T) {
	a := collection.Collection{ID: "a", Name: "A", Folders: []collection.Folder{{Path: "/storage/x", IncludeSubfolders: true}}}
	b := collection.Collection{ID: "b", Name: "B", Folders: []collection.Folder{{Path: "/storage/x/b"}, {Path: "/storage/xy"}}}
	with := quickContext([]collection.Collection{a, b})
	with.Excluded = []string{"/storage/x/out", "/storage/other"}
	got := ""
	for _, f := range insideOf(a, with) {
		got += f.Path + " " + f.Note + "\n"
	}
	if !strings.Contains(got, "/storage/x/b") || !strings.Contains(got, "/storage/x/out left out") || strings.Contains(got, "/storage/xy") || strings.Contains(got, "other") {
		t.Errorf("inside are\n%s", got)
	}
	if n := len(insideOf(b, with)); n != 0 {
		t.Errorf("B has %d folders inside, want none", n)
	}
}
