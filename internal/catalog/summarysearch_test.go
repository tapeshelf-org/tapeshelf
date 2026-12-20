package catalog_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// findSummaries returns the paths of the entries that a search finds.
func (l *library) findSummaries(limit int, s catalog.SummarySearch) []string {
	l.t.Helper()
	found := catalogtest.All(l.t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.FoundSummary], error) {
		return tx.SearchSummaries(s, p)
	}))
	paths := make([]string, len(found))
	for i, f := range found {
		paths[i] = f.Path
	}
	return paths
}

// things describes what FindThings returns, such as "One:a+b,c 1" for a thing with the versions a and
// b that were found and c that was not, and the number of things.
func (l *library) things(s catalog.SummarySearch, most int) string {
	l.t.Helper()
	var text strings.Builder
	l.must(l.store.ReadTx(l.t.Context(), func(q *gen.Queries) error {
		hits, err := catalog.In(l.t.Context(), q).FindThings(s, most)
		for _, thing := range hits.Things {
			fmt.Fprintf(&text, "%s:", thing.Versions[0].Title)
			for i, v := range thing.Versions {
				if i > 0 {
					text.WriteString(map[bool]string{true: "+", false: ","}[i < thing.Found])
				}
				text.WriteString(v.Path)
			}
			text.WriteByte(' ')
		}
		text.WriteString(strconv.Itoa(hits.Count))
		if hits.More {
			text.WriteByte('+')
		}
		if hits.Partly {
			text.WriteString(" partly")
		}
		return err
	}))
	return text.String()
}

// indexRows returns how many rows the index of the summaries has, and fails if one belongs to no
// entry.
func (l *library) indexRows() (rows int) {
	l.t.Helper()
	rows = storetest.Rows(l.t, l.store, "summary_search")
	if used := storetest.Rows(l.t, l.store, "(SELECT DISTINCT search_id FROM summary_entries WHERE search_id IS NOT NULL)"); used != rows {
		l.t.Errorf("the index has %d rows, and the entries use %d", rows, used)
	}
	return rows
}

var searched = []catalog.SummaryEntry{
	{Entry: summary.Entry{Path: "g/ff7", Title: "Final Fantasy VII", Subtitle: "ファイナルファンタジーVII", Year: 1997, Description: "Cloud fights\nShinra.", Tags: []string{"RPG", "3 discs"},
		Fields: map[string]any{"studio": "Square", "rating": 9.5, "platforms": []string{"PlayStation", "PC"}}, Group: "ff", Edition: "Europe"}},
	{Entry: summary.Entry{Path: "g/ff7-us", Title: "Final Fantasy VII", Year: 1997, Group: "ff", Edition: "USA"}},
	{Entry: summary.Entry{Path: "g/zolw", Title: "Żółw i Łódź", Description: "Gęś „Ala” *100%* _x_"}},
	{Entry: summary.Entry{Path: "g/cloud", Title: "The Cloud", Links: map[string]string{"Wiki": "https://example.com/secret"}}},
	{Entry: summary.Entry{Path: "g/part10", Title: "Part 10"}},
	{Entry: summary.Entry{Path: "g/part2", Title: "Part 2", Description: "Cloudless"}},
	{Entry: summary.Entry{Path: "g/zero", Title: "Zero", Fields: map[string]any{"big": 1e21, "small": 1e-7, "zero": 0.0}}},
}

func (l *library) search() {
	l.t.Helper()
	var files []catalog.Found
	for i, e := range searched {
		files = append(files, found(e.Path, strconv.Itoa(i), 0))
	}
	l.record(files...)
	if n := l.summarize(searched...); n != 0 {
		l.t.Fatalf("%d entries have no path", n)
	}
}

