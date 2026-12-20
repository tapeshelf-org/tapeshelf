package catalog_test

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/media"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func newPhotoLibrary(t testing.TB) *library {
	t.Helper()
	l := newLibrary(t)
	l.photos = true
	l.setKind("photos")
	return l
}

func (l *library) setKind(kind string) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) error {
		all, err := tx.Collections()
		if err != nil {
			return err
		}
		c := all[slices.IndexFunc(all, func(c catalog.Collection) bool { return c.ID == l.collection })]
		c.Kind = kind
		return tx.Set(c)
	})
}

func (l *library) kind() (kind string) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) error {
		all, err := tx.Collections()
		for _, c := range all {
			if c.ID == l.collection {
				kind = c.Kind
			}
		}
		return err
	})
	return kind
}

// taken stores the date of the photo with a content, as the previews do.
func (l *library) taken(text string, at time.Time) {
	l.t.Helper()
	l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) error {
		c, err := q.FindContent(l.t.Context(), gen.FindContentParams{Sha256: catalogtest.Hash(text)[:], CollectionID: l.collection})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return catalog.In(l.t.Context(), q).SetPhotoDetails(l.collection, c.ID, catalog.PhotoDetails{Version: 1, Taken: at})
	}))
}

// randomDetails prefers a photo that a file has now and had before, with another version in
// between, because it notes the same file twice.
func (l *library) randomDetails(r *rand.Rand, files []catalog.File) {
	size, at := int64(r.IntN(9)), time.Date(2020, time.Month(1+r.IntN(3)), 1, 0, 0, r.IntN(3), 0, time.UTC)
	var twice []catalog.File
	for _, f := range files {
		if f.SHA256 != nil && slices.ContainsFunc(f.Versions, func(v catalog.Version) bool { return v.N != f.N && v.SHA256 != nil && *v.SHA256 == *f.SHA256 }) {
			twice = append(twice, f)
		}
	}
	if len(twice) > 0 {
		f := twice[r.IntN(len(twice))]
		if known := l.detailsOf(*f.SHA256); known != nil && !known.Taken.Equal(at) {
			l.datedTwice++
		}
		size = f.Size
	}
	l.taken(strings.Repeat("x", int(size)), at)
}

func (l *library) months(f catalog.PhotoFilter) []catalog.PhotoMonth {
	l.t.Helper()
	return catalogtest.MonthsOf(l.t, l.store, l.collection, f)
}

func (l *library) photosOf(f catalog.PhotoFilter, limit int) []catalog.Photo {
	l.t.Helper()
	return catalogtest.PhotosOf(l.t, l.store, l.collection, f, limit)
}

// described describes photos as "2020-01 T1 a/b.jpg", with a - without a tape.
func (l *library) described(f catalog.PhotoFilter) string {
	l.t.Helper()
	var all []string
	for _, p := range l.photosOf(f, 2) {
		all = append(all, fmt.Sprintf("%s T%d %s", p.Month, p.Tape, p.Path))
	}
	return strings.ReplaceAll(strings.Join(all, ", "), "T0", "-")
}

func (l *library) wantPhotos(when, want string) {
	l.t.Helper()
	if got := l.described(catalog.PhotoFilter{}); got != want {
		l.t.Errorf("%s:\n got %s\nwant %s", when, got, want)
	}
	l.checkPhotos()
}

