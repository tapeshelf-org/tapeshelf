package files

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// Search is orange until "Restore · add to queue" is there, so a view has one orange button.
func TestSearchIsTheMainButtonUntilRestore(t *testing.T) {
	t.Parallel()
	queue := ui.Action{Label: "Restore · add to queue", URL: routes.QueueJob()}
	reader := ui.WithMay(t.Context(), func(string, string) bool { return false })
	for _, tt := range []struct {
		name   string
		vm     RestoreVM
		reader bool
		want   ui.BtnKind
	}{
		{"nothing found yet", RestoreVM{}, false, ui.BtnPrimary},
		{"found, nothing selected", RestoreVM{Title: "2 files", Hits: []HitVM{{ID: "a"}}}, false, ui.BtnPrimary},
		{"something to restore", RestoreVM{Ready: true, Queue: queue}, false, ui.BtnOutline},
		{"somebody who may only read", RestoreVM{Ready: true, Queue: queue}, true, ui.BtnPrimary},
	} {
		ctx := t.Context()
		if tt.reader {
			ctx = reader
		}
		if got := searchKind(ctx, tt.vm); got != tt.want {
			t.Errorf("%s: Search is %q, want %q", tt.name, got, tt.want)
		}
	}
}

// The field names titles only where a summary can have them, and the list counts its items too.
func TestWordsOfTheSearch(t *testing.T) {
	t.Parallel()
	a := newRecorder(fixture.Everyday)
	for query, want := range map[string][]string{
		"collection=projects-docs": {copy.RestoreFindFiles, "not: " + copy.RestoreFind},
		"collection=retro-games":   {copy.RestoreFind},
		"":                         {copy.RestoreFind},
		"q=dsc_0144":               {"5 results", copy.RestorePreviews},
		"q=tomba":                  {"not: " + copy.RestorePreviews},
	} {
		body := a.form(routes.Restore() + "?" + query).Body.String()
		for _, text := range want {
			if no, without := strings.CutPrefix(text, "not: "); without == strings.Contains(body, no) {
				t.Errorf("%s: %q is wrong", query, text)
			}
		}
	}
	if body := newRecorder(fixture.FreshInstall).form(routes.Restore()).Body.String(); !strings.Contains(body, copy.RestoreFindFiles) {
		t.Error("without an exporter, the field names titles")
	}
}

// A page of a search that ended early because the catalog is large says so, also when the items
// of its files fill it up to a page. Only a page of files is full.
func TestAPageOfASearchIsFullWithItsFiles(t *testing.T) {
	t.Parallel()
	page := func(files, items int) RestoreVM {
		d := restoreData{searches: true, next: "on", ask: request{RestoreView: routes.RestoreView{Text: "a"}}}
		for range files {
			d.hits = append(d.hits, hit{file: &collection.File{}})
		}
		for range items {
			d.hits = append(d.hits, hit{item: &collection.Item{}})
		}
		var vm RestoreVM
		listOfHits(&vm, d, nil, golden.Now)
		return vm
	}
	for _, tt := range []struct {
		files, items int
		title        string
		partly       bool
	}{
		{atOnce, itemsOfHits, "55 results so far", false},
		{atOnce - itemsOfHits, itemsOfHits, "50 results so far", true},
		{atOnce - 1, 0, "49 results so far", true},
	} {
		vm := page(tt.files, tt.items)
		if vm.Title != tt.title || (vm.Partly != "") != tt.partly {
			t.Errorf("%d files and %d items: %q, partly %q; want %q, partly %v", tt.files, tt.items, vm.Title, vm.Partly, tt.title, tt.partly)
		}
	}
}

func TestPathsAreBrokenAtFolders(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"/storage/photos/a&b.NEF": "/storage/<wbr>photos/<wbr>a&amp;b.NEF",
		"/storage/photos/":        "/storage/<wbr>photos/",
		"DSC_0144.NEF":            "DSC_0144.NEF",
		"/":                       "/",
		"":                        "",
	} {
		var got strings.Builder
		if err := brokenAtFolders(file).Render(t.Context(), &got); err != nil || got.String() != want {
			t.Errorf("%q is %q, %v, want %q", file, got.String(), err, want)
		}
	}
}