func TestSearchSummaries(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.search()
	for text, want := range map[string]string{
		"final":                  "g/ff7 g/ff7-us",
		"VII fantasy":            "g/ff7 g/ff7-us",
		"ANTAS":                  "g/ff7 g/ff7-us", // the middle of a word
		"europe fantasy":         "g/ff7",          // the edition
		"1997 usa":               "g/ff7-us",       // the year
		"square":                 "g/ff7",          // the value of a field
		"studio":                 "",               // not its name
		"playstation 9.5":        "g/ff7",
		"rpg":                    "g/ff7", // a tag
		"discs shinra":           "g/ff7",
		"cloud":                  "g/cloud g/ff7 g/part2",
		"zolw lodz":              "g/zolw",
		"ŻÓŁW":                   "g/zolw",
		"gęś":                    "g/zolw",
		"fińal":                  "g/ff7 g/ff7-us", // also letters with a sign that the text has not
		`"ala"`:                  "g/zolw",
		"*":                      "g/zolw",
		"100%*":                  "g/zolw",
		"_x_":                    "g/zolw",
		`" OR "`:                 "",
		"z":                      "g/zero g/zolw",
		"ze":                     "g/zero",
		"i l":                    "g/ff7 g/ff7-us g/zolw",
		"ファイナ":                   "g/ff7",
		"タ":                      "g/ff7",
		"1e+21":                  "g/zero",
		"1e-7":                   "g/zero",
		"secret":                 "", // the address of a link
		"part10":                 "", // a path
		"nothing like this":      "",
		"final\ufefffantasy":     "g/ff7 g/ff7-us", // a space for JavaScript
		"final\u0085fantasy vii": "g/ff7 g/ff7-us", // and one for Go
	} {
		for _, limit := range []int{1, 50} {
			if got := strings.Join(l.findSummaries(limit, catalog.SummarySearch{Text: text}), " "); got != want {
				t.Errorf("%q finds %q, want %q", text, got, want)
			}
		}
	}
	for text, want := range map[string]string{
		"cloud":          "The Cloud:g/cloud Final Fantasy VII:g/ff7,g/ff7-us Part 2:g/part2 3", // in the title first
		"part":           "Part 2:g/part2 Part 10:g/part10 2",
		"final":          "Final Fantasy VII:g/ff7+g/ff7-us 1",
		"usa":            "Final Fantasy VII:g/ff7-us,g/ff7 1",
		"nothing at all": "0",
	} {
		if got := l.things(catalog.SummarySearch{Text: text, Collection: l.collection}, 6); got != want {
			t.Errorf("the things for %q are %q, want %q", text, got, want)
		}
	}
	if got, want := l.things(catalog.SummarySearch{Text: "cloud", Collection: l.collection}, 1), "The Cloud:g/cloud 3"; got != want {
		t.Errorf("the first thing is %q, want %q", got, want)
	}

	for text, want := range map[string]fault.Code{"": fault.Invalid("q", "").Code, " \ufeff\n": fault.Invalid("q", "").Code, strings.Repeat("x", 201): fault.Invalid("q", "").Code} {
		_, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.FoundSummary], error) {
			return tx.SearchSummaries(catalog.SummarySearch{Text: text}, p)
		})(paging.Request{Limit: 1})
		if codeOf(err) != want {
			t.Errorf("searching for %q: %v", text, err)
		}
	}
	first, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.FoundSummary], error) {
		return tx.SearchSummaries(catalog.SummarySearch{Text: "cloud"}, p)
	})(paging.Request{Limit: 1})
	l.must(err)
	for _, other := range []catalog.SummarySearch{{Text: "final"}, {Text: "cloud", Collection: l.collection}, {Text: "cloud", Tape: 1}, {Text: "cloud", Present: true}} {
		_, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.FoundSummary], error) {
			return tx.SearchSummaries(other, p)
		})(paging.Request{Limit: 1, Cursor: first.Next})
		if codeOf(err) != fault.Invalid("cursor", "").Code {
			t.Errorf("the cursor of another search works for %+v: %v", other, err)
		}
	}
}

