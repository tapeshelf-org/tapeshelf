package summaries

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

const (
	tomba   = "games/retro/psx/Tomba! (USA)"
	vagrant = "games/retro/psx/Vagrant Story (USA)"
	ff7     = "games/retro/psx/Final Fantasy VII (USA)"
)

func askEntry(a *changed, path, open string) *httptest.ResponseRecorder {
	return get(a, routes.CollectionSummaryEntry("retro-games")+"?path="+url.QueryEscape(path)+"&open="+url.QueryEscape(open))
}

func onTape(id, name string, copy int, place string, condition library.Condition, bytes int64) collection.OnTapes {
	return collection.OnTapes{Tape: library.Tape{ID: id, Name: name, Copy: copy, Place: place, Condition: condition}, Amount: catalog.Amount{Files: 1, Bytes: bytes}}
}

// folderOn is the folder of an entry with what some tapes have of it, and the tapes that a
// restore reads, by their numbers.
func folderOn(restorable int64, held []collection.OnTapes, reads ...string) func(*app.EntryDetails) {
	return func(e *app.EntryDetails) {
		folder := *e.Files.Folder
		folder.Tapes = held
		e.Files = collection.SelectedEntry{Folder: &folder, Collection: "retro-games", Path: e.Files.Path, Amount: catalog.Amount{Files: int64(len(reads)), Bytes: restorable}}
		for _, id := range reads {
			for _, t := range held {
				if t.Tape.ID == id {
					e.Files.Tapes = append(e.Files.Tapes, t)
				}
			}
		}
	}
}

// fileOn is an entry for one file.
func fileOn(nas catalog.NASStatus, tapes ...collection.OnTapes) func(*app.EntryDetails) {
	return func(e *app.EntryDetails) {
		v := collection.FileVersion{Version: catalog.Version{N: 1, Size: 54e9}}
		for _, t := range tapes {
			v.Locations = append(v.Locations, collection.Location{Tape: t.Tape, Location: catalog.Location{Size: t.Bytes, Readable: t.Tape.Condition == library.OK}})
		}
		f := &collection.File{Path: "/storage/games/ps5/Returnal.pkg", Collection: "retro-games", Versions: []collection.FileVersion{v}}
		f.ID, f.NAS, f.Version = 7, nas, v.Version
		e.Files, _ = f.Select(1, "home")
	}
}

// The panel in each state of the mockup "The panel of an entry".
func TestPanel(t *testing.T) {
	one := func(condition library.Condition) collection.OnTapes {
		return onTape("T001", "PS5 Vol. 1", 1, "home", condition, 54e9)
	}
	two := onTape("T101", "PS5 Vol. 1", 2, "family-house", library.OK, 54e9)
	parts := []collection.OnTapes{onTape("T007", "Retro Games Vol. 1", 1, "home", library.OK, 1.9e9), onTape("T011", "Retro Games Vol. 2", 1, "home", library.OK, 1.5e9)}
	for name, c := range map[string]struct {
		path   string
		change func(*app.EntryDetails)
	}{
		"one-tape":    {vagrant, nil},
		"deleted":     {tomba, nil},
		"not-on-tape": {"games/retro/psx/Ape Escape (USA)", nil},
		"versions":    {ff7, nil},
		"two-copies":  {vagrant, fileOn(catalog.Present, one(library.OK), two)},
		"copy-left":   {vagrant, fileOn(catalog.Deleted, one(library.Lost), two)},
		"only-lost":   {tomba, folderOn(0, []collection.OnTapes{onTape("T007", "Retro Games Vol. 1", 1, "home", library.Lost, 520e6)})},
		"in-parts":    {vagrant, folderOn(3.4e9, parts, "T007", "T011")},
	} {
		a := everyday()
		a.entry = c.change
		rec := askEntry(a, c.path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", name, rec.Code)
		}
		golden.Check(t, "panel-"+name, templ.Raw(rec.Body.String()))
	}
}

