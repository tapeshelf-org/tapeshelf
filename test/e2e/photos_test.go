package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"io"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// camera stands for the programs that make previews. Each takes a second, and one file is
// damaged. Every photo says where it was taken.
type camera struct{ damaged string }

const latitude = 49.123456

// thumbnail is the preview of a photo: a small picture, with the name in a comment.
func thumbnail(of string) string {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewGray(image.Rect(0, 0, 256, 170)), nil); err != nil {
		panic(err)
	}
	return "\xff\xd8\xff\xfe\x00" + string(rune(len(of)+2)) + of + out.String()[2:]
}

func (c camera) Make(ctx context.Context, f preview.File, w preview.Want) (result preview.Result, err error) {
	select {
	case <-ctx.Done():
	case <-time.After(time.Second): // on the fake clock
	}
	if w.Details {
		result.Details = &catalog.PhotoDetails{Version: preview.Version, Taken: time.Date(2024, 5, 3, 12, 0, 0, 0, time.UTC), TakenFrom: catalog.TakenFromPhoto, WithGPS: w.GPS}
		if w.GPS {
			result.Details.Position = &catalog.Position{Latitude: latitude, Longitude: 20}
		}
	}
	if name := filepath.Base(f.Path); name == c.damaged {
		result.Failure = "it is damaged"
	} else {
		result.JPEG = []byte(thumbnail(name))
	}
	return result, ctx.Err()
}

func (camera) Close() {}

// A tape with photos has all of their previews, as the catalog knows the photos, and a page
// for a browser. They are made before the write begins. A tape of another kind has neither.
func TestPreviewsOnTheTape(t *testing.T) {
	play(t, setup{maker: camera{damaged: "DSC_0003.NEF"}}, func(t *testing.T, s *scenario) {
		s.nas.photos("photos", 2)
		photos := s.collect("Photos", collection.Photos, "photos")
		send[struct{}](s, "PATCH", "/api/v1/collections/"+photos, object{"version": s.collection(photos).Version, "archive": object{"keep_open_above_bytes": 0}, "photos": object{"save_gps": true}})
		s.scan()
		tp := s.blank()
		s.insert(tp)
		job := s.archive(photos) // before they are made
		s.wait(job, "done")
		s.wantLog(job, "The page /_tapeshelf/index.html on T001 shows 16 photos, 1 of them without a preview.")
		s.wantArchived(photos)
		s.wantPage("/tapes?tape=T001", "Photos Vol. 1 Photos 2024", "1/1")
		s.wantPreviews(tp, photos, 15)

		// The next job adds its photos to the same tape, with one more file of previews.
		s.nas.write("photos/2024/new.jpg", noise("new", 50_000))
		s.scan()
		job = s.archive(photos)
		s.wait(job, "verify")
		s.cutPower()
		s.wait(job, "done")
		s.wantArchived(photos)
		s.wantPreviews(tp, photos, 16)

		s.drive.eject()
		s.nas.games("games", 1)
		games := s.collect("Games", collection.Archive, "games")
		s.scan()
		other := s.blank()
		s.insert(other)
		s.wait(s.archive(games), "done")
		s.checkDescribed()
		files, err := other.Files()
		s.must(err)
		for _, f := range files {
			if name, own := strings.CutPrefix(f.Path, "_tapeshelf/"); own && !slices.Contains([]string{"README.txt", "tape.json", "manifest.csv.zst", "catalog.db.zst"}, name) {
				t.Errorf("the tape with games has %s", f.Path)
			}
		}
	})
}