// Entries of several collections, on tapes and on the NAS.
func TestSearchSummariesByPlace(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	first := l.collection
	l.record(found("a/1", "1", 0), found("a/2", "2", 0), found("a/3", "3", 0))
	l.verified(l.write(1, "a/1", "1"), l.write(2, "a/1", "1"), l.write(2, "a/2", "2"))
	l.gone(l.at("a/1").ID)
	same := func(paths ...string) []catalog.SummaryEntry {
		all := described(paths...)
		for i := range all {
			all[i].Group = "g"
		}
		return all
	}
	l.summarize(same("a/1=Word 1", "a/2=Word 2", "a/3=Word 3")...)
	l.collection = l.addCollection("other")
	l.record(found("o/1", "4", 0))
	l.summarize(described("o/1=Word")...)

	for want, s := range map[string]catalog.SummarySearch{
		"a/1 a/2 a/3 o/1": {},
		"a/1 a/2 a/3":     {Collection: first},
		"o/1":             {Collection: l.collection},
		"a/1":             {Tape: 1},
		"a/1 a/2":         {Tape: 2},
		"a/2 a/3 o/1":     {Present: true},
		"a/2":             {Tape: 2, Present: true},
		"":                {Tape: 3},
	} {
		s.Text = "word"
		if got := strings.Join(l.findSummaries(1, s), " "); got != want {
			t.Errorf("%+v finds %q, want %q", s, got, want)
		}
	}
	// The number is that of the view, which does not know what is on the NAS.
	for want, s := range map[string]catalog.SummarySearch{
		"Word 1:a/1+a/2+a/3 1": {},
		"Word 1:a/1 1":         {Tape: 1},
		"Word 2:a/2 1":         {Tape: 2, Present: true},
		"1":                    {Tape: 1, Present: true},
		"0":                    {Tape: 3},
	} {
		s.Text, s.Collection = "word", first
		if got := l.things(s, 6); got != want {
			t.Errorf("the things for %+v are %q, want %q", s, got, want)
		}
	}
}

