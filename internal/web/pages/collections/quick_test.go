package collections

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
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

// The setup has buttons for the same actions. Its page gets its own fragment, and nothing
// leads away from it.
func TestActionsFromAnotherPage(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday)}
	rd, live := parts(a)
	h, s := New(rd, live, a, now), NewSettings(rd, live, a, now)
	for name, tt := range map[string]struct {
		do      http.HandlerFunc
		method  string
		pattern string
		form    url.Values
	}{
		"create": {h.Create, "POST", "/collections", typed()},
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
	if len(a.did) != 3 {
		t.Errorf("did %q", a.did)
	}

	// A folder can come without its subfolders.
	ask(s.AddFolder, "POST", "/collections/{id}/folders", "/collections/ps5/folders", url.Values{fieldFolder: {"/storage/cloud"}, fieldInclude: {"false"}})
	if last := a.did[len(a.did)-1]; last != "add ps5{/storage/cloud false}" {
		t.Errorf("did %q", last)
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
