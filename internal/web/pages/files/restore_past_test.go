package files

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

var (
	field   = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)
	selects = regexp.MustCompile(`(?s)<select name="([^"]+)".*?<option value="([^"]*)" selected`)
	boxes   = regexp.MustCompile(`type="checkbox" name="(\w+)" value="([^"]*)"( checked)?( disabled)?`)
	lists   = regexp.MustCompile(`<h2>([^<]*)</h2>`)
)

// sent is what a browser would send with the form that it shows, changed by some fields.
func sent(page string, change url.Values) string {
	q := url.Values{}
	for _, m := range field.FindAllStringSubmatch(page, -1) {
		q.Add(m[1], html.UnescapeString(m[2]))
	}
	for _, m := range selects.FindAllStringSubmatch(page, -1) {
		q.Set(m[1], html.UnescapeString(m[2]))
	}
	for _, m := range boxes.FindAllStringSubmatch(page, -1) {
		if m[3] != "" && m[4] == "" {
			q.Add(m[1], html.UnescapeString(m[2]))
		}
	}
	for name, values := range change {
		q[name] = append([]string(nil), values...)
	}
	return routes.Restore() + "?" + q.Encode()
}

// Somebody has deleted something, and does not know its name. The number in the table leads to the
// list, and one click selects all of it, as it was before.
func TestWhatWasDeleted(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	link := routes.RestoreView{Collection: "projects-docs", AsOf: midYear, Only: "deleted"}
	page := a.get(routes.RestoreWith(link)).Body.String()
	for _, want := range []string{
		"This is the past: Projects &amp; docs on Jun 30, 2026", "88 files were deleted by Sep 30, 2026", "The snapshot of Jun 30, 2026 has them, and the next one does not.",
		"Deleted by Sep 30, 2026 · 88", "umowa-najmu-2021.pdf", "docs/umowy/", "6 deleted files", "34 deleted files", "48 deleted files", "Select all 88",
		"moved on the NAS to /storage/projects/homelab/note-0002.md", copy.RestoreNow, `class="restore-as-of"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page does not have %q", want)
		}
	}
	if got := strings.Count(page, `class="restore-inside"`); got != 88 {
		t.Errorf("the list has %d files, want all 88 at once", got)
	}

	all := a.form(sent(page, url.Values{"all": {"1"}})).Body.String()
	if got := ticked(all); !strings.Contains(got, "folder=projects-docs.deleted:/storage") || !strings.Contains(all, "Restore 88 files") ||
		!strings.Contains(all, "Restore as of Jun 30, 2026") || !strings.Contains(all, "As it was on Jun 30, 2026") || strings.Contains(all, "Select all 88") {
		t.Errorf("everything on the list is %q", got)
	}
	if strings.Count(all, " disabled aria-label") != 88+3 || !strings.Contains(all, "already in /storage") {
		t.Error("what is in the selected folder can be ticked once more")
	}
	params := a.planned(t, all)
	if params.AsOf == nil || params.AsOf.Format(time.RFC3339) != midYear || len(params.Folders) != 1 || params.Folders[0].Only != catalog.OnlyDeleted || params.Folders[0].Path != "/storage" {
		t.Errorf("the plan is for %+v", params)
	}

	// One folder, and one file of another one.
	some := a.form(sent(page, url.Values{"folder": {"projects-docs.deleted:/storage/docs/umowy"}, "file": {"6500007"}})).Body.String()
	if !strings.Contains(some, "Restore 7 files") || !strings.Contains(some, "Selected: 7 files") || !strings.Contains(some, "7 files selected · go to the restore") {
		t.Errorf("a folder and a file are %q", ticked(some))
	}
}

// What is selected belongs to one time. With another one, nothing of it stays.
func TestAnotherTime(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	view := routes.RestoreView{Collection: "projects-docs", AsOf: midYear, Only: "deleted", Files: []string{"6500004:1"}}
	page := a.get(routes.RestoreWith(view)).Body.String()
	if ticked(page) != "file=6500004" || !strings.Contains(page, "Restore 1 file") {
		t.Fatalf("a link selects %q", ticked(page))
	}
	const spring, autumn = "2026-03-31T01:00:00Z", "2026-09-30T01:00:00Z"
	for what, tt := range map[string]struct {
		change    url.Values
		has, only string
		dropped   bool
	}{
		"another part":       {url.Values{"only": {"replaced"}}, "Jun 30, 2026", "replaced", false},
		"an earlier one":     {url.Values{"as_of": {spring}}, "Mar 31, 2026", "deleted", true},
		"the newest one":     {url.Values{"as_of": {autumn}}, "Sep 30, 2026", "", true}, // nothing can be deleted after it
		"now":                {url.Values{"as_of": {""}}, "", "", true},
		"the button":         {url.Values{"latest": {"1"}}, "", "", true},
		"another collection": {url.Values{"collection": {"photos"}}, "", "", true},
	} {
		body := a.form(sent(page, tt.change)).Body.String()
		fields := map[string]string{}
		for _, m := range selects.FindAllStringSubmatch(body, -1) {
			fields[m[1]] = m[2]
		}
		if past := strings.Contains(body, "This is the past"); past != (tt.has != "") || past && !strings.Contains(body, "Projects &amp; docs on "+tt.has) || fields["only"] != tt.only {
			t.Errorf("%s: the past is shown: %v, with %v", what, past, fields)
		}
		if strings.Contains(body, copy.RestoreDropped) != tt.dropped || (ticked(body) == "") != tt.dropped {
			t.Errorf("%s: %q is still selected", what, ticked(body))
		}
		if again := a.form(sent(body, nil)).Body.String(); strings.Contains(again, copy.RestoreDropped) {
			t.Errorf("%s: the note stays", what)
		}
	}
	// From now to the past, too.
	now := a.get(routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", Folders: []string{"projects-docs:/storage/docs"}})).Body.String()
	if body := a.form(sent(now, url.Values{"as_of": {midYear}})).Body.String(); ticked(body) != "" || !strings.Contains(body, copy.RestoreDropped) {
		t.Errorf("the last versions stay selected for the past: %q", ticked(body))
	}
}

// A link can have any time. From then on, the page is about exactly one snapshot.
func TestAnyTime(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	page := a.get(routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: "2026-08-01T12:00:00Z", Only: "deleted", Files: []string{"6500004"}})).Body.String()
	again := a.form(sent(page, nil)).Body.String()
	if at := a.planned(t, again).AsOf; ticked(again) != "file=6500004" || at == nil || at.Format(time.RFC3339) != midYear {
		t.Errorf("after one more look, %q is selected as of %v", ticked(again), at)
	}
}

// A folder that is selected in one part is not selected in another one.
func TestPartsOfOneFolder(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	view := routes.RestoreView{Collection: "projects-docs", AsOf: midYear, Only: "deleted", Path: "/storage/docs", Folders: []string{"projects-docs.replaced:/storage/projects", "projects-docs.new:/storage/docs"}}
	body := a.get(routes.RestoreWith(view)).Body.String()
	if strings.Contains(body, " disabled aria-label") || strings.Contains(body, "already in") || !strings.Contains(body, "Select 1,204 replaced files in /storage/projects/") {
		t.Errorf("what is deleted counts as selected: %q", ticked(body))
	}
}

func TestPastLists(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for what, tt := range map[string]struct {
		view routes.RestoreView
		want []string
	}{
		"any time":            {routes.RestoreView{AsOf: "2026-08-01T12:00:00Z"}, []string{"Nothing was taken at Aug 1, 13:00. This is the last snapshot before it.", "22,016 files on Jun 30, 2026", "docs/<", "projects/<"}},
		"before the first":    {routes.RestoreView{AsOf: "2020-01-01T00:00:00Z", Folders: []string{"projects-docs:/storage"}}, []string{"not: This is the past", copy.RestoreNow}},
		"no time":             {routes.RestoreView{AsOf: "yesterday"}, []string{"“yesterday” is no time.", "not: This is the past"}},
		"nothing after it":    {routes.RestoreView{AsOf: "2026-12-01T00:00:00Z", Only: "deleted"}, []string{copy.RestoreNoNext, "not: type=\"checkbox\""}},
		"no such part":        {routes.RestoreView{AsOf: midYear, Only: "lost"}, []string{"not: type=\"checkbox\""}},
		"no such folder":      {routes.RestoreView{AsOf: midYear, Path: "/storage/none"}, []string{"There is no such folder in the catalog."}},
		"the first one":       {routes.RestoreView{AsOf: "2026-03-31T01:00:00Z"}, []string{"21,647 files on Mar 31, 2026", "Deleted by Jun 30, 2026 · 41", "not: New since"}},
		"changed":             {routes.RestoreView{AsOf: midYear, Only: "changed"}, []string{"977 files had changed by Jun 30, 2026", "of Mar 31, 2026, has them with another content", "600 changed files", "377 changed files", "Select all 977"}},
		"a folder of it":      {routes.RestoreView{AsOf: midYear, Only: "changed", Path: "/storage/projects/homelab"}, []string{"600 files had changed", copy.FilesNext}},
		"a search":            {routes.RestoreView{AsOf: midYear, Only: "deleted", Text: "umowa"}, []string{"4 results", "/storage/docs/umowy/umowa-prad-2022.pdf", copy.RestoreSelectShown, "not: aneks"}},
		"a search in a place": {routes.RestoreView{AsOf: midYear, Only: "deleted", Text: "umowa", Path: "/storage/projects"}, []string{copy.RestoreNothing}},
		"only a folder":       {routes.RestoreView{AsOf: midYear, Folders: []string{"projects-docs:/storage/docs"}}, []string{"This is the past", "Restore as of Jun 30, 2026"}},
	} {
		if what != "only a folder" { // then the collection is that of the folder
			tt.view.Collection = "projects-docs"
		}
		body := a.get(routes.RestoreWith(tt.view)).Body.String()
		for _, want := range tt.want {
			text, not := strings.CutPrefix(want, "not: ")
			if strings.Contains(body, text) == not {
				t.Errorf("%s: %q, headings %q", what, want, lists.FindAllString(body, -1))
			}
		}
	}
}

// Files that cannot come back, and those that are not as somebody expects, say so.
func TestOddPast(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	a.past = func(list *collection.PastPage) {
		for i := range min(5, len(list.Items)) {
			f := list.Items[i].File
			switch i {
			case 0:
				f.LeftOut = true
			case 1:
				f.Versions[0].Locations[0].Readable = false
				f.Versions[0].Locations[0].Tape.Condition = library.Lost
			case 2:
				f.Now.NAS = catalog.Present
			case 3:
				f.Now.NAS, f.Now.SHA256 = catalog.Present, &catalog.SHA256{}
			case 4:
				f.Now.NAS = catalog.Left
			}
		}
	}
	body := a.get(routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: midYear, Only: "deleted"})).Body.String()
	for _, want := range []string{copy.RestoreWasLeftOut, copy.RestoreLostTapes, copy.RestoreSameAgain, copy.RestoreOtherNow, copy.FilesLeft} {
		if !strings.Contains(body, want) {
			t.Errorf("the list does not say %q", want)
		}
	}
	if strings.Contains(body, `value="6500001"`) || strings.Contains(body, `value="6500002"`) || !strings.Contains(body, `value="6500003"`) {
		t.Error("the wrong files can be selected")
	}
}

// planned is the restore for which the page asks for a plan.
func (a *recorder) planned(t *testing.T, page string) (r app.Restore) {
	t.Helper()
	m := planOf.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("the page has no plan")
	}
	a.form(html.UnescapeString(m[2]))
	_, params, _ := strings.Cut(a.plans[len(a.plans)-1], " ")
	if err := json.Unmarshal([]byte(params), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// Somebody who looks through the files of today finds those of the past from there.
func TestLinkToTheSnapshots(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	for id, want := range map[string]bool{"projects-docs": true, "photos": false} {
		if got := strings.Contains(a.get(routes.CollectionFiles(id)).Body.String(), `<a class="btn" href="`+routes.Snapshots(id)+`"`); got != want {
			t.Errorf("%s: the page leads to the snapshots: %v", id, got)
		}
	}
}