// Whatever texts there are, the index names every entry that a comparison finds, also after runs
// that change some entries, keep some and leave some out. A run that changes nothing writes
// nothing into the index.
func TestTheIndexOfSummariesIsRight(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := newLibraryIn(t, dir)
	r := rand.New(rand.NewPCG(3, 4))
	letters := []rune("aabbc1 _-.ęĘ写'\u0301İß\n\ufeff\u0085")
	text := func(most int) string {
		all := make([]rune, 1+r.IntN(most))
		for i := range all {
			all[i] = letters[r.IntN(len(letters))]
		}
		return string(all)
	}
	var entries []catalog.SummaryEntry
	var files []catalog.Found
	fill := func(e *catalog.SummaryEntry) {
		e.Title, e.Subtitle, e.Description, e.Edition, e.Year = "t"+text(9), text(5), text(20), text(3), r.IntN(3)
		e.Tags, e.Fields = []string{text(4), text(4)}, map[string]any{"a": text(4), "b": []string{text(3)}, "c": float64(r.IntN(200)) / 8}
	}
	for i := range 200 {
		path := fmt.Sprintf("x/%03d", i)
		files = append(files, found(path, path, 0))
		e := catalog.SummaryEntry{Entry: summary.Entry{Path: path}}
		if i%3 == 0 {
			e.Group = strconv.Itoa(i / 9)
		}
		fill(&e)
		entries = append(entries, e)
	}
	l.record(files...)
	l.verified(l.write(1, "x/000", "x/000"), l.write(1, "x/001", "x/001"))
	l.gone(l.at("x/000").ID, l.at("x/001").ID) // a run without them keeps them
	// changed returns how many rows a run has added to the index.
	changed := func() int64 {
		t.Helper()
		next := func() (id int64) {
			l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) (err error) { id, err = q.GetNextSummaryText(t.Context()); return err }))
			return id
		}
		before := next()
		run, err := l.NewSummaryRun(t.Context(), l.collection)
		l.must(err)
		_, err = run.Add(t.Context(), entries)
		l.must(err)
		l.must(run.Keep(t.Context(), func(catalog.SHA256) error { return nil }))
		added := next() - before
		l.must(run.Finish(t.Context(), catalog.Summary{At: catalogtest.Now, GeneratedAt: catalogtest.Now}, still))
		l.must(l.DropSummaryRuns(t.Context(), l.collection))
		return added
	}
	if n := changed(); n != 200 || l.indexRows() != 200 {
		t.Errorf("the first run has added %d texts, and there are %d", n, l.indexRows())
	}
	if n := changed(); n != 0 || l.indexRows() != 200 {
		t.Errorf("a run without changes has added %d texts, and there are %d", n, l.indexRows())
	}
	for i := 50; i < 60; i++ {
		fill(&entries[i])
	}
	entries[61].Links = map[string]string{"a": "https://example.com"} // nobody can search for it
	entries = append(entries[2:100], entries[130:]...)
	if n := changed(); n != 10 || l.indexRows() != 170 {
		t.Errorf("a run with 10 other texts has added %d, and there are %d", n, l.indexRows())
	}

	var searches []string
	for len(searches) < 60 {
		one := []rune(entries[r.IntN(len(entries))].Description)
		at := r.IntN(len(one))
		s := string(one[at:min(len(one), at+1+r.IntN(5))])
		if r.IntN(2) == 0 {
			s += " " + text(3)
		}
		if strings.Trim(s, " \n\ufeff\u0085\u0301") != "" {
			searches = append(searches, s)
		}
	}
	// answers asks for all things, and sorts their versions by path: until the index is there,
	// tapeshelf does not know the order of the titles.
	answers := func() (all []string) {
		for i, s := range searches {
			found := l.findSummaries(7, catalog.SummarySearch{Text: s})
			if i%6 != 0 { // the rest of this takes most of the time
				all = append(all, fmt.Sprintf("%q: %q", s, found))
				continue
			}
			var versions []string
			l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
				hits, err := catalog.In(t.Context(), q).FindThings(catalog.SummarySearch{Text: s, Collection: l.collection}, 1000)
				for _, thing := range hits.Things {
					for i, v := range thing.Versions {
						versions = append(versions, fmt.Sprintf("%s %t %t", v.Path, i < thing.Found, thing.InTitle))
					}
				}
				versions = append(versions, fmt.Sprint(hits.Count))
				return err
			}))
			slices.Sort(versions)
			all = append(all, fmt.Sprintf("%q: %q, %q", s, found, versions))
		}
		return all
	}
	want := answers()
	l.must(l.store.Close())
	storetest.WithoutSummaryIndex(t, dir)
	l.store = storetest.Open(t, dir)
	l.Catalog = catalog.New(l.store)
	if n := l.indexRows(); n != 0 {
		t.Fatalf("the index still has %d rows", n)
	}
	same := func(when string) {
		t.Helper()
		for i, got := range answers() {
			if got != want[i] {
				t.Errorf("%s:\n%s, want\n%s", when, got, want[i])
			}
		}
	}
	same("without the index")
	// A run meanwhile brings its own texts, and the rest follows.
	changed()
	l.must(l.IndexSummaries(t.Context()))
	if n := l.indexRows(); n != 170 {
		t.Errorf("the index has %d rows", n)
	}
	same("with an index that was made anew")
	if n := changed(); n != 0 {
		t.Errorf("a run after that has added %d texts", n)
	}

	l.must(l.EndSummary(t.Context(), l.collection))
	if n := l.indexRows(); n != 2 || !slices.Equal(l.findSummaries(7, catalog.SummarySearch{Text: "t"}), []string{"x/000", "x/001"}) {
		t.Errorf("without the exporter, the index has %d rows", n)
	}
}

// A run takes the place of another one between two pages. No entry comes twice, and none is
// missing that both have.
func TestSearchSummariesWhileARunReplacesThem(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	var files []catalog.Found
	entries := func(from, to int, more string) (all []catalog.SummaryEntry) {
		for i := from; i < to; i++ {
			all = append(all, catalog.SummaryEntry{Entry: summary.Entry{Path: fmt.Sprintf("a/%03d", i), Title: "Match" + more}})
		}
		return all
	}
	for i := range 300 {
		files = append(files, found(fmt.Sprintf("a/%03d", i), strconv.Itoa(i), 0))
	}
	l.record(files...)
	l.summarize(entries(0, 200, "")...)
	search := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.FoundSummary], error) {
		return tx.SearchSummaries(catalog.SummarySearch{Text: "match"}, p)
	})
	var got []string
	for n, p := 0, (paging.Request{Limit: 40}); ; n++ {
		result, err := search(p)
		l.must(err)
		for _, f := range result.Items {
			got = append(got, f.Path)
		}
		if p.Cursor = result.Next; p.Cursor == "" {
			break
		}
		l.summarize(entries(0, 200+20*n, strconv.Itoa(n))...)
	}
	for i := range 200 {
		if path := fmt.Sprintf("a/%03d", i); len(got) < 200 || got[i] != path {
			t.Fatalf("the pages have %q", got)
		}
	}
	if slices.Sort(got); len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Errorf("an entry came twice: %q", got)
	}
}