// What the mockups do not show.
func TestPanelInOtherStates(t *testing.T) {
	tape := onTape("T007", "Retro Games Vol. 1", 1, "home", library.OK, 5e9)
	damaged := onTape("T008", "Retro Games Vol. 2", 1, "home", library.Damaged, 5e9)
	lost := onTape("T009", "Retro Games Vol. 3", 1, "", library.Lost, 5e9)
	inside := func(f func(*collection.FolderEntry)) func(*app.EntryDetails) {
		return func(e *app.EntryDetails) {
			folderOn(0, nil)(e)
			f(e.Files.Folder)
		}
	}
	and := func(all ...func(*app.EntryDetails)) func(*app.EntryDetails) {
		return func(e *app.EntryDetails) {
			for _, f := range all {
				f(e)
			}
		}
	}
	for name, c := range map[string]struct {
		change    func(*app.EntryDetails)
		want, not string
	}{
		"in the drive": {and(folderOn(5e9, []collection.OnTapes{tape}, "T007"), func(e *app.EntryDetails) { e.InDrive = []string{"T007"} }), "Retro Games Vol. 1 · in the drive<", "asks for"},
		"another generation": {and(folderOn(5e9, []collection.OnTapes{tape}, "T007"), func(e *app.EntryDetails) { e.CannotRead = []string{"T007"} }),
			"Retro Games Vol. 1 · no drive here can read it<", "at Home"},
		// The order is that of the restore, and what cannot be read is at the end.
		"the order of the restore":  {folderOn(10e9, []collection.OnTapes{lost, tape, onTape("T011", "Retro Games Vol. 4", 1, "home", library.OK, 5e9)}, "T011", "T007"), "A restore asks for T011, then T007.", "cannot"},
		"damaged":                   {folderOn(0, []collection.OnTapes{damaged}), "Retro Games Vol. 2 · damaged · at Home", "turns up"},
		"damaged and lost":          {folderOn(0, []collection.OnTapes{damaged, lost}), `If T009 turns up, <a href="/tapes?tape=T009">mark it as found</a>.`, "T008 turns up"},
		"kept for later":            {inside(func(f *collection.FolderEntry) { f.Files, f.LaterFiles = 2, 2 }), "kept for later, so no tape has it", ">Restore<"},
		"under another path":        {inside(func(f *collection.FolderEntry) { f.Files = 2 }), "they were written under another path", ">Restore<"},
		"never on a tape, and gone": {inside(func(f *collection.FolderEntry) { f.Files, f.Gone = 0, 2 }), "It cannot be restored, because no tape that can be read has it.", ">Restore<"},
		"a folder that was moved":   {inside(func(f *collection.FolderEntry) { f.Files, f.Gone, f.Moved = 0, 2, 2 }), "moved on the NAS", "deleted from NAS"},
		"being written": {inside(func(f *collection.FolderEntry) {
			f.Files, f.WaitingFiles, f.Writer = 2, 2, &collection.Writer{Tape: "T011", Begun: true}
		}), "being written to T011", ">Restore<"},
		"something new": {and(folderOn(5e9, []collection.OnTapes{tape}, "T007"), func(e *app.EntryDetails) { e.Files.Folder.Files, e.Files.Folder.WaitingFiles = 9, 2 }),
			"2 files are new on the NAS, and no tape has them yet.", "btn--primary"},
		"moved":           {and(fileOn(catalog.Moved, tape), func(e *app.EntryDetails) { e.Files.File.MovedTo = "/storage/b" }), "moved on the NAS to /storage/b", "btn--primary"},
		"no files at all": {func(e *app.EntryDetails) { e.Files = collection.SelectedEntry{} }, "It cannot be restored", "Show in Files"},
		// Nothing in an entry is more than text, and a link leads to the web or nowhere.
		"hostile": {func(e *app.EntryDetails) {
			e.Entry.Title, e.Entry.Description, e.Entry.Tags = "<b>x", "<script>1</script>", []string{"<i>"}
			e.Entry.Fields = map[string]any{"platform": []string{"<u>"}, "genre": 1.5}
			e.Entry.Links = map[string]string{"a": "javascript:alert(1)", "b": "//host", "c": `https://host/"><img>`}
		}, `<a href="https://host/&#34;&gt;&lt;img&gt;" target="_blank" rel="noopener noreferrer">`, "javascript"},
	} {
		a := everyday()
		a.entry = c.change
		body := askEntry(a, vagrant, "").Body.String()
		if !strings.Contains(body, c.want) || strings.Contains(body, c.not) {
			t.Errorf("%s: %s", name, body)
		}
		for _, tag := range []string{"<b>", "<script", "<i>", "<u>", "<img>"} {
			if strings.Contains(body, tag) {
				t.Errorf("%s: the panel has %s", name, tag)
			}
		}
	}

	// With a tape above the frame, the versions that it does not have are last.
	list := func(tape string) string {
		body := get(everyday(), routes.CollectionSummaryEntry("retro-games")+"?tape="+tape+"&path="+url.QueryEscape(ff7)).Body.String()
		at := func(text string) int { return strings.Index(body, text) }
		if at("<strong>Europe") > at("<strong>USA") || at("<strong>Europe") < 0 {
			t.Errorf("the versions are not in their order: %s", body)
		}
		if strings.Contains(body, "Not on") != (tape != "") {
			t.Errorf("for the tape %q the panel is %s", tape, body)
		}
		return body[at("<strong>Japan"):]
	}
	if !strings.Contains(list(""), "<strong>USA") || strings.Contains(list("T007"), "<strong>USA") {
		t.Error("Japan is not between the others, or not last on the page of T007")
	}
}