// checkPhotos compares the list with one that is made from all files, by the rules in
// "Photos and previews" in docs/product.md.
func (l *library) checkPhotos() {
	t := l.t
	t.Helper()
	type shown struct {
		month      catalog.Month
		tape, size int64
		taken      int64
		gone       bool
		hash       string
	}
	if l.kind() != "photos" {
		if got := l.photosOf(catalog.PhotoFilter{}, 100); len(got) > 0 {
			t.Errorf("a collection of another kind has the photos %+v", got)
		}
		return
	}
	var files []catalog.File
	var tree []catalog.Folder
	catalogtest.ReadPhotos(t.Context(), t, l.store, func(tx catalog.Tx) (err error) {
		tree, err = tx.FolderTree(l.collection, "")
		return err
	})
	for _, folder := range tree {
		files = append(files, l.files(folder.ID, 1000)...)
	}
	counts := func(v catalog.Version) bool { return v.SHA256 != nil && catalog.Copies(v.Size, v.Locations) > 0 }
	want := map[int64]shown{}
	for _, f := range files {
		if media.KindOf(f.Path) == media.Other || f.NAS == catalog.Moved {
			continue
		}
		v := f.Version
		if f.NAS != catalog.Present {
			i := len(f.Versions) - 1
			for i >= 0 && !counts(f.Versions[i]) {
				i--
			}
			if i < 0 {
				continue
			}
			v = f.Versions[i]
			if slices.ContainsFunc(files, func(o catalog.File) bool {
				return o.ID != f.ID && o.NAS != catalog.Moved && media.KindOf(o.Path) != media.Other && o.SHA256 != nil && *o.SHA256 == *v.SHA256 &&
					(o.NAS == catalog.Present || o.ID > f.ID || i < len(f.Versions)-1)
			}) {
				continue
			}
		}
		one := shown{size: v.Size, gone: f.NAS != catalog.Present}
		local := v.ModTime.In(time.Local)
		taken := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, time.UTC)
		if v.SHA256 != nil {
			one.hash = v.SHA256.String()
			if d := l.detailsOf(*v.SHA256); d != nil {
				taken = d.Taken
			}
			if counts(v) {
				for _, at := range v.Locations {
					if at.Readable && at.PartOffset == 0 && (one.tape == 0 || at.Tape < one.tape) {
						one.tape = at.Tape
					}
				}
			}
		}
		one.taken, one.month = taken.Unix(), catalog.Month(taken.Year()*100+int(taken.Month()))
		want[f.ID] = one
	}

	got := map[int64]shown{}
	type key struct {
		month catalog.Month
		tape  int64
	}
	type sum struct{ files, bytes, gone int64 }
	sums := map[key]sum{}
	for _, p := range l.photosOf(catalog.PhotoFilter{}, 3) {
		one := shown{month: p.Month, tape: p.Tape, taken: p.Taken.Unix(), gone: p.NAS != catalog.Present}
		one.size = p.Size
		if p.Shown != nil {
			one.hash = p.Shown.String()
			for _, v := range p.Versions {
				if v.SHA256 != nil && *v.SHA256 == *p.Shown {
					one.size = v.Size
				}
			}
		}
		if _, twice := got[p.ID]; twice {
			t.Errorf("%s is there twice", p.Path)
		}
		got[p.ID] = one
		s := sums[key{p.Month, p.Tape}]
		s.files, s.bytes = s.files+1, s.bytes+one.size
		if one.gone {
			s.gone++
		}
		sums[key{p.Month, p.Tape}] = s
	}
	if !maps.Equal(got, want) {
		t.Errorf("the photos are\n%+v\nand should be\n%+v", got, want)
	}
	counted := map[key]sum{}
	months := l.months(catalog.PhotoFilter{})
	for _, m := range months {
		counted[key{m.Month, m.Tape}] = sum{m.Files, m.Bytes, m.Gone}
	}
	if !maps.Equal(counted, sums) {
		t.Errorf("the months are\n%+v\nand should be\n%+v", counted, sums)
	}
	if !slices.IsSortedFunc(months, func(a, b catalog.PhotoMonth) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.Tape, b.Tape))
	}) {
		t.Errorf("the months are not in order: %+v", months)
	}
}

func (l *library) detailsOf(hash catalog.SHA256) *catalog.PhotoDetails {
	l.t.Helper()
	c, err := l.store.Read().FindContent(l.t.Context(), gen.FindContentParams{Sha256: hash[:], CollectionID: l.collection})
	l.must(err)
	details, err := l.PhotoDetails(l.t.Context(), []int64{c.ID})
	l.must(err)
	if d, ok := details[c.ID]; ok {
		return &d
	}
	return nil
}

func TestPhotosNeverDrift(t *testing.T) {
	t.Parallel()
	inAnyOrder(t, func(t *testing.T, steps int, seed uint64) {
		l := newPhotoLibrary(t)
		// Somebody has edited a photo and taken it back, which the steps seldom get to by themselves.
		for i, text := range []string{"x", "xx", "x"} {
			l.record(found("a/a/0.jpg", text, i))
			l.taken(text, day(2020, 1, 1))
			l.archive(1, "a/a/0.jpg", text)
		}
		l.randomSteps(steps, seed)
		if l.datedTwice == 0 {
			t.Error("no photo that a file has twice got another date; change the random steps until one does")
		}
	})
}