// Many entries match, so a search does not load all of them.
func TestSearchForWhatManyEntriesHave(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	const entries = 2400
	var files []catalog.Found
	var all []catalog.SummaryEntry
	for i := range entries {
		path := fmt.Sprintf("a/%04d", i)
		files = append(files, found(path, path, 0))
		e := catalog.SummaryEntry{Entry: summary.Entry{Path: path, Title: fmt.Sprintf("Thing %d", entries-i), Description: "common words"}}
		if i%1000 == 7 {
			e.Title += " special common"
		}
		all = append(all, e)
	}
	for some := range slices.Chunk(files, 500) {
		l.record(some...)
	}
	l.summarize(all...)
	if got := l.findSummaries(100, catalog.SummarySearch{Text: "common"}); len(got) != entries || !slices.IsSorted(got) {
		t.Errorf("%d entries were found", len(got))
	}
	for text, want := range map[string]string{
		"common":         "Thing 393 special common:a/2007 Thing 1393 special common:a/1007 Thing 2393 special common:a/0007 Thing 1:a/2399 100+",
		"thing":          "Thing 1:a/2399 Thing 2:a/2398 Thing 3:a/2397 Thing 4:a/2396 100+",
		"special":        "Thing 393 special common:a/2007 Thing 1393 special common:a/1007 Thing 2393 special common:a/0007 3",
		"common special": "Thing 393 special common:a/2007 Thing 1393 special common:a/1007 Thing 2393 special common:a/0007 3",
	} {
		if got := l.things(catalog.SummarySearch{Text: text, Collection: l.collection}, 4); got != want {
			t.Errorf("the things for %q are\n%q, want\n%q", text, got, want)
		}
	}
	// No page has to be full, and each takes a moment only.
	if got := l.findSummaries(100, catalog.SummarySearch{Text: "common", Tape: 1}); len(got) != 0 {
		t.Errorf("an empty tape has %q", got)
	}
}

// The entries of an exporter wait in a file as JSON before they are stored. A list of texts comes
// back from there as another type.
func TestListsFromJSON(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("g/a", "a", 0))
	e := catalog.SummaryEntry{Entry: summary.Entry{Path: "g/a", Title: "Nosferatu"}}
	l.must(json.Unmarshal([]byte(`{"director": ["F. W. Murnau", "Nobody"], "minutes": 94}`), &e.Fields))
	l.summarize(e)
	for _, text := range []string{"murnau", "nobody", "94"} {
		if got := l.findSummaries(10, catalog.SummarySearch{Text: text}); len(got) != 1 {
			t.Errorf("%s finds %v", text, got)
		}
	}
}

// Of two entries with the same path the last one counts, also if they come together.
func TestAPathTwiceInOneRun(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("g/a", "a", 0), found("g/b", "b", 0))
	l.summarize(
		catalog.SummaryEntry{Entry: summary.Entry{Path: "g/a", Title: "First"}}, catalog.SummaryEntry{Entry: summary.Entry{Path: "g/b", Title: "Other"}},
		catalog.SummaryEntry{Entry: summary.Entry{Path: "g/a", Title: "Second"}},
	)
	for text, want := range map[string]string{"first": "", "second": "g/a", "other": "g/b"} {
		if got := strings.Join(l.findSummaries(10, catalog.SummarySearch{Text: text}), " "); got != want {
			t.Errorf("%s finds %q", text, got)
		}
	}
	if n := l.indexRows(); n != 2 {
		t.Errorf("the index has %d rows", n)
	}
}
