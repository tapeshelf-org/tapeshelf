package catalogtest_test

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// This is the list of a large collection, with each page as it comes to the browser. The
// plans of the queries are in TestCatalogQueryPlans, and test/scale measures them.
func TestManyPhotos(t *testing.T) {
	t.Parallel()
	const photos = 50_000
	st := storetest.New(t)
	c := catalog.New(st)
	collection, err := c.AddCollection(t.Context(), catalog.Collection{Slug: "photos", Name: "Photos", Kind: "photos", LabelName: "Photos", CreatedAt: catalogtest.Now, Settings: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	scan, err := c.StartScan(t.Context(), catalogtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	tape := catalogtest.Tape(t, st, collection)
	storetest.FillPhotos(t, st, collection, scan, tape, photos)

	months := catalogtest.MonthsOf(t, st, collection, catalog.PhotoFilter{})
	sum, read := catalog.PhotoMonth{}, catalogtest.PhotosOf(t, st, collection, catalog.PhotoFilter{}, 1000)
	for _, m := range months {
		sum.Files, sum.Gone, sum.Bytes = sum.Files+m.Files, sum.Gone+m.Gone, sum.Bytes+m.Bytes
		if len(m.Some) != 2 {
			t.Errorf("%s names the contents %v", m.Month, m.Some)
		}
		if m.Tape != 0 && m.Tape != tape {
			t.Errorf("%s is on the tape %d", m.Month, m.Tape)
		}
	}
	if sum.Files != photos || sum.Gone != photos/6 || sum.Bytes != 1000*photos+photos*(photos+1)/2 {
		t.Errorf("the months have %+v", sum)
	}

	seen := make(map[int64]bool, photos)
	order := func(a, b catalog.Photo) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.Tape, b.Tape), b.Taken.Compare(a.Taken), cmp.Compare(b.ID, a.ID))
	}
	for _, p := range read {
		seen[p.ID] = true
		if n := p.ID % 5; p.ID > photos || n != 0 && p.Taken.Unix() != 978307200+p.ID*7919%9000*86400+p.ID%50*60 || (p.ID <= photos/2) != (p.Tape == tape) {
			t.Fatalf("a photo is %+v", p)
		}
	}
	if len(read) != photos || len(seen) != photos || !slices.IsSortedFunc(read, order) {
		t.Errorf("the pages have %d photos, %d different ones", len(read), len(seen))
	}

	// One request does not look at all files for a word.
	for _, text := range []string{"img_0123", "photos/123/", "g", "nothing"} {
		counts := map[[2]int64]int64{}
		for _, p := range read {
			if strings.Contains("/"+strings.ToLower(p.Path), text) {
				counts[[2]int64{int64(p.Month), p.Tape}]++
			}
		}
		got := map[[2]int64]int64{}
		for _, m := range catalogtest.MonthsOf(t, st, collection, catalog.PhotoFilter{Text: text}) {
			got[[2]int64{int64(m.Month), m.Tape}] += m.Files
		}
		if !maps.Equal(got, counts) || (len(got) == 0) != (text == "nothing") {
			t.Errorf("%q: the months have %v, want %v", text, got, counts)
		}
	}
	// This month has 10,000 photos, and only a few fit.
	var rare []catalog.Photo
	unread, pages := catalog.PhotoFilter{Month: 202009, Tape: tape, Text: "00"}, 0
	for _, p := range read {
		if p.Month == unread.Month && p.Tape == tape && strings.Contains(p.Path, "00") {
			rare = append(rare, p)
		}
	}
	found := catalogtest.All(t, 1000, func(r paging.Request) (page paging.Page[catalog.Photo], err error) {
		pages++
		err = st.ReadTx(t.Context(), func(q *gen.Queries) error {
			page, err = catalog.In(t.Context(), q).Photos(collection, unread, r)
			return err
		})
		return page, err
	})
	if !slices.EqualFunc(found, rare, func(a, b catalog.Photo) bool { return a.ID == b.ID }) || len(rare) == 0 {
		t.Errorf("%d photos of a month fit, want %d", len(found), len(rare))
	}
	if pages < 2 {
		t.Errorf("%d pages", pages)
	}
}

// The photos of a library as scans and jobs record it, with the index for the search.
func TestFilterOfALibrary(t *testing.T) {
	t.Parallel()
	const photos = 3000
	st := storetest.New(t)
	made := catalogtest.FillPhotos(t, st, photos)
	collection := made.Collection
	onTapes := map[int64]int64{}
	for _, m := range catalogtest.MonthsOf(t, st, collection, catalog.PhotoFilter{}) {
		onTapes[m.Tape] += m.Files
	}
	if len(onTapes) != len(made.Tapes)+1 || onTapes[made.Copy] != 0 {
		t.Errorf("the photos are on the tapes %v", onTapes)
	}
	read := catalogtest.PhotosOf(t, st, collection, catalog.PhotoFilter{}, 1000)
	if len(read) != photos {
		t.Errorf("the pages have %d photos", len(read))
	}
	for _, text := range []string{"łukasz", "IMG_2001", "e", "days/2001 jpg", "dsc_0144", "im", "nothing"} {
		words := strings.Fields(strings.ReplaceAll(strings.ToLower(text), "ł", "l"))
		want := int64(0)
		for _, p := range read {
			folded := strings.ToLower(strings.ReplaceAll("/"+p.Path, "Łukasz", "lukasz"))
			if !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(folded, word) }) {
				want++
			}
		}
		got := int64(0)
		for _, m := range catalogtest.MonthsOf(t, st, collection, catalog.PhotoFilter{Text: text}) {
			got += m.Files
		}
		if got != want || (want == 0) != (text == "nothing") {
			t.Errorf("%q: the months have %d photos, want %d", text, got, want)
		}
		if n := len(catalogtest.PhotosOf(t, st, collection, catalog.PhotoFilter{Text: text}, 100)); int64(n) != want {
			t.Errorf("%q: the list has %d photos, want %d", text, n, want)
		}
	}
}