var day = func(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 23, 30, 0, 0, time.UTC)
}

// Which files the page Photos shows. The time of every file is in December 2026.
func TestWhichPhotosAreShown(t *testing.T) {
	t.Parallel()
	now := catalog.Month(catalogtest.Now.Local().Year()*100 + int(catalogtest.Now.Local().Month())).String()
	for _, tt := range []struct {
		name string
		do   func(l *library)
		want string
	}{
		{"nobody has read it", func(l *library) { l.record(unread(found("a.jpg", "one", 0))) }, "NOW - a.jpg"},
		{"read, but not the date", func(l *library) { l.record(found("a.jpg", "one", 0)) }, "NOW - a.jpg"},
		{"the date of the photo", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.taken("one", day(2019, 12, 31)) // half an hour before the new year, in any time zone
		}, "2019-12 - a.jpg"},
		{"what is no photo", func(l *library) {
			l.record(found("a.xmp", "one", 0), found("a.txt", "two", 0), found("._a.jpg", "three", 0), found("jpg", "four", 0), found("a.MOV", "five", 0))
		}, "NOW - a.MOV"},
		{"on two tapes", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.archive(2, "a.jpg", "one")
			l.archive(1, "a.jpg", "one")
		}, "NOW T1 a.jpg"},
		{"on two tapes, and the first is lost", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			l.archive(2, "a.jpg", "one")
			l.setReadable(1, false)
		}, "NOW T2 a.jpg"},
		{"written, but not read back", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.write(1, "a.jpg", "one")
		}, "NOW - a.jpg"},
		{"the same photo at two paths", func(l *library) {
			l.record(found("a.jpg", "one", 0), found("b.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
		}, "NOW T1 b.jpg, NOW T1 a.jpg"},
		{"two paths, and one is gone", func(l *library) {
			l.record(found("a.jpg", "one", 0), found("b.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			l.gone(l.at("b.jpg").ID)
		}, "NOW T1 a.jpg"},
		{"two paths, and both are gone", func(l *library) {
			l.record(found("a.jpg", "one", 0), found("b.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			l.gone(l.at("a.jpg").ID, l.at("b.jpg").ID)
		}, "NOW T1 b.jpg"},
		{"gone, and on no tape", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.gone(l.at("a.jpg").ID)
		}, ""},
		{"moved", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			to := found("b.jpg", "one", 0)
			to.MovedFrom = l.at("a.jpg").ID
			l.record(to)
		}, "NOW T1 b.jpg"},
		{"a new version that no tape has", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.taken("one", day(2019, 12, 31))
			l.archive(1, "a.jpg", "one")
			l.record(found("a.jpg", "two", 1))
			l.taken("two", day(2020, 1, 1))
		}, "2020-01 - a.jpg"},
		{"a change was taken back, and then the date is another one", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.taken("one", day(2019, 12, 31))
			l.archive(1, "a.jpg", "one")
			l.record(found("a.jpg", "two", 1))
			l.archive(1, "a.jpg", "two")
			l.record(found("a.jpg", "one", 2)) // the file has this content twice: now, and in its first version
			l.taken("one", day(2020, 2, 1))
		}, "2020-02 T1 a.jpg"},
		{"gone, and a tape has only the old version", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.taken("one", day(2019, 12, 31))
			l.archive(1, "a.jpg", "one")
			l.record(found("a.jpg", "two", 1))
			l.gone(l.at("a.jpg").ID)
		}, "2019-12 T1 a.jpg"},
		{"then another file with the old version comes", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			l.record(found("a.jpg", "two", 1))
			l.gone(l.at("a.jpg").ID)
			l.record(found("b.jpg", "one", 0))
		}, "NOW T1 b.jpg"},
		{"an old version, and then the other file goes again", func(l *library) {
			l.record(found("a.jpg", "one", 0), found("b.jpg", "one", 0))
			l.archive(1, "a.jpg", "one")
			l.record(found("a.jpg", "two", 1))
			l.gone(l.at("a.jpg").ID)
			l.record(found("b.jpg", "three", 1))
		}, "NOW - b.jpg, NOW T1 a.jpg"},
		{"its folder was taken out of the collection", func(l *library) {
			l.record(found("x/a.jpg", "one", 0), found("x/b.jpg", "two", 0))
			l.archive(1, "x/a.jpg", "one")
			l.leave("x")
		}, "NOW T1 x/a.jpg"},
		{"another kind of collection", func(l *library) {
			l.record(found("a.jpg", "one", 0))
			l.setKind("archive")
			l.record(found("b.jpg", "two", 0))
		}, ""},
		{"a collection becomes one of photos", func(l *library) {
			l.setKind("archive")
			l.record(found("x/a.jpg", "one", 0), found("a.txt", "two", 0))
			l.archive(1, "x/a.jpg", "one")
			l.setKind("photos")
		}, "NOW T1 x/a.jpg"},
		{"names that are no UTF-8", func(l *library) {
			l.record(found("Zdj\xeacia/\xff.JPG", "one", 0), found("Zdjęcia/Żółw.heic", "two", 0))
		}, "NOW - Zdjęcia/Żółw.heic, NOW - Zdj\xeacia/\xff.JPG"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newPhotoLibrary(t)
			tt.do(l)
			l.wantPhotos(tt.name, strings.ReplaceAll(tt.want, "NOW", now))
		})
	}
}

