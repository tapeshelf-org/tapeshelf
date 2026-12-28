package fixture

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
)

// The months say the same as the tapes, the collection and the page What changed.
func TestPhotoMonths(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		list, err := a.PhotoMonths(t.Context(), "photos", app.PhotoFilter{}, "")
		months := list.Items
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
		if files[""] != c.waiting.files || size[""] != c.waiting.bytes {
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

	list, _ := Open(Everyday).PhotoMonths(t.Context(), "photos", app.PhotoFilter{Tape: "T003"}, "")
	months := list.Items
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
			list, err := a.PhotoMonths(t.Context(), "photos", f, "")
			months := list.Items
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
					if p.Size <= 0 || p.ModTime.Format("2006-01") != strings.ReplaceAll(p.Path[len("/storage/photos/"):][:7], "/", "-") {
						t.Fatalf("%s: %+v", s, p)
					}
					if i > 0 && p.ModTime.After(page.Items[i-1].ModTime) && f.Text == "" {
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
}

// A photo is the same file on every page: on Photos, in its folder, by its number, in the
// search and in the list of changes.
func TestPhotosAreFiles(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		there, states, newest := map[string]collection.File{}, map[catalog.NASStatus]int64{}, time.Time{}
		for next := ""; ; {
			page, err := a.Photos(t.Context(), "photos", app.PhotoFilter{}, paging.Request{Limit: 5000, Cursor: next})
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range page.Items {
				if newest.IsZero() {
					newest = p.ModTime
				}
				if p.ModTime.After(Now) || p.Day != p.ModTime.Format(time.DateOnly) {
					t.Errorf("%s: %s was taken on %s, and has the date %s", s, p.Path, p.Day, p.ModTime)
				}
				if _, ok := there[p.Path]; ok {
					t.Errorf("%s: %s is there twice", s, p.Path)
				}
				there[p.Path] = p.File
				states[p.NAS]++
			}
			if next = page.Next; next == "" {
				break
			}
		}
		c := a.home.collection("photos")
		if states[catalog.Moved] != c.moved.files || states[catalog.Deleted] != c.gone-c.moved.files || int64(len(there)) != c.Statistics.Files+c.gone {
			t.Errorf("%s: the photos are %v, the collection says %+v", s, states, c.Statistics)
		}
		if want := map[bool]string{true: "2026-09", false: "2026-11"}[s == FreshInstall]; newest.Format("2006-01") != want {
			t.Errorf("%s: the newest photo is from %s", s, newest)
		}
		same := func(where string, f collection.File) {
			t.Helper()
			if want := there[f.Path]; !reflect.DeepEqual(f, want) {
				t.Errorf("%s, %s: %s is %+v, and on Photos %+v", s, where, f.Path, f, want)
			}
		}

		folders := []string{"2018/12", "2019/07", "2019/08", "2019/08-trip", "2023/04"}
		if s != FreshInstall {
			folders = append(folders, "2026/10", "2026/11", "2026/11-trip")
		}
		for _, folder := range folders {
			page, err := a.Files(t.Context(), "photos", collection.FolderFilter{Folder: "/storage/photos/" + folder}, paging.Request{Limit: 5000})
			if err != nil || len(page.Items) == 0 {
				t.Fatalf("%s, %s: %v", s, folder, err)
			}
			for _, one := range page.Items {
				same(folder, *one.File)
			}
			one := page.Items[len(page.Items)/2].File
			file, err := a.File(t.Context(), one.ID)
			if err != nil {
				t.Error(err)
			}
			same("by its number", file)
			selected, err := a.Selected(t.Context(), collection.Selection{Files: []collection.SelectedFile{{ID: one.ID}}})
			if onTape := one.TapeStatus != catalog.Waiting && one.TapeStatus != catalog.Queued; err != nil || len(selected.Entries) != 1 || onTape && selected.Files != 1 || selected.Entries[0].Path != one.Path {
				t.Errorf("%s: %+v are selected of %s, %v", s, selected, one.Path, err)
			}
		}
		search, err := a.Search(t.Context(), collection.Search{Text: "DSC_0144", Collection: "photos", Gone: true}, paging.Request{Limit: 50})
		if err != nil || len(search.Items) != 3 {
			t.Errorf("%s: %+v, %v", s, search, err)
		}
		for _, f := range search.Items {
			same("the search", f)
		}

		items, err := a.CollectionItems(t.Context(), "photos", collection.ItemFilter{Folder: "/storage/photos/2019", Show: catalog.ShowAll}, paging.Request{Limit: 50})
		if err != nil || len(items.Items) != 14 {
			t.Errorf("%s: 2019 has %d items, %v", s, len(items.Items), err)
		}
		for _, one := range items.Items {
			item, err := a.Item(t.Context(), one.Item.ID)
			newest := time.Time{}
			for path, f := range there {
				if strings.HasPrefix(path, one.Path+"/") && f.ModTime.After(newest) {
					newest = f.ModTime
				}
			}
			if err != nil || item.Path != one.Path || item.Totals != one.Item.Totals || !newest.Equal(one.Item.ChangedAt) {
				t.Errorf("%s: %s is %+v, and in Files %+v, %v", s, one.Path, one.Item, item, err)
			}
		}

		changed := int64(0)
		for next := ""; ; {
			page, err := a.ChangedFiles(t.Context(), collection.ChangeFilter{Collection: "photos"}, paging.Request{Limit: 150, Cursor: next})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range page.Items {
				changed++
				if want := there[f.Path]; f.ID != want.ID || !reflect.DeepEqual(f.Version, want.Version) || f.MovedTo != want.MovedTo || (f.Kind == catalog.NewOrChanged) != (len(want.Versions[0].Locations) == 0) {
					t.Errorf("%s, changes: %s is %+v, and on Photos %+v", s, f.Path, f, want)
				}
			}
			if next = page.Next; next == "" {
				break
			}
			if s == FreshInstall && changed > 1000 {
				break // the first day has tens of thousands of them, and each page looks for its place again
			}
		}
		if want := c.waiting.files + c.moved.files; s != FreshInstall && changed != want {
			t.Errorf("%s: %d photos have changed, want %d", s, changed, want)
		}
	}
}

func TestNoPhotos(t *testing.T) {
	a := Open(Everyday)
	for id, want := range map[string]string{"ps5": "PS5 is not a collection of photos.", "nothing": "There is no collection"} {
		if _, err := a.PhotoMonths(t.Context(), id, app.PhotoFilter{}, ""); err == nil || !strings.Contains(err.Error(), want) {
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
		if err != nil || picture.Tag == "" || len(picture.Content) == 0 {
			t.Fatalf("%s: %v, %+v", month, err, picture)
		}
	}
	if _, err := a.Preview(t.Context(), 1, 160); err == nil {
		t.Error("there is a preview of a file that does not exist")
	}
	december, err := a.Photos(t.Context(), "photos", app.PhotoFilter{Month: "2019-12"}, paging.Request{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range december.Items {
		if picture, err := a.Preview(t.Context(), p.ID, 160); err != nil || !slices.ContainsFunc(slices.Concat(pictures()["any"], pictures()["winter"]), func(b []byte) bool { return bytes.Equal(b, picture.Content) }) {
			t.Errorf("%s has a picture of another season: %v", p.Path, err)
		}
	}
	if !slices.IsSorted([]string{firstPreview("5y"), firstPreview("1y"), firstPreview("none")}) || firstPreview("10y") != "2016-01" || firstPreview("all") != "" {
		t.Error("the first months with previews are wrong")
	}
}

// The day of the setup has as many pictures as the bar says, those of the newest months, and every
// page says the same about them.
func TestPreviewsWhileTheyAreMade(t *testing.T) {
	a := Open(FreshInstall)
	status, err := a.Previews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	progress := status.Progress.Of("photos")
	if progress != (preview.CollectionStatus{Collection: "photos", Files: 48_211, Done: 14_946}) || status.Usage[0].Bytes != 14_946*previewBytes {
		t.Errorf("the previews are %+v and take %+v", progress, status.Usage)
	}
	made := map[string]int64{}
	var some, missing app.Photo
	for next := ""; ; {
		page, err := a.Photos(t.Context(), "photos", app.PhotoFilter{}, paging.Request{Limit: 5000, Cursor: next})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range page.Items {
			switch p.Preview {
			case app.PreviewLocal:
				made[p.Day[:7]]++
				some = p
			case app.PreviewNone:
				missing = p
			}
			if (p.Tag != "") != (p.Preview == app.PreviewLocal) {
				t.Errorf("%s is %s with the tag %q", p.Path, p.Preview, p.Tag)
			}
		}
		if next = page.Next; next == "" {
			break
		}
	}
	months, err := a.PhotoMonths(t.Context(), "photos", app.PhotoFilter{}, "")
	if err != nil {
		t.Fatal(err)
	}
	sum := int64(0)
	for _, m := range months.Items {
		sum += made[m.Month]
		switch {
		case m.Month > "2023-11" && (made[m.Month] != m.Files || m.Previews != app.PreviewLocal),
			m.Month == "2023-11" && (made[m.Month] == 0 || made[m.Month] == m.Files || m.Previews != app.PreviewLocal),
			m.Month < "2023-11" && (made[m.Month] != 0 || m.Previews != app.PreviewNone):
			t.Errorf("%s has %d of %d previews and is %s", m.Month, made[m.Month], m.Files, m.Previews)
		}
	}
	if sum != progress.Done {
		t.Errorf("%d photos have a preview, and the bar says %d", sum, progress.Done)
	}
	if picture, err := a.Preview(t.Context(), some.ID, 160); err != nil || len(picture.Content) == 0 {
		t.Errorf("%s has no picture: %v", some.Path, err)
	}
	if _, err := a.Preview(t.Context(), missing.ID, 160); err == nil {
		t.Errorf("%s has a picture", missing.Path)
	}
	if got, err := a.Thumbnails(t.Context(), []int64{some.ID, missing.ID}); err != nil || len(got) != 1 || got[some.ID].Tag == "" {
		t.Errorf("the thumbnails are %v, %v", got, err)
	}
	if d, err := a.PreviewsToDelete(t.Context(), "photos"); err != nil || d.Files != 0 || d.StayFiles != progress.Done || d.StayBytes != status.Usage[0].Bytes {
		t.Errorf("to delete: %+v, %v", d, err)
	}
}

// Whole months are selected as the page counts them.
func TestSelectedPhotos(t *testing.T) {
	a := Open(Everyday)
	first, err := a.Photos(t.Context(), "photos", app.PhotoFilter{Month: "2019-12"}, paging.Request{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	one, two := first.Items[0], first.Items[1]
	s, err := a.Selected(t.Context(), collection.Selection{
		Files:  []collection.SelectedFile{{ID: one.ID}, {ID: two.ID}},
		Photos: []collection.SelectedPhotos{{Collection: "photos", FirstMonth: "2019-12", LastMonth: "2019-12", Tape: "T003", Except: []int64{two.ID}}, {Collection: "ps5"}},
	})
	if err != nil || s.Files != 412 || s.About || s.Unknown != 1 || len(s.Tapes) != 1 || s.Tapes[0].Tape.ID != "T003" || !s.Entries[0].InPhotos || s.Entries[1].InPhotos {
		t.Errorf("a month without one photo, and that one by itself: %+v, %v", s, err)
	}
	s, err = a.Selected(t.Context(), collection.Selection{Photos: []collection.SelectedPhotos{{Collection: "photos", Tape: "T003"}}})
	if tape := a.home.tape("T003"); err != nil || s.Files != a.home.contents["T003"].files || s.Bytes != tape.Usage.Used() {
		t.Errorf("everything on T003 is %+v, %v", s.Amount, err)
	}
	tiny, err := a.Thumbnails(t.Context(), []int64{one.ID, 7, 1 << 40})
	if err != nil || len(tiny) != 1 || tiny[one.ID].Tag == "" || tiny[one.ID].Pixels == 0 {
		t.Errorf("the thumbnails are %v, %v", tiny, err)
	}
}