// Whatever a view sends as a path, the page shows an entry that the catalog has, or what it has
// shown before.
func TestThePathOfAView(t *testing.T) {
	closed := askEntry(everyday(), "", "").Body.String()
	if strings.Contains(closed, "<section") || strings.Contains(closed, "data-entry") {
		t.Errorf("without a path: %s", closed)
	}
	before := askEntry(everyday(), "", vagrant).Body.String()
	if !strings.Contains(before, "<h2 id=\"summary-title\" tabindex=\"-1\">Vagrant Story</h2>") {
		t.Errorf("the open entry is %s", before)
	}
	for _, path := range []string{"games/retro/psx/Tomba!", "../" + tomba, "/" + tomba, "<img src=x onerror=alert(1)>", `"><script>alert(1)</script>`, "\x00", tomba + "\x00", "\xff",
		strings.Repeat("a", maxPath+1), strings.Repeat("ż", maxPath/2+1)} {
		a := everyday()
		if rec := askEntry(a, path, ""); rec.Code != http.StatusOK || rec.Body.String() != closed {
			t.Errorf("%.40q: status %d, %s", path, rec.Code, rec.Body)
		}
		if len(path) > maxPath && len(a.asked) > 0 {
			t.Errorf("the catalog was asked for %d bytes", len(path))
		}
		if rec := askEntry(a, path, vagrant); rec.Body.String() != before {
			t.Errorf("%.40q does not leave the open entry alone: %s", path, rec.Body)
		}
	}
	a := everyday()
	askEntry(a, strings.Repeat("a", maxPath), "")
	if len(a.asked) != 1 {
		t.Error("the catalog was not asked for the longest path")
	}
	a.broken = true
	if rec := askEntry(a, tomba, ""); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "I/O") {
		t.Errorf("with a broken catalog: %d %s", rec.Code, rec.Body)
	}
}

// A link to an entry comes with the panel, and one to an entry that is gone with the page.
func TestALinkToAnEntry(t *testing.T) {
	for _, s := range []fixture.Scenario{fixture.Everyday, fixture.Migration} {
		rec := get(&changed{App: fixture.Open(s)}, routes.CollectionSummaryEntryOpen("retro-games", "T007", tomba))
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, ">Tomba!</h2>") || !strings.Contains(body, `data-summary-side open`) || !strings.Contains(body, `name="tape" value="T007"`) {
			t.Errorf("status %d, %s", rec.Code, body)
		}
	}
	rec := get(everyday(), routes.CollectionSummaryEntryOpen("retro-games", "", "games/none"))
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "data-entry") || !strings.Contains(body, "data-summary-side") || strings.Contains(body, `data-summary-side open`) {
		t.Errorf("an entry that is gone: status %d, %s", rec.Code, body)
	}
}

// selecting asks for the panel with what is selected and what somebody has done with it.
func selecting(a *changed, open string, fields ...string) string {
	q := url.Values{"open": {open}}
	for i := 0; i < len(fields); i += 2 {
		q.Add(fields[i], fields[i+1])
	}
	return get(a, routes.CollectionSummaryEntry("retro-games")+"?"+q.Encode()).Body.String()
}

// The fields of the box, which go to the page Restore.
func picksIn(body string) (all []string) {
	for part := range strings.SplitSeq(body, `<input type="hidden" name="`) {
		if name, rest, ok := strings.Cut(part, `" value="`); ok && !strings.Contains(name, "<") {
			value, _, _ := strings.Cut(rest, `"`)
			all = append(all, name+"="+value)
		}
	}
	return all
}

const (
	inTomba   = "retro-games:/storage/" + tomba
	inVagrant = "retro-games:/storage/" + vagrant
	ff7All    = "retro-games:/storage/games/retro/psx/Final Fantasy VII "
)

