package files

import (
	"context"
	"errors"
	"html"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// summaries is the sample data with other answers of the search in summaries.
type summaries struct {
	*recorder
	change func(*collection.SummaryThings)
	broken error
	slow   func() // runs with each page of files
	pages  int
	now    func() time.Time
}

func (a *summaries) SummaryThings(ctx context.Context, s collection.Search, open string, most int) (collection.SummaryThings, error) {
	if a.broken != nil {
		return collection.SummaryThings{}, a.broken
	}
	found, err := a.recorder.SummaryThings(ctx, s, open, most)
	if a.change != nil {
		a.change(&found)
	}
	return found, err
}

func (a *summaries) Search(ctx context.Context, s collection.Search, p paging.Request) (paging.Page[collection.File], error) {
	if a.slow != nil {
		a.pages++
		a.slow()
	}
	return a.recorder.Search(ctx, s, p)
}

// parts splits a page into the strip, which is "" if there is none, and the rest.
func parts(body string) (strip, rest string) {
	from := strings.Index(body, `<section id="restore-summaries"`)
	if from < 0 {
		return "", body
	}
	to := from + strings.Index(body[from:], "</section>")
	return body[from:to], body[:from] + body[to:]
}

var (
	anyBox   = regexp.MustCompile(`type="checkbox" name="(\w+)" value="([^"]*)"`)
	cardName = regexp.MustCompile(`<b dir="auto">([^<]*)</b>`)
)

// boxesOf returns the name and the value of the checkboxes.
func boxesOf(body string) (all []string) {
	for _, m := range anyBox.FindAllStringSubmatch(body, -1) {
		all = append(all, m[1]+"="+html.UnescapeString(m[2]))
	}
	return all
}

// checked are those that are on.
func checked(body string) (all []string) {
	for _, m := range regexp.MustCompile(anyBox.String()+" checked").FindAllStringSubmatch(body, -1) {
		all = append(all, m[1]+"="+html.UnescapeString(m[2]))
	}
	return all
}

func titles(strip string) string {
	var all []string
	for _, m := range cardName.FindAllStringSubmatch(strip, -1) {
		all = append(all, html.UnescapeString(m[1]))
	}
	return strings.Join(all, ", ")
}

const tomba = "folder=retro-games:" + psx + "/Tomba! (USA)"

func TestStrip(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	show := func(query string) (strip, rest string) {
		return parts(a.form(routes.Restore() + "?" + query).Body.String())
	}

	for query, want := range map[string]string{
		"q=tomba":                        "Tomba!, Tomba! 2: The Evil Swine Return",
		"q=tomb":                         "Tomb Raider, Tomb Raider Chronicles, Tomb Raider II, Tomb Raider III, Tomb Raider: The Last Revelation, Tomba!",
		"q=tomba&tape=T005":              "",
		"q=tomba&collection=photos":      "",
		"q=tomba&collection=retro-games": "Tomba!, Tomba! 2: The Evil Swine Return",
		"q=no+such+word":                 "",
		"":                               "",
	} {
		if strip, _ := show(query); titles(strip) != want {
			t.Errorf("%s shows %q", query, titles(strip))
		}
	}
	// What is gone from the NAS is not there if somebody looks for what is.
	if strip, _ := show("q=tomba&include=nas"); titles(strip) != "Tomba! 2: The Evil Swine Return" {
		t.Errorf("on the NAS are %q", titles(strip))
	}
	// None of these has a picture, so there is no place for one, and no path has the word.
	strip, rest := show("q=LODZ")
	if strings.Count(strip, "found-card\"") < 3 || strings.Contains(strip, "found-picture") || !strings.Contains(rest, copy.RestoreNothing) {
		t.Errorf("the strip for documents is\n%s", strip)
	}
	strip, _ = show("q=tomb")
	if !strings.Contains(strip, `<a href="/collections/retro-games/summary?q=tomb">All 7 in Retro Games</a>`) {
		t.Errorf("there is no link to all hits:\n%s", strip)
	}
}

func TestLinksToAllHits(t *testing.T) {
	for _, tt := range []struct {
		n               string
		one, more, frst bool
		want            string
	}{
		{"14", false, false, true, "All 14 in Games"}, {"3", false, false, false, "3 in Games"}, {"1", true, false, true, "1 in Games"},
		{"100", false, true, true, "More than 100 in Games"}, {"100", false, true, false, "more than 100 in Games"}, {"", false, false, true, "More in Games"},
	} {
		if got := copy.FoundAllIn(tt.n, "Games", tt.one, tt.more, tt.frst); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

// The boxes of the strip select the same as those of the list, and none is there twice.
func TestNoBoxTwice(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	raider := thing("psx Tomb Raider")
	for _, query := range []string{"q=tomb", "q=tomba", "q=vagrant", "q=final+fantasy", "q=tomb&versions=" + url.QueryEscape(raider), "q=castlevania", "q=usa"} {
		body := a.form(routes.Restore() + "?" + query).Body.String()
		all := boxesOf(body)
		for i, one := range all {
			if slices.Contains(all[:i], one) {
				t.Errorf("%s: the box %s is there twice", query, one)
			}
		}
		strip, rest := parts(body)
		for _, one := range boxesOf(strip) {
			if strings.Contains(rest, `value="`+html.EscapeString(strings.SplitN(one, "=", 2)[1])+`"`) {
				t.Errorf("%s: %s is also outside of the strip", query, one)
			}
		}
	}

	strip, rest := parts(a.form(routes.Restore() + "?q=tomba").Body.String())
	if !slices.Contains(boxesOf(strip), tomba) || strings.Contains(rest, copy.FoundAboveTicked) || !strings.Contains(rest, copy.FoundAbove) {
		t.Errorf("the strip has %v, and the list no note about it", boxesOf(strip))
	}
	body := a.form(routes.Restore() + "?q=tomba&" + escaped(tomba)).Body.String()
	strip, rest = parts(body)
	if got := ticked(body); html.UnescapeString(got) != tomba || !strings.Contains(strip, "found-card--on") {
		t.Errorf("after a tick in the strip, these are on: %s", got)
	}
	// The files of the folder say that they come along.
	if !strings.Contains(rest, "Restore 4 files") || strings.Count(rest, copy.FoundAboveTicked) == 0 {
		t.Errorf("the rest does not know what is selected above")
	}
	// With another search, the tick goes to the list of what is selected.
	if body := a.form(routes.Restore() + "?q=vagrant&" + escaped(tomba)).Body.String(); html.UnescapeString(ticked(body)) != tomba {
		t.Errorf("after another search, these are on: %s", ticked(body))
	}
	// So it is for an entry that is a file.
	bin, err := a.File(t.Context(), 3_196_325)
	if err != nil {
		t.Fatal(err)
	}
	file := collection.SummaryEntry{Collection: "retro-games", Path: bin.Path, Of: collection.Entry{File: &bin}}
	file.Title = "A disc"
	one := &summaries{recorder: a, change: func(s *collection.SummaryThings) {
		*s = collection.SummaryThings{Things: []collection.SummaryThing{{Versions: []collection.SummaryEntry{file}, Found: 1}}}
	}}
	strip, rest = parts(one.form(routes.Restore() + "?q=vagrant").Body.String())
	if got := boxesOf(strip); !slices.Equal(got, []string{"file=3196325"}) || slices.Contains(boxesOf(rest), got[0]) || len(boxesOf(rest)) != 1 || !strings.Contains(rest, copy.FoundAbove) {
		t.Errorf("the strip has %v, and the list %v", got, boxesOf(rest))
	}
	// What has no summary still has a box in the list, for the file and for what it belongs to.
	w := &summaries{recorder: a, change: func(s *collection.SummaryThings) { *s = collection.SummaryThings{} }}
	if strip, rest := parts(w.form(routes.Restore() + "?q=vagrant").Body.String()); strip != "" || len(boxesOf(rest)) != 2 {
		t.Errorf("without a hit in the summaries, the boxes are %v and the strip is %q", boxesOf(rest), strip)
	}
}

func escaped(field string) string {
	name, value, _ := strings.Cut(field, "=")
	return name + "=" + url.QueryEscape(value)
}

// form is as that of a recorder.
func (a *summaries) form(address string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", address, nil)
	r.Header.Set("HX-Request", "true")
	now := a.now
	if now == nil {
		now = func() time.Time { return golden.Now }
	}
	return serve(a, now, r)
}

func TestVersionsInTheStrip(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	raider, second := thing("psx Tomb Raider"), thing("psx Tomb Raider II")
	ask := func(query string) (strip string, q url.Values) {
		body := a.form(routes.Restore() + "?" + query).Body.String()
		strip, _ = parts(body)
		return strip, hidden(body)
	}
	strip, _ := ask("q=tomb")
	if strings.Contains(strip, "found-versions") || !strings.Contains(strip, `name="show" value="`+raider+`" aria-expanded="false"`) {
		t.Fatalf("the versions are open at first:\n%s", strip)
	}
	strip, q := ask("q=tomb&show=" + url.QueryEscape(raider))
	open := boxesOf(strip[strings.Index(strip, "found-versions"):])
	if len(open) != 2 || !strings.Contains(strip, `name="show" value="" aria-expanded="true"`) || q.Get("versions") != raider {
		t.Errorf("the open versions have %v, and the form %q", open, q.Get("versions"))
	}
	// One at a time, and the same button closes them.
	if strip, q := ask("q=tomb&versions=" + url.QueryEscape(raider) + "&show=" + url.QueryEscape(second)); strings.Count(strip, "found-versions-head") != 1 || q.Get("versions") != second {
		t.Errorf("the form has %q open", q.Get("versions"))
	}
	if strip, q := ask("q=tomb&versions=" + url.QueryEscape(raider) + "&show="); strings.Contains(strip, "found-versions-head") || q.Get("versions") != "" {
		t.Errorf("the versions do not close: %q", q.Get("versions"))
	}
	// "Select all" ticks the versions of this one only.
	body := a.form(routes.Restore() + "?q=tomb&both=1&versions=" + url.QueryEscape(raider)).Body.String()
	if got := strings.Join(checked(body), "\n"); got != strings.Join(open, "\n") {
		t.Errorf("these are on:\n%s\nwant the versions:\n%s", got, strings.Join(open, "\n"))
	}
}

// The strip does not wait for a search in many files, but the page goes on with it.
func TestStripDoesNotWaitForFiles(t *testing.T) {
	now := time.Date(2026, 12, 18, 21, 24, 0, 0, time.UTC)
	a := newRecorder(fixture.Everyday)
	a.empty = 8
	w := &summaries{recorder: a, slow: func() { now = now.Add(200 * time.Millisecond) }}
	w.now = func() time.Time { return now }
	body := w.form(routes.Restore() + "?q=tomba").Body.String()
	if strip, rest := parts(body); w.pages != 2 || strip == "" || !strings.Contains(rest, "hx-trigger") {
		t.Errorf("the page has asked %d times for files", w.pages)
	}
	// The next request of the page has no such limit, nor has a search without a hit in a summary.
	q := hidden(body)
	q.Set("q", "tomba")
	w.pages = 0
	if w.form(routes.Restore() + "?" + q.Encode() + "&round=1"); w.pages <= 2 {
		t.Errorf("the next request has asked %d times for files", w.pages)
	}
	w.pages = 0
	w.change = func(s *collection.SummaryThings) { *s = collection.SummaryThings{} }
	if w.form(routes.Restore() + "?q=tomba"); w.pages <= 2 {
		t.Errorf("a search without a strip has asked %d times", w.pages)
	}
}

// Titles can match only summaries. The file list still reports its own search state.
func TestSummaryHitsWithoutFileMatches(t *testing.T) {
	t.Parallel()
	now := golden.Now
	a := newRecorder(fixture.Everyday)
	a.empty = 8
	w := &summaries{recorder: a, slow: func() { now = now.Add(200 * time.Millisecond) }, now: func() time.Time { return now }}
	body := w.form(routes.Restore() + "?q=LODZ").Body.String()
	strip, rest := parts(body)
	if titles(strip) == "" || w.pages != 2 || !strings.Contains(rest, copy.RestoreLooking) || strings.Contains(rest, copy.RestoreNothing) {
		t.Fatalf("while the files are being searched, strip %q, pages %d, rest:\n%s", titles(strip), w.pages, rest)
	}
	q := hidden(body)
	q.Set("q", "LODZ")
	q.Set("round", "1")
	strip, rest = parts(w.form(routes.Restore() + "?" + q.Encode()).Body.String())
	if titles(strip) == "" || !strings.Contains(rest, copy.RestoreNothing) || strings.Contains(rest, copy.RestoreLooking) {
		t.Errorf("after the files were searched, strip %q, rest:\n%s", titles(strip), rest)
	}
}

func TestStateOfHits(t *testing.T) {
	good, lost := library.Tape{ID: "T001", Condition: library.OK}, library.Tape{ID: "T002", Condition: library.Lost}
	folder := func(f collection.FolderEntry) collection.Entry { return collection.Entry{Folder: &f} }
	onGood := folder(collection.FolderEntry{Tapes: []collection.OnTapes{{}}})
	later := folder(collection.FolderEntry{ListedFolder: catalog.ListedFolder{Folder: catalog.Folder{Totals: catalog.Totals{LaterFiles: 1}}}})
	for name, tt := range map[string]struct {
		entries []collection.SummaryEntry
		want    string
	}{
		"as usual":           {[]collection.SummaryEntry{{OnNAS: true, Tapes: []library.Tape{good, lost}, Of: onGood}}, ""},
		"deleted":            {[]collection.SummaryEntry{{Tapes: []library.Tape{good}, Of: onGood}}, copy.FoundGone},
		"not on tape":        {[]collection.SummaryEntry{{OnNAS: true}}, copy.FoundNotOnTape},
		"for later":          {[]collection.SummaryEntry{{OnNAS: true, Of: later}}, copy.FoundForLater},
		"a file for later":   {[]collection.SummaryEntry{{OnNAS: true, Of: collection.Entry{File: &collection.File{TapeStatus: catalog.Later}}}}, copy.FoundForLater},
		"lost":               {[]collection.SummaryEntry{{OnNAS: true, Tapes: []library.Tape{lost}}}, copy.FoundNoCopy},
		"under another path": {[]collection.SummaryEntry{{OnNAS: true, Tapes: []library.Tape{good}, Of: folder(collection.FolderEntry{})}}, copy.FoundElsewhere},
		"one of two":         {[]collection.SummaryEntry{{OnNAS: true}, {Tapes: []library.Tape{good}}}, "1 " + copy.FoundNotOnTape + ", 1 " + copy.FoundGone},
	} {
		var texts []string
		for _, m := range marksOf(tt.entries) {
			texts = append(texts, m.Text)
		}
		if got := strings.Join(texts, ", "); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
	for title, want := range map[string]string{"Żubr": "Ż", "¡olé!": "O", "007": "0", "…": "", "": "", "写真": "写"} {
		if got := letterOf(title); got != want {
			t.Errorf("the letter of %q is %q", title, got)
		}
	}
}

// While the index is being made after an update, the strip says so, and does not count.
func TestStripOfAnUnfinishedIndex(t *testing.T) {
	a := &summaries{recorder: newRecorder(fixture.Everyday), change: func(s *collection.SummaryThings) { s.Partly = true }}
	if strip, _ := parts(a.form(routes.Restore() + "?q=tomb").Body.String()); !strings.Contains(strip, copy.FoundPartly) || !strings.Contains(strip, "More in Retro Games") {
		t.Errorf("the strip is\n%s", strip)
	}
	if strip, _ := parts(a.form(routes.Restore() + "?q=no+such+word").Body.String()); !strings.Contains(strip, copy.FoundPartly) || strings.Contains(strip, "<ul") {
		t.Errorf("the strip without hits is\n%s", strip)
	}
	a.broken = errors.New("the disk is broken")
	if rec := a.form(routes.Restore() + "?q=tomb"); rec.Code != 500 {
		t.Errorf("a search that fails answers %d", rec.Code)
	}
}