// The filter works as the search does.
func TestPhotoFilter(t *testing.T) {
	t.Parallel()
	l := newPhotoLibrary(t)
	l.record(found("Zdjęcia/2019/12/Żółw.heic", "one", 0), found("Zdj\xeacia/2019/\xff 12.JPG", "two", 0), found("Zdjęcia/2020/żaba.jpg", "three", 0), found("Zdjęcia/2020/żaba.xmp", "four", 0))
	l.taken("one", day(2019, 12, 31))
	l.taken("two", day(2019, 12, 30))
	l.taken("three", day(2020, 1, 1))
	l.archive(2, "Zdjęcia/2019/12/Żółw.heic", "one")
	december, err := catalog.ParseMonth("2019-12")
	l.must(err)
	const turtle, broken, frog = "2019-12 T2 Zdjęcia/2019/12/Żółw.heic", "2019-12 - Zdj\xeacia/2019/\xff 12.JPG", "2020-01 - Zdjęcia/2020/żaba.jpg"
	for _, tt := range []struct {
		f    catalog.PhotoFilter
		want []string
	}{
		{catalog.PhotoFilter{}, []string{frog, broken, turtle}},
		{catalog.PhotoFilter{Tape: 2}, []string{turtle}},
		{catalog.PhotoFilter{Tape: 3}, nil},
		{catalog.PhotoFilter{Tape: catalog.NoTape}, []string{frog, broken}},
		{catalog.PhotoFilter{Month: december}, []string{broken, turtle}},
		{catalog.PhotoFilter{Month: december, Tape: 2}, []string{turtle}},
		{catalog.PhotoFilter{Text: "ZOLW"}, []string{turtle}},
		{catalog.PhotoFilter{Text: "zdjecia"}, []string{frog, turtle}},
		{catalog.PhotoFilter{Text: "2019 12"}, []string{broken, turtle}},
		{catalog.PhotoFilter{Text: "2019/12"}, []string{turtle}},
		{catalog.PhotoFilter{Text: "\xff"}, []string{broken}},
		{catalog.PhotoFilter{Text: "a", Month: december}, []string{broken, turtle}},
		{catalog.PhotoFilter{Text: "zaba xmp"}, nil},
		{catalog.PhotoFilter{Text: "  "}, []string{frog, broken, turtle}},
	} {
		if got, want := l.described(tt.f), strings.Join(tt.want, ", "); got != want {
			t.Errorf("%+v:\n got %s\nwant %s", tt.f, got, want)
		}
		files := int64(0)
		for _, m := range l.months(tt.f) {
			files += m.Files
		}
		if files != int64(len(tt.want)) {
			t.Errorf("%+v: the months have %d photos, want %d", tt.f, files, len(tt.want))
		}
	}
	for _, wrong := range []string{"2019", "2019-13", "19-12", "2019-12-01"} {
		if _, err := catalog.ParseMonth(wrong); err == nil {
			t.Errorf("%s is a month", wrong)
		}
	}
}

