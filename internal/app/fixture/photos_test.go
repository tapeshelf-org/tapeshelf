package fixture

import (
	"bytes"
	"errors"
	"image/jpeg"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// The months say the same as the tapes, the collection and the page What changed.
func TestPhotoMonths(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		months, err := a.PhotoMonths(t.Context(), "photos", app.PhotoFilter{})
		if err != nil {
			t.Fatal(err)
		}
		c := a.home.collection("photos")
		files, size := map[string]int64{}, map[string]int64{}
		for i, m := range months {
			files[m.Tape] += m.Files
			size[m.Tape] += m.Bytes
			if i > 0 && (m.Month > months[i-1].Month || m.Month == months[i-1].Month && m.Tape <= months[i-1].Tape) {
				t.Errorf("%s: %s on %q comes after %s", s, m.Month, m.Tape, months[i-1].Month)
			}
			if m.Files <= 0 || m.Bytes <= 0 {
				t.Errorf("%s: %+v is empty", s, m)
			}
		}
		// Changes divides the bytes among the files and leaves out what is over.
		if files[""] != c.waiting.files || c.waiting.bytes-size[""] >= c.waiting.files {
			t.Errorf("%s: %d files, %d bytes wait, want %+v", s, files[""], size[""], c.waiting)
		}
		onTape := int64(0)
		for _, tp := range a.home.tapes {
			if tp.Collection != "photos" || tp.Copy != 1 {
				continue
			}
			if files[tp.ID] != a.home.contents[tp.ID].files || size[tp.ID] != tp.Usage.Used() {
				t.Errorf("%s: %s has %d files, %d bytes; want %+v, %d", s, tp.ID, files[tp.ID], size[tp.ID], a.home.contents[tp.ID], tp.Usage.Used())
			}
			onTape += files[tp.ID]
		}
		if got := files[""] + onTape - c.gone; got != c.Statistics.Files {
			t.Errorf("%s: %d files are on the NAS, the collection says %d", s, got, c.Statistics.Files)
		}
	}

	months, _ := Open(Everyday).PhotoMonths(t.Context(), "photos", app.PhotoFilter{Tape: "T003"})
	old := int64(0)
	for _, m := range months {
		if want := m.Month < "2016"; (m.Previews == app.PreviewOnTape) != want {
			t.Errorf("the previews of %s are %s", m.Month, m.Previews)
		} else if want {
			old += m.Files
		}
		if want := mockupMonths[m.Month]; want != 0 && m.Files != want {
			t.Errorf("%s has %d files, want %d", m.Month, m.Files, want)
		}
	}
	if old != mockupUntil2015 {
		t.Errorf("%d files until 2015, want %d", old, mockupUntil2015)
	}
}

// What the months count is what the pages of photos have, with each filter.
func TestPhotos(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		seen := map[int64]bool{}
		for _, f := range []app.PhotoFilter{{Month: "2019-12"}, {Month: "2026-11"}, {Text: "2016/07 MOV"}, {Text: "2016/07", Tape: "T005"}, {Tape: app.NoTape, Text: "2026/1"}, {Month: "2016-07"}} {
			months, err := a.PhotoMonths(t.Context(), "photos", f)
			if err != nil {
				t.Fatal(err)
			}
			want, wantBytes := int64(0), int64(0)
			for _, m := range months {
				want += m.Files
				wantBytes += m.Bytes
			}
			files, size, next := int64(0), int64(0), ""
			paths := map[string]bool{}
			for {
				page, err := a.Photos(t.Context(), "photos", f, paging.Request{Limit: 300, Cursor: next})
				if err != nil {
					t.Fatal(err)
				}
				for i, p := range page.Items {
					files++
					size += p.Size
					paths[p.Path] = true
					if p.Size <= 0 || p.TakenAt.Format("2006-01") != strings.ReplaceAll(p.Path[len("/storage/photos/"):][:7], "/", "-") {
						t.Fatalf("%s: %+v", s, p)
					}
					if i > 0 && p.TakenAt.After(*page.Items[i-1].TakenAt) && f.Text == "" {
						t.Errorf("%s: %s is newer than the one before", s, p.Path)
					}
					if f.Month != "" {
						if seen[p.ID] {
							t.Errorf("%s: two files have the number %d", s, p.ID)
						}
						seen[p.ID] = true
					}
				}
				if next = page.Next; next == "" {
					break
				}
			}
			if files != want || size != wantBytes || int64(len(paths)) != files {
				t.Errorf("%s, %+v: %d files with %d names and %d bytes, want %d with %d bytes", s, f, files, len(paths), size, want, wantBytes)
			}
		}
	}
	a := Open(Everyday)
	gone := 0
	page, _ := a.Photos(t.Context(), "photos", app.PhotoFilter{Month: "2016-07"}, paging.Request{Limit: 5000})
	for _, p := range page.Items {
		if p.NAS == catalog.Deleted {
			gone++
		}
	}
	if c := a.home.collection("photos"); int64(gone) != c.gone {
		t.Errorf("%d photos are only on tape, want %d", gone, c.gone)
	}
}

func TestNoPhotos(t *testing.T) {
	a := Open(Everyday)
	for id, want := range map[string]string{"ps5": "PS5 is not a collection of photos.", "nothing": "There is no collection"} {
		if _, err := a.PhotoMonths(t.Context(), id, app.PhotoFilter{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
		if _, err := a.Photos(t.Context(), id, app.PhotoFilter{Text: "a"}, paging.Request{Limit: 1}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// The pictures are small, and only photos whose preview is here have one.
func TestPreview(t *testing.T) {
	a := Open(Everyday)
	for month, want := range map[string]app.PreviewState{"2026-09": app.PreviewLocal, "2016-01": app.PreviewLocal, "2015-12": app.PreviewOnTape} {
		page, err := a.Photos(t.Context(), "photos", app.PhotoFilter{Month: month}, paging.Request{Limit: 1})
		if err != nil || len(page.Items) != 1 || page.Items[0].Preview != want {
			t.Fatalf("%s: %v, %+v", month, err, page)
		}
		picture, err := a.Preview(t.Context(), page.Items[0].ID, 160)
		if want == app.PreviewOnTape {
			if f := new(fault.Error); !errors.As(err, &f) || f.Code != fault.NotFound || f.Message != "This preview is only on T003." {
				t.Errorf("%s: %v", month, err)
			}
			continue
		}
		if err != nil || picture.Type != "image/jpeg" {
			t.Fatalf("%s: %v, %s", month, err, picture.Type)
		}
	}
	if _, err := a.Preview(t.Context(), 1, 160); err == nil {
		t.Error("there is a preview of a file that does not exist")
	}
	size := 0
	for i, p := range pictures() {
		size += len(p)
		if c, err := jpeg.DecodeConfig(bytes.NewReader(p)); err != nil || max(c.Width, c.Height) != 160 {
			t.Errorf("picture %d: %+v, %v", i, c, err)
		}
	}
	if size > 60_000 {
		t.Errorf("all pictures have %d bytes", size)
	}
	if !slices.IsSorted([]string{firstPreview("5y"), firstPreview("1y"), firstPreview("none")}) || firstPreview("10y") != "2016-01" || firstPreview("all") != "" {
		t.Error("the first months with previews are wrong")
	}
}