func TestSelection(t *testing.T) {
	golden.Check(t, "panel-several", templ.Raw(selecting(everyday(), ff7, "folder", inTomba, "folder", ff7All+"(USA)", "folder", ff7All+"(Europe)")))

	for name, c := range map[string]struct {
		fields      []string
		want, title string
	}{
		"a tick":               {[]string{"add", "folder=" + inTomba}, "folder=" + inTomba, "1 selected"},
		"another":              {[]string{"folder", inTomba, "add", "folder=" + inVagrant}, "folder=" + inTomba + " folder=" + inVagrant, "2 selected"},
		"taken away":           {[]string{"folder", inTomba, "folder", inVagrant, "drop", "folder=" + inTomba}, "folder=" + inVagrant, "1 selected"},
		"select all":           {[]string{"folder", inTomba, "all", ff7}, "folder=" + inTomba + " folder=" + ff7All + "(Europe) folder=" + ff7All + "(USA)", "3 selected"},
		"all but one":          {[]string{"all", ff7, "drop", "folder=" + ff7All + "(USA)"}, "folder=" + ff7All + "(Europe)", "1 selected"},
		"all of another entry": {[]string{"all", tomba}, "", ""},
		"all of nothing":       {[]string{"all", "games/none"}, "", ""},
		"without an entry":     {[]string{"folder", "retro-games:/storage/games/retro/psx"}, "folder=retro-games:/storage/games/retro/psx", "1 selected"},
		"clear":                {[]string{"folder", inTomba, "clear", "1"}, "", ""},
		"clear, and a tick":    {[]string{"folder", inTomba, "clear", "1", "add", "folder=" + inVagrant}, "folder=" + inVagrant, "1 selected"},
		"what does not exist":  {[]string{"folder", "retro-games:/storage/none", "file", "999999999", "add", "<b>", "add", "folder=<b>:/x"}, "", ""},
	} {
		body := selecting(everyday(), ff7, c.fields...)
		if got := strings.Join(picksIn(body), " "); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if strings.Contains(body, `id="summary-selected"`) != (c.title != "") || !strings.Contains(body, c.title) || strings.Contains(body, "<b>") {
			t.Errorf("%s: the box is %s", name, body)
		}
	}

	// The ticks are those of the selection, also without a box or a panel.
	body := selecting(everyday(), ff7, "folder", ff7All+"(USA)")
	if strings.Count(body, "data-summary-tick") != 2 || strings.Count(body, " checked") != 1 || !strings.Contains(body, `aria-label="Select Final Fantasy VII (Europe)"`) {
		t.Errorf("the ticks are %s", body)
	}
	if body := selecting(everyday(), "", "folder", inTomba); !strings.Contains(body, "1 selected") || strings.Contains(body, "data-entry") {
		t.Errorf("without a panel: %s", body)
	}
	if body := selecting(everyday(), "games/retro/psx/Ape Escape (USA)"); strings.Contains(body, "data-summary-tick") {
		t.Errorf("what is on no tape can be selected: %s", body)
	}

	// Too much changes nothing, and says so.
	fields := []string{"add", "folder=" + inTomba}
	for n := range routes.MaxSelected {
		fields = append(fields, "file", strconv.Itoa(n+1)+":2")
	}
	a := everyday()
	a.reading = func(r *restoring.Reading) { // the sample data has fewer files
		for n := range routes.MaxSelected {
			f := &collection.File{}
			f.ID, f.N = int64(n+1), 2
			r.Entries = append(r.Entries, collection.SelectedEntry{File: f, Version: 2, Amount: catalog.Amount{Files: 1}})
		}
	}
	if body := selecting(a, tomba, fields...); !strings.Contains(body, "Nothing more was selected") || strings.Contains(body, inTomba+`" type`) || strings.Contains(body, " checked") {
		t.Errorf("with one too many: %s", body)
	}
	fields = append(fields, "file", "500:2")
	if body := selecting(a, "", fields...); !strings.Contains(body, "At most 100 files and folders") || strings.Contains(body, ">Restore<") {
		t.Errorf("with an address that has too many: %s", body)
	}
}

// A tape that was lost after the tick, and a link with a selection.
func TestASelectionThatChanges(t *testing.T) {
	a := everyday()
	a.reading = func(r *restoring.Reading) {
		r.Entries[0].Amount, r.Amount, r.Tapes = catalog.Amount{}, catalog.Amount{}, nil
	}
	if body := selecting(a, "", "folder", inTomba); !strings.Contains(body, "1 of them cannot be restored now") || strings.Contains(body, ">Restore<") || !strings.Contains(body, inTomba) {
		t.Errorf("the box is %s", body)
	}
	a.reading = func(r *restoring.Reading) { r.InDrive = []string{"T007"} }
	if body := selecting(a, "", "folder", inTomba); !strings.Contains(body, "in the drive") {
		t.Errorf("the box is %s", body)
	}

	rec := get(everyday(), routes.CollectionSummary("retro-games")+"?tape=T007&folder="+url.QueryEscape(inTomba))
	if body := rec.Body.String(); !strings.Contains(body, `data-summary-side open aria-labelledby="summary-selected"`) || !strings.Contains(body, "1 selected") {
		t.Errorf("status %d, %s", rec.Code, body)
	}
}