// A photo gets another place while somebody reads the list.
func TestPhotosChangeWhileTheyAreRead(t *testing.T) {
	t.Parallel()
	l := newPhotoLibrary(t)
	for i := range 5 {
		l.record(found(fmt.Sprintf("%d.jpg", i), fmt.Sprint(i), 0))
		l.taken(fmt.Sprint(i), day(2020, 1, 10+i))
	}
	l.record(found("other.jpg", "other", 0))
	l.taken("other", day(2020, 2, 1))
	january, err := catalog.ParseMonth("2020-01")
	l.must(err)
	read := func(f catalog.PhotoFilter, cursor string) (page paging.Page[catalog.Photo], err error) {
		err = l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			page, err = catalog.In(t.Context(), q).Photos(l.collection, f, paging.Request{Limit: 2, Cursor: cursor})
			return err
		})
		return page, err
	}
	inMonth, all := catalog.PhotoFilter{Month: january}, catalog.PhotoFilter{}
	first, err := read(inMonth, "")
	l.must(err)
	everything, err := read(all, "")
	l.must(err)

	// Another month has nothing to do with it.
	l.taken("other", day(2020, 3, 1))
	if _, err := read(inMonth, first.Next); err != nil {
		t.Fatalf("after a change of another month: %v", err)
	}
	// Neither has a scan that finds nothing new.
	l.record(found("4.jpg", "4", 0))
	if _, err := read(inMonth, first.Next); err != nil {
		t.Fatalf("after a scan without changes: %v", err)
	}
	l.taken("4", day(2020, 1, 1)) // it was the first one, and is the last one now
	_, err = read(inMonth, first.Next)
	if f := new(fault.Error); !errors.As(err, &f) || f.Code != fault.Conflict {
		t.Errorf("after a change of the month: %v", err)
	}
	if _, err := read(all, everything.Next); err != nil {
		t.Errorf("a list of all months has to go on: %v", err)
	}
	// A month that was empty in between is another one, although it looks the same.
	first, err = read(inMonth, "")
	l.must(err)
	for i := range 5 {
		l.taken(fmt.Sprint(i), day(2021, 1, 1))
	}
	for i := range 5 {
		l.taken(fmt.Sprint(i), day(2020, 1, []int{10, 11, 12, 13, 1}[i]))
	}
	if _, err = read(inMonth, first.Next); err == nil {
		t.Error("a month that was empty in between goes on")
	}

	for _, cursor := range []string{"broken", everything.Next} {
		if _, err := read(inMonth, cursor); err == nil {
			t.Errorf("the cursor %q is accepted", cursor)
		}
	}
}

func TestPictureOf(t *testing.T) {
	t.Parallel()
	l := newPhotoLibrary(t)
	l.record(found("a.jpg", "one", 0), unread(found("b.jpg", "two", 0)), found("c.xmp", "three", 0))
	l.archive(1, "a.jpg", "one")
	l.record(found("a.jpg", "four", 1))
	of := func(path string) (p catalog.Picture) {
		catalogtest.ReadPhotos(t.Context(), t, l.store, func(tx catalog.Tx) (err error) {
			p, err = tx.PictureOf(l.at(path).ID)
			return err
		})
		return p
	}
	if p := of("a.jpg"); !p.Photo || p.Collection != l.collection || *p.SHA256 != *catalogtest.Hash("four") {
		t.Errorf("the new version has %+v", p)
	}
	l.gone(l.at("a.jpg").ID)
	if p := of("a.jpg"); *p.SHA256 != *catalogtest.Hash("one") {
		t.Errorf("what a tape has is %+v", p)
	}
	if p := of("b.jpg"); !p.Photo || p.SHA256 != nil {
		t.Errorf("a file that nobody has read has %+v", p)
	}
	if p := of("c.xmp"); p.Photo {
		t.Error("text is a photo")
	}
	err := l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
		_, err := catalog.In(t.Context(), q).PictureOf(999)
		return err
	})
	if f := new(fault.Error); !errors.As(err, &f) || f.Code != fault.NotFound {
		t.Errorf("a file that does not exist: %v", err)
	}
}
