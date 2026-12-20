package collection_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	registry "github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// newAlbum is a shelf with a collection of photos. Each is named after the day of its picture.
func newAlbum(t *testing.T, days ...string) *shelf {
	t.Helper()
	l := newLibrary(t, "g", "h")
	l.create("Photos", collection.Photos, "g")
	l.create("Games", collection.Archive, "h")
	s := &shelf{l, l.tapes()}
	s.takePhotos(days...)
	return s
}

// takePhotos records "2019-05-01" as g/2019/2019-05-01.jpg, with ten bytes.
func (s *shelf) takePhotos(days ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	scan, err := s.catalog.StartScan(ctx, catalogtest.Now)
	s.must(err)
	batch := catalog.Batch{Scan: scan, Collection: s.number("photos")}
	for _, day := range days {
		at, err := time.Parse(time.DateOnly, day[:10])
		s.must(err)
		batch.Found = append(batch.Found, catalog.Found{Path: photoAt(day), Item: "g/" + day[:4], Size: 10, ModTime: at, SHA256: catalogtest.Hash(day + "=10bytes")})
	}
	_, err = s.catalog.RecordScan(ctx, batch)
	s.must(err)
	s.must(s.catalog.FinishScan(ctx, scan, catalogtest.Now, nil))
}

func photoAt(day string) string { return "g/" + day[:4] + "/" + day + ".jpg" }

// archive writes photos to a tape and reads them back.
func (s *shelf) archive(id string, days ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	one, err := s.registry.Tape(ctx, id)
	s.must(err)
	var all []catalog.Written
	for i, day := range days {
		at, _ := time.Parse(time.DateOnly, day[:10])
		all = append(all, catalog.Written{Partition: "b", Block: int64(i), Size: 10, Content: &catalog.WrittenContent{File: s.file(photoAt(day)).ID, Size: 10, ModTime: at, SHA256: *catalogtest.Hash(day + "=10bytes")}})
	}
	ids, err := s.catalog.RecordWritten(ctx, one.Row, 1, catalogtest.Now, all)
	s.must(err)
	s.must(s.catalog.Verified(ctx, ids, catalogtest.Now))
}

// chosen returns the days of the photos that a job gets, page by page.
func (s *shelf) chosen(selection collection.Selection, limit int) string {
	s.t.Helper()
	var days []string
	for at := (collection.SelectionCursor{}); !at.Done; {
		list, next, unknown, err := s.Chosen(s.t.Context(), selection, at, limit)
		s.must(err)
		if unknown > 0 {
			return fmt.Sprint(unknown, " unknown")
		}
		for _, f := range list {
			name := f.Path[strings.LastIndex(f.Path, "/")+1:]
			days = append(days, strings.TrimSuffix(name, ".jpg"))
		}
		at = next
	}
	slices.Sort(days)
	return strings.Join(days, " ")
}

