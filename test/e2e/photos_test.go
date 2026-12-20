package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"maps"
	"path/filepath"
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

func thumbnail(of string) string { return "\xff\xd8 the preview of " + of + " \xff\xd9" }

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