// Previews that only a tape has come back as they were. Meanwhile nothing happens to the
// catalog and to the tape, and the preview of a photo that is on no tape stays.
func TestPruneAndLoadPreviews(t *testing.T) {
	play(t, setup{maker: camera{damaged: "DSC_0003.NEF"}}, func(t *testing.T, s *scenario) {
		s.nas.photos("photos", 2)
		photos := s.collect("Photos", collection.Photos, "photos")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		s.wait(s.archive(photos), "done")
		s.nas.write("photos/2024/new.jpg", noise("new", 50_000))
		s.scan()
		address := "/api/v1/collections/" + photos

		type one struct {
			File    struct{ Path string }
			Preview struct{ Available, URL string }
		}
		list := func() []one {
			t.Helper()
			return get[struct{ Items []one }](s, address+"/photos?limit=200").Items
		}
		// where counts the previews by where they are.
		where := func() map[string]int {
			t.Helper()
			n := map[string]int{}
			for _, p := range list() {
				n[p.Preview.Available]++
			}
			return n
		}
		// previews returns those that are here. Nothing may delete them meanwhile.
		previews := func() map[string]string {
			t.Helper()
			pictures := map[string]string{}
			for _, p := range list() {
				if p.Preview.URL != "" {
					picture, err := s.process.request("GET", p.Preview.URL, nil)
					s.must(err)
					pictures[filepath.Base(p.File.Path)] = string(picture)
				}
			}
			return pictures
		}
		// becomes waits for the events of the previews, as the page Photos does.
		becomes := func(want map[string]int) {
			t.Helper()
			if err := s.watch(address, []string{"previews.progress"}, func([]byte) (bool, error) {
				return maps.Equal(where(), want), nil
			}); err != nil {
				t.Fatalf("the previews are %v, want %v: %v", where(), want, err)
			}
		}
		content := func() map[string]string {
			files, err := tp.Files()
			s.must(err)
			all := map[string]string{}
			for _, f := range files {
				content, err := tp.ReadFile(f.Path)
				s.must(err)
				all[f.Path] = string(content)
			}
			return all
		}

		becomes(map[string]int{"local": 16, "none": 1})
		pictures := previews()
		onTape, inCatalog := content(), s.files(photos)
		unchanged := func() {
			t.Helper()
			if !maps.Equal(content(), onTape) {
				t.Error("the tape is another one")
			}
			if !reflect.DeepEqual(s.files(photos), inCatalog) {
				t.Error("the catalog is another one")
			}
		}

		pruned := map[string]int{"local": 1, "on_tape": 15, "none": 1}
		send[struct{}](s, "PATCH", address, object{"version": s.collection(photos).Version, "photos": object{"keep_local": "none"}})
		becomes(pruned)
		if left := previews(); left["new.jpg"] != thumbnail("new.jpg") {
			t.Errorf("the preview that no tape has is %q", left)
		}
		unchanged()

		load := func() {
			t.Helper()
			id := send[struct{ ID int64 }](s, "POST", address+"/previews/load", object{"tape": "T001"}).ID
			s.wait(id, "done")
			s.wantLog(id, "15 previews")
			if back := previews(); !maps.Equal(back, pictures) {
				t.Errorf("%d previews are here, want the same %d as before", len(back), len(pictures))
			}
			unchanged()
		}
		load()

		// Whatever the collection keeps, they are still there after the next scan, until
		// somebody deletes them.
		s.scan()
		becomes(map[string]int{"local": 16, "none": 1})
		send[struct{}](s, "DELETE", address+"/previews", nil)
		becomes(pruned)
		unchanged()

		// A check finds that the tape does not have the pictures any more, so they are made again.
		// When they turn out to be there after all, they may go as before.
		s.outside(tp, func() error { return tp.Corrupt("_tapeshelf/previews.zip", 100) })
		s.wait(s.check(), "done")
		s.scan()
		becomes(map[string]int{"local": 16, "none": 1})
		s.outside(tp, tp.ClearFaults)
		s.wait(s.check(), "done")
		send[struct{}](s, "DELETE", address+"/previews", nil)
		becomes(pruned)
	})
}

// wantPreviews compares the zip files on a tape with what the catalog has in a collection.
func (s *scenario) wantPreviews(t *fake.Tape, slug string, n int) {
	s.t.Helper()
	want := map[string]string{}
	for _, f := range s.files(slug) {
		if name := filepath.Base(f.Path); name != "DSC_0003.NEF" && !strings.HasSuffix(name, ".xmp") {
			want[f.SHA256.String()+".jpg"] = thumbnail(name)
		}
	}
	if len(want) != n {
		s.t.Errorf("the catalog has %d photos, want %d", len(want), n)
	}
	files, err := t.Files()
	s.must(err)
	got, page := map[string]string{}, false
	for _, f := range files {
		name, own := strings.CutPrefix(f.Path, "_tapeshelf/")
		if !own {
			continue
		}
		content, err := t.ReadFile(f.Path)
		s.must(err)
		page = page || name == "index.html"
		if unpacked := content; strings.HasSuffix(name, ".zst") {
			r, err := zstd.NewReader(bytes.NewReader(unpacked))
			s.must(err)
			content, err = io.ReadAll(r)
			r.Close()
			s.must(err)
		}
		// The collection keeps the positions, in the catalog and nowhere else.
		if bytes.Contains(content, []byte("49.1234")) {
			s.t.Errorf("%s says where a photo was taken", f.Path)
		}
		if !strings.HasSuffix(name, ".zip") {
			continue
		}
		z, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		s.must(err)
		for _, e := range z.File {
			in, err := e.Open()
			s.must(err)
			picture, err := io.ReadAll(in)
			s.must(err)
			if _, twice := got[e.Name]; twice {
				s.t.Errorf("%s is twice on the tape", e.Name)
			}
			got[e.Name] = string(picture)
		}
	}
	if !page || !maps.Equal(got, want) {
		s.t.Errorf("the page is there: %t, and the previews are %q, want %q", page, got, want)
	}
}
