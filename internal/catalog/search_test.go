package catalog_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// page is a list that needs a transaction.
func page[T any](l *library, list func(tx catalog.Tx, p paging.Request) (paging.Page[T], error)) func(paging.Request) (paging.Page[T], error) {
	return func(p paging.Request) (result paging.Page[T], err error) {
		ctx := l.t.Context()
		err = l.store.ReadTx(ctx, func(q *gen.Queries) error {
			result, err = list(catalog.In(ctx, q), p)
			return err
		})
		return result, err
	}
}

// codeOf returns the code of an error, or "".
func codeOf(err error) fault.Code {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f.Code
	}
	return ""
}

// find returns the paths that a search finds.
func (l *library) find(limit int, s catalog.Search) []string {
	l.t.Helper()
	files := catalogtest.All(l.t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.File], error) { return tx.Search(s, p) }))
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	return paths
}

// unfinished makes the search compare every file, as without an index.
func (l *library) unfinished() {
	l.t.Helper()
	l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) error { return q.SetSearchProgress(l.t.Context(), 1) }))
}

func TestSearch(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	paths := []string{
		"photos/2019/07/DSC_0144.NEF",
		"photos/2019/07/DSC_0145.NEF",
		"Zdjęcia/Święta u Łukasza/żółw.jpg",
		"Zdje\u0328cia/rozłożone.jpg", // the accent is a character of its own
		"games/Final Fantasy VII (USA)/disc 1.bin",
		"games/Final Fantasy VII (USA)/disc 1.cue",
		`docs/100% "sure" AND (not) a* OR b^2 -c:d.txt`,
		"docs/it’s a test — done.txt",
		"docs/Straße_ÆØ.txt",
		"docs/写真 2020.txt",
		"latin/za\xbf\xf3\xb3\xe6.txt", // ISO 8859-2
		"x/y/z",
		"q",
		"last/one  with   spaces ",
	}
	for i := range 300 { // so that the others are in complete blocks
		paths = append(paths, fmt.Sprintf("fill/%03d.dat", i))
	}
	var all []catalog.Found
	for _, path := range paths {
		all = append(all, unread(found(path, path, 0)))
	}
	l.record(all...)
	tests := map[string][]int{
		"DSC_0144":                    {0},
		"dsc_0144.nef":                {0},
		"nef 2019":                    {0, 1},
		"0145 photos":                 {1},
		"0145 fill":                   nil,
		"07/dsc":                      {0, 1}, // across the end of a folder
		"/photos/2019/07/":            {0, 1},
		"photos/2019/07/DSC_0144.NEF": {0},
		"zdjecia":                     {2, 3},
		"ZDJĘCIA":                     {2, 3},
		"zolw lukasza":                {2},
		"świeta":                      {2},
		"rozlozone":                   {3},
		"disc 1":                      {4, 5},
		"fantasy (usa) bin":           {4},
		"(usa)":                       {4, 5},
		`"sure"`:                      {6},
		`100%`:                        {6},
		"a* b^2":                      {6},
		"-c:d":                        {6},
		"not and or":                  {6},
		`"`:                           {6},
		"*":                           {6},
		"it's":                        {7},
		"- done":                      {7},
		"strasse":                     {8},
		"æø":                          {8},
		"aeo":                         {8},
		"写":                           {9},
		"写真":                          {9},
		"za\xbf":                      {10},
		"za\ufffd\ufffd\ufffd":        {10},
		"z":                           {2, 3, 10, 11},
		"/z":                          {2, 3, 10, 11},
		"y/z":                         {11},
		"q":                           {12},
		"with spaces":                 {13},
		"spaces":                      {13},
		"ones":                        nil, // the words are separate
		"fi ve":                       nil,
		"al fa vi":                    {4, 5},
		"299.dat":                     {313},
		"there is nothing":            nil,
		strings.Repeat("a", 200):      nil,
	}
	for _, way := range []string{"with the index", "without it"} {
		if way == "without it" {
			l.unfinished()
		}
		for text, want := range tests {
			var expected []string
			for _, i := range want {
				expected = append(expected, paths[i])
			}
			for _, limit := range []int{1, 100} {
				if got := l.find(limit, catalog.Search{Text: text}); !slices.Equal(got, expected) {
					t.Errorf("%s, %d on a page: %q finds %q, want %q", way, limit, text, got, expected)
				}
			}
		}
	}
	for _, text := range []string{"", "  ", "\u0301", strings.Repeat("a", 201)} {
		_, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.File], error) {
			return tx.Search(catalog.Search{Text: text}, p)
		})(paging.Request{Limit: 10})
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.BadRequest || f.Details["field"] != "q" {
			t.Errorf("searching for %q: %v", text, err)
		}
	}
}