func TestSelectedPhotos(t *testing.T) {
	t.Parallel()
	s := newAlbum(t, "2018-12-31", "2019-01-01", "2019-05-01", "2019-05-02", "2019-12-31", "2020-01-01", "2020-06-01")
	first, second := s.tapeOf("photos", 1, 1, 1), s.tapeOf("photos", 2, 2, 1)
	s.archive(first, "2018-12-31", "2019-01-01", "2019-05-01", "2019-05-02")
	s.archive(second, "2019-12-31", "2020-01-01")
	s.tapeOf("games", 3, 1, 1)

	photos := func(months, tape string, except ...string) collection.Selection {
		from, to, _ := strings.Cut(months, "..")
		one := collection.SelectedPhotos{Collection: "photos", FirstMonth: from, LastMonth: to, Tape: tape}
		for _, day := range except {
			one.Except = append(one.Except, s.file(photoAt(day)).ID)
		}
		return collection.Selection{Photos: []collection.SelectedPhotos{one}}
	}
	together := func(all ...collection.Selection) (sum collection.Selection) {
		for _, one := range all {
			sum.Files, sum.Folders, sum.Photos = append(sum.Files, one.Files...), append(sum.Folders, one.Folders...), append(sum.Photos, one.Photos...)
		}
		return sum
	}
	file := func(day string) collection.Selection {
		return collection.Selection{Files: []collection.SelectedFile{{ID: s.file(photoAt(day)).ID}}}
	}
	want := func(name string, selection collection.Selection, want, chosen string) {
		t.Helper()
		if got := s.selected(selection); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
		for _, limit := range []int{1, 2, 100} {
			if got := s.chosen(selection, limit); got != chosen {
				t.Errorf("%s, %d at once: the job gets %s, want %s", name, limit, got, chosen)
			}
		}
	}
	year := photos("2019-01..2019-12", "")
	want("a year", year, "4 files, 40 bytes: T001 3+30, T002 1+10 | 2019-01..2019-12 40", "2019-01-01 2019-05-01 2019-05-02 2019-12-31")
	want("a month", photos("2019-05..2019-05", first), "2 files, 20 bytes: T001 2+20 | 2019-05..2019-05 20", "2019-05-01 2019-05-02")
	want("a tape", photos("..", first), "4 files, 40 bytes: T001 4+40 | .. 40", "2018-12-31 2019-01-01 2019-05-01 2019-05-02")
	// Nothing is left out because of a photo that waits.
	want("everything", photos("..", ""), "6 files, 60 bytes: T001 4+40, T002 2+20 | .. 60", "2018-12-31 2019-01-01 2019-05-01 2019-05-02 2019-12-31 2020-01-01")
	want("since a month", photos("2019-12..", ""), "2 files, 20 bytes: T002 2+20 | 2019-12.. 20", "2019-12-31 2020-01-01")
	want("what only waits", photos("2020-06..2020-06", ""), "0 files, 0 bytes:  | 2020-06..2020-06 0", "")
	// An exception from another year changes nothing.
	want("without some", photos("2019-01..2019-12", "", "2019-05-01", "2019-05-01", "2018-12-31"), "3 files, 30 bytes: T001 2+20, T002 1+10 | 2019-01..2019-12 30", "2019-01-01 2019-05-02 2019-12-31")
	want("without any", photos("2019-05..2019-05", "", "2019-05-01", "2019-05-02"), "0 files, 0 bytes:  | 2019-05..2019-05 0", "")

	want("a photo of the year too", together(file("2019-05-01"), year), "4 files, 40 bytes: T001 3+30, T002 1+10 | g/2019/2019-05-01.jpg 10 in the photos, 2019-01..2019-12 40",
		"2019-01-01 2019-05-01 2019-05-01 2019-05-02 2019-12-31")
	want("the one that was left out", together(file("2019-05-01"), photos("2019-05..2019-05", "", "2019-05-01")), "2 files, 20 bytes: T001 2+20 | g/2019/2019-05-01.jpg 10, 2019-05..2019-05 10", "2019-05-01 2019-05-02")
	want("two tapes", together(photos("..", first), photos("..", second)), "6 files, 60 bytes: T001 4+40, T002 2+20 | .. 40, .. 20", "2018-12-31 2019-01-01 2019-05-01 2019-05-02 2019-12-31 2020-01-01")
	want("one after the other", together(photos("..2019-04", ""), photos("2019-05..", "")), "6 files, 60 bytes: T001 4+40, T002 2+20 | ..2019-04 20, 2019-05.. 40",
		"2018-12-31 2019-01-01 2019-05-01 2019-05-02 2019-12-31 2020-01-01")
	if got := s.selected(together(year, photos("2019-12..", ""))); !strings.HasPrefix(got, "about ") {
		t.Errorf("a month twice is %s, which cannot be exact", got)
	}
	folder := collection.Selection{Folders: []collection.SelectedFolder{{Collection: "photos", Path: s.path("g/2019")}}}
	if got := s.selected(together(folder, year)); !strings.HasPrefix(got, "about ") {
		t.Errorf("a year and its folder are %s, which cannot be exact", got)
	}

	for name, one := range map[string]collection.SelectedPhotos{
		"no such collection": {Collection: "none"},
		"not photos":         {Collection: "games"},
		"no month":           {Collection: "photos", FirstMonth: "2019-13"},
		"no such tape":       {Collection: "photos", Tape: "T099"},
	} {
		selection := collection.Selection{Photos: []collection.SelectedPhotos{one}}
		if got := s.selected(selection); got != "0 files, 0 bytes:  |  | 1 unknown" {
			t.Errorf("%s: %s", name, got)
		}
		if got := s.chosen(selection, 10); got != "1 unknown" {
			t.Errorf("%s: the job gets %s", name, got)
		}
	}
}