// Nothing is lost between the index and the comparison, whatever names there are.
func TestSearchFindsWhatAComparisonFinds(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	r := rand.New(rand.NewPCG(1, 2))
	letters := []rune("aabbc1 _-.ęĘ写'\u0301İß")
	name := func(most int) string {
		text := make([]rune, 1+r.IntN(most))
		for i := range text {
			text[i] = letters[r.IntN(len(letters))]
		}
		return string(text)
	}
	folders := []string{"x"}
	for len(folders) < 30 {
		folder := folders[r.IntN(len(folders))] + "/" + name(5)
		if filepath.Clean(folder) == folder {
			folders = append(folders, folder)
		}
	}
	var paths []string
	known := map[string]bool{}
	for _, folder := range folders {
		known[folder] = true
	}
	other := l.addCollection("other")
	first := l.collection
	batches := map[int64][]catalog.Found{}
	for i := range 500 {
		path := folders[r.IntN(len(folders))] + "/" + name(6)
		if known[path] || filepath.Clean(path) != path {
			continue
		}
		known[path] = true
		paths = append(paths, path)
		c := []int64{other, first, first}[i%3]
		if batches[c] = append(batches[c], unread(found(path, path, 0))); len(batches[c]) == 10 { // so that some blocks have files of both
			l.collection = c
			l.record(batches[c]...)
			batches[c] = nil
		}
	}
	var searches []catalog.Search
	for len(searches) < 50 {
		path := []rune(paths[r.IntN(len(paths))])
		at := r.IntN(len(path))
		s := catalog.Search{Text: string(path[at:min(len(path), at+1+r.IntN(8))]), Collection: []int64{0, first, other}[r.IntN(3)]}
		if r.IntN(2) == 0 {
			s.Text += " " + name(3)
		}
		if strings.Trim(s.Text, " \u0301") != "" {
			searches = append(searches, s)
		}
	}
	indexed, total := make([][]string, len(searches)), 0
	for i, s := range searches {
		indexed[i] = l.find(50, s)
		total += len(indexed[i])
	}
	l.unfinished()
	for i, s := range searches {
		if compared := l.find(1000, s); !slices.Equal(indexed[i], compared) {
			t.Errorf("searching for %q in %d finds %q with the index, and %q without", s.Text, s.Collection, indexed[i], compared)
		}
	}
	if total < 200 {
		t.Errorf("only %d files were found", total)
	}
}

// A scan adds and removes files between two pages.
func TestSearchWhileAScanRuns(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	add := func(from, to int) {
		var all []catalog.Found
		for i := from; i < to; i++ {
			all = append(all, unread(found(fmt.Sprintf("a/match %04d", i), "", 0)))
		}
		l.record(all...)
	}
	add(0, 500)
	search := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.File], error) {
		return tx.Search(catalog.Search{Text: "match"}, p)
	})
	var got []string
	p := paging.Request{Limit: 100}
	for n := 0; ; n++ {
		result, err := search(p)
		l.must(err)
		for _, f := range result.Items {
			got = append(got, f.Path)
		}
		if result.Next == "" {
			break
		}
		p.Cursor = result.Next
		switch n {
		case 0:
			l.gone(l.at("a/match 0050").ID, l.at("a/match 0099").ID, l.at("a/match 0100").ID, l.at("a/match 0450").ID) // two that were shown, and two that were not
		case 1:
			add(500, 700)
		}
	}
	var want []string
	for i := range 700 {
		if i != 100 && i != 450 {
			want = append(want, fmt.Sprintf("a/match %04d", i))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("found %d files, want %d:\n%q", len(got), len(want), got)
	}
	if got := l.find(100, catalog.Search{Text: "0450"}); len(got) != 0 {
		t.Errorf("a file that is gone was found: %q", got)
	}
	if got := l.find(100, catalog.Search{Text: "0450", Gone: true}); len(got) != 1 {
		t.Errorf("a file that is gone was not found with Gone: %q", got)
	}
}

// SQLite uses the numbers of files again that were deleted at the end.
func TestSearchAfterACollectionWasDeleted(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	add := func(name string) {
		var all []catalog.Found
		for i := range 300 {
			all = append(all, unread(found(fmt.Sprintf("%s/%d", name, i), "", 0)))
		}
		l.record(all...)
	}
	add("first")
	l.collection = l.addCollection("second")
	add("forgotten")
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).Delete(l.collection) }))
	if got := l.find(100, catalog.Search{Text: "forgotten"}); len(got) != 0 {
		t.Errorf("found %d files of the deleted collection", len(got))
	}
	l.collection = l.addCollection("third")
	l.nextScan()
	add("replacement")
	for text, want := range map[string]int{"forgotten": 0, "replacement": 300, "first": 300, "replacement/299": 1} {
		if got := l.find(100, catalog.Search{Text: text, Collection: 0}); len(got) != want {
			t.Errorf("%s finds %d files, want %d", text, len(got), want)
		}
	}
	if got := l.find(100, catalog.Search{Text: "replacement", Collection: 1}); len(got) != 0 {
		t.Errorf("found %d files in the wrong collection", len(got))
	}
}

func TestCursorOfAnotherSearch(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("a/one", "1", 0)), unread(found("a/two", "2", 0)))
	search := func(s catalog.Search, cursor string) (paging.Page[catalog.File], error) {
		return page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.File], error) { return tx.Search(s, p) })(paging.Request{Limit: 1, Cursor: cursor})
	}
	first, err := search(catalog.Search{Text: "A/ o"}, "")
	l.must(err)
	if first.Next == "" || len(first.Items) != 1 {
		t.Fatalf("the first page is %+v", first)
	}
	if _, err := search(catalog.Search{Text: "o a/"}, first.Next); err != nil {
		t.Errorf("the same words in another order: %v", err)
	}
	for _, s := range []catalog.Search{{Text: "a/"}, {Text: "a/ o", Gone: true}, {Text: "a/ o", Collection: 1}} {
		if _, err := search(s, first.Next); codeOf(err) != fault.BadRequest {
			t.Errorf("%+v accepts the cursor of another search: %v", s, err)
		}
	}
}