// The page counts the photos with the first copy. A restore reads the nearest one.
func TestSelectedPhotosOnACopy(t *testing.T) {
	t.Parallel()
	s := newAlbum(t, "2019-05-01", "2019-05-02")
	first := s.tapeOf("photos", 1, 1, 1)
	s.archive(first, "2019-05-01", "2019-05-02")
	copied := s.tapeOf("photos", 2, 1, 2)
	s.archive(copied, "2019-05-01")
	all := collection.Selection{Photos: []collection.SelectedPhotos{{Collection: "photos", Tape: first}}}
	want := func(name, want string) {
		t.Helper()
		if got := s.selected(all); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	want("both at home", "2 files, 20 bytes: T001 2+20 | .. 20")
	s.change(func(t *registry.Tx) error {
		name := "Family house"
		place, err := t.AddPlace(registry.PlaceChanges{Name: &name})
		if err != nil {
			return err
		}
		_, err = t.Arrive(first, place.ID)
		return err
	})
	want("a copy with only a half", "2 files, 20 bytes: T001 2+20 | .. 20")
	s.archive(copied, "2019-05-02")
	want("the first is away", "2 files, 20 bytes: "+copied+" 2+20 | .. 20")
	byNumber := func(a, b registry.Tape) int { return strings.Compare(a.ID, b.ID) }
	if got, err := s.Selected(t.Context(), all, byNumber); err != nil || len(got.Tapes) != 1 || got.Tapes[0].Tape.ID != first {
		t.Errorf("with another order, the tapes are %+v, %v", got.Tapes, err)
	}
	s.change(func(t *registry.Tx) error { return t.Lose(first) })
	all.Photos[0].Tape = ""
	want("the first is lost", "2 files, 20 bytes: "+copied+" 2+20 | .. 20")
}

// A photo that gets another month while the job reads the list is neither lost nor twice.
func TestPhotosChangeWhileTheyAreChosen(t *testing.T) {
	t.Parallel()
	days := []string{"2019-01-01", "2019-02-01", "2019-03-01", "2019-04-01"}
	s := newAlbum(t, days...)
	s.archive(s.tapeOf("photos", 1, 1, 1), days...)
	all := collection.Selection{Photos: []collection.SelectedPhotos{{Collection: "photos"}}}
	list, next, _, err := s.Chosen(t.Context(), all, collection.SelectionCursor{}, 2)
	s.must(err)
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		var all error
		for day, taken := range map[string]time.Time{"2019-01-01": catalogtest.Now, "2019-04-01": time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)} {
			content, err := q.FindContent(t.Context(), gen.FindContentParams{Sha256: catalogtest.Hash(day + "=10bytes")[:], CollectionID: s.number("photos")})
			all = errors.Join(all, err, catalog.In(t.Context(), q).SetPhotoDetails(s.number("photos"), content.ID, catalog.PhotoDetails{Version: 1, Taken: taken}))
		}
		return all
	}))
	rest, _, _, err := s.Chosen(t.Context(), all, next, 10)
	s.must(err)
	if len(list) != 2 || len(rest) != 2 {
		t.Errorf("the job gets %d and then %d photos, want 2 and 2", len(list), len(rest))
	}
}
