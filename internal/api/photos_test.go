package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview/loading"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// gallery has photos in a collection, and some of their previews.
type gallery struct {
	*seed
	previews *store.Previews
	service  *preview.Service
}

func withGallery(t *testing.T, test func(g *gallery)) {
	// The tests of the package loading have the real job. Its title here are its parameters.
	load := &jobtest.Kind{OnDescribe: func(params json.RawMessage) (job.Description, error) {
		return job.Description{Title: string(params), Collection: "photos", Tapes: []string{"T001"}, Access: job.ReadTape, Steps: []string{job.StepRead}}, nil
	}, OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
		return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}), nil
	}}
	withWorkshop(t, map[string]*jobtest.Kind{loading.Name: load}, func(t *testing.T, w *workshop) {
		g := &gallery{seed: &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}}
		var err, replaced error
		g.previews, replaced, err = store.OpenPreviews(t.Context(), t.TempDir())
		w.must(replaced)
		w.must(err)
		defer g.previews.Close()
		g.service = preview.NewService(preview.Config{Log: slog.New(slog.DiscardHandler), Bus: w.bus, Store: w.store, Catalog: g.catalog, Previews: g.previews, Tapes: w.library.Tapes})
		w.app.UsePreviews(g.service)
		w.must(os.MkdirAll(filepath.Join(w.storage, "photos"), 0o755))
		if rec := w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Photos","kind":"photos","copies":1,"folders":[{"path":%q}],"photos":{"preview_px":160,"keep_local":"all","save_gps":true}}`, w.storage+"/photos")); rec.Code != 201 {
			t.Fatal(rec.Body)
		}
		test(g)
	})
}

// scan records files, by the text in them.
func (g *gallery) scan(found ...string) {
	g.t.Helper()
	number, err := g.catalog.StartScan(g.t.Context(), time.Now())
	g.must(err)
	batch := catalog.Batch{Scan: number, Collection: 1}
	for _, one := range found {
		path, text, read := strings.Cut(one, "=")
		f := catalog.Found{Path: path, Item: "photos", Size: int64(len(text)), ModTime: time.Now().Truncate(time.Second)}
		if read {
			f.SHA256 = catalogtest.Hash(text)
		}
		batch.Found = append(batch.Found, f)
	}
	_, err = g.catalog.RecordScan(g.t.Context(), batch)
	g.must(err)
	g.must(g.store.ReadTx(g.t.Context(), func(q *gen.Queries) error {
		all, err := q.ListPathsOfFiles(g.t.Context(), gen.ListPathsOfFilesParams{First: 1, Last: 1000})
		for _, f := range all {
			g.files[f.Name], g.files["photos/"+f.Name] = f.ID, f.ID
		}
		return err
	}))
}

// read stores what the previews know of a content.
func (g *gallery) read(text string, d catalog.PhotoDetails) {
	g.t.Helper()
	ctx := g.t.Context()
	d.Version = 1
	g.must(g.store.WriteTx(ctx, func(q *gen.Queries) error {
		c, err := q.FindContent(ctx, gen.FindContentParams{Sha256: catalogtest.Hash(text)[:], CollectionID: 1})
		if err != nil {
			return err
		}
		return catalog.In(ctx, q).SetPhotoDetails(1, c.ID, d)
	}))
}

// made stores a preview: a picture, a failure, or one that only a tape has.
func (g *gallery) made(text, picture, failure string, at int64) {
	g.t.Helper()
	ctx := g.t.Context()
	g.must(g.previews.WriteTx(ctx, func(q *previews.Queries) error {
		hash := catalogtest.Hash(text)[:]
		if failure != "" {
			return q.SetPreviewFailure(ctx, previews.SetPreviewFailureParams{Sha256: hash, CollectionID: 1, Px: 160, Version: 1, MadeAt: at, Failure: &failure})
		}
		p := previews.SetPreviewParams{Sha256: hash, CollectionID: 1, Px: 160, Version: 1, MadeAt: at}
		if picture != "" {
			id, err := q.AddPreviewImage(ctx, []byte(picture))
			if err != nil {
				return err
			}
			p.ImageID, p.Bytes = &id, int64(len(picture))
		}
		return q.SetPreview(ctx, p)
	}))
}

func newYear() time.Time { return time.Date(2019, 12, 31, 23, 30, 0, 0, time.UTC) }

func TestPhotos(t *testing.T) {
	t.Parallel()
	withGallery(t, func(g *gallery) {
		const photos, months = "/api/v1/collections/photos/photos", "/api/v1/collections/photos/photos/months"
		g.want(200, `{"items":[],"next_cursor":null}`, "GET", months, "")
		g.want(200, `{"items":[],"next_cursor":null}`, "GET", photos, "")

		g.scan("photos/new year.jpg=one", "photos/film.MOV=film", "photos/unread.jpg", "photos/no details.jpg=none", "photos/one.xmp=text")
		offset := 2 * time.Hour
		g.read("one", catalog.PhotoDetails{Taken: newYear(), UTCOffset: &offset, Camera: "NIKON", WithGPS: true, Position: &catalog.Position{Latitude: -33.5, Longitude: 20.25}})
		g.read("film", catalog.PhotoDetails{Taken: newYear().Add(-time.Hour), Duration: 400 * time.Millisecond, TakenFrom: catalog.TakenFromVideo})
		g.made("one", "a picture", "", 5)
		first := g.addTape(1, library.Target{Collection: "photos", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		g.write(first, true, "photos/film.MOV=film")

		bucketsOf := func(query string) string {
			t.Helper()
			var page struct{ Items []MonthBucket }
			g.must(json.Unmarshal(g.call("GET", months+query, "").Body.Bytes(), &page))
			var all []string
			for _, m := range page.Items {
				all = append(all, fmt.Sprintf("%s %s %d %dB %d %s", m.Month, m.Tape, m.Files, m.SizeBytes, m.GoneFiles, m.Previews))
			}
			return strings.Join(all, ", ")
		}
		// The clock of this test begins in January 2000.
		for query, want := range map[string]string{
			"":           "2019-12  1 3B 0 local, 2019-12 T001 1 4B 0 none, 2000-01  2 4B 0 none",
			"?tape=T001": "2019-12 T001 1 4B 0 none",
			"?tape=none": "2019-12  1 3B 0 local, 2000-01  2 4B 0 none",
			"?tape=T999": "",
			"?q=YEAR":    "2019-12  1 3B 0 local",
			"?q=new+" + url.QueryEscape(g.storage+"/photos/new"): "2019-12  1 3B 0 local",
			"?q=xmp": "",
		} {
			if got := bucketsOf(query); got != want {
				t.Errorf("the months%s are\n%s, want\n%s", query, got, want)
			}
		}
		named := func(p Photo) string {
			return fmt.Sprintf("%s %s %s", strings.TrimPrefix(p.File.Path, g.storage+"/photos/"), p.Day, p.Preview.Available)
		}
		if got, want := pages(g.seed, "/collections/photos/photos", named), "new year.jpg 2019-12-31 local, film.MOV 2019-12-31 none, no details.jpg 2000-01-01 none, unread.jpg 2000-01-01 none"; got != want {
			t.Errorf("the photos are %s, want %s", got, want)
		}
		if got := pages(g.seed, "/collections/photos/photos?month=2019-12&tape=T001&q=film", named); got != "film.MOV 2019-12-31 none" {
			t.Errorf("the filter finds %s", got)
		}

		photo := func(name string) (p Photo) {
			t.Helper()
			var page struct{ Items []Photo }
			g.must(json.Unmarshal(g.call("GET", photos+"?q="+url.QueryEscape(name), "").Body.Bytes(), &page))
			if len(page.Items) != 1 {
				t.Fatalf("there are %d photos %s", len(page.Items), name)
			}
			return page.Items[0]
		}
		meta := func(f File) string {
			content, err := json.Marshal(f.Meta)
			g.must(err)
			return string(content)
		}
		for name, want := range map[string]string{
			"new year": `{"owner":null,"mode":"","mime":"","xattrs":[],"xattrs_left_out":0,"taken_at":"2019-12-31T23:30:00","utc_offset_minutes":120,"camera":"NIKON","duration_seconds":0,"gps":{"latitude":-33.5,"longitude":20.25}}`,
			"film":     `{"owner":null,"mode":"","mime":"","xattrs":[],"xattrs_left_out":0,"taken_at":"2019-12-31T22:30:00","utc_offset_minutes":null,"camera":"","duration_seconds":1,"gps":null}`,
			"unread":   "null",
		} {
			p := photo(name)
			if got := meta(p.File); got != want {
				t.Errorf("%s says %s, want %s", name, got, want)
			}
			var f File
			g.must(json.Unmarshal(g.call("GET", fmt.Sprint("/api/v1/files/", p.File.ID), "").Body.Bytes(), &f))
			if got := meta(f); got != want {
				t.Errorf("%s says %s by itself, want %s", name, got, want)
			}
		}
		g.read("none", catalog.PhotoDetails{Taken: newYear(), TakenFrom: catalog.TakenFromFile})
		if got := photo("details"); got.File.Meta.TakenAt != nil || got.Day != "2019-12-31" {
			t.Errorf("a file that does not say its date has %+v", got)
		}

		// Without the permission, nobody sees where a photo was taken.
		var c struct{ Version int }
		g.must(json.Unmarshal(g.call("GET", "/api/v1/collections/photos", "").Body.Bytes(), &c))
		g.call("PATCH", "/api/v1/collections/photos", fmt.Sprintf(`{"version":%d,"photos":{"save_gps":false}}`, c.Version))
		g.read("one", catalog.PhotoDetails{Taken: newYear(), WithGPS: true, Position: &catalog.Position{Latitude: -33.5, Longitude: 20.25}})
		for _, address := range []string{photos, fmt.Sprint("/api/v1/files/", g.files["new year.jpg"]), "/api/v1/search?q=year", "/api/v1/collections/photos/files?path=" + url.QueryEscape(g.storage+"/photos")} {
			if body := g.call("GET", address, "").Body.String(); strings.Contains(body, "33.5") || !strings.Contains(body, `"gps":null`) {
				t.Errorf("%s says where a photo was taken: %s", address, body)
			}
		}

		// A change between two pages of a month.
		var page struct {
			Next string `json:"next_cursor"`
		}
		g.must(json.Unmarshal(g.call("GET", photos+"?month=2019-12&limit=1", "").Body.Bytes(), &page))
		g.read("film", catalog.PhotoDetails{Taken: newYear().Add(time.Minute)})
		g.wantError(409, "conflict", "GET", photos+"?month=2019-12&limit=1&cursor="+page.Next, "")

		for query, field := range map[string]string{
			"?month=2019": "month", "?month=2019-13": "month", "?limit=0": "limit", "?cursor=x": "cursor", "?month=2019-12&cursor=" + page.Next + "&q=a": "cursor",
			"?q=" + strings.Repeat("a", 201): "q",
		} {
			if details := g.wantError(400, "bad_request", "GET", photos+query, ""); details["field"] != field {
				t.Errorf("%s names the field %v", query, details["field"])
			}
		}
		g.wantError(400, "bad_request", "GET", months+"?cursor="+page.Next, "")
		g.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, g.storage+"/games"))
		for _, address := range []string{photos, months} {
			g.wantError(404, "not_found", "GET", strings.Replace(address, "/photos", "/nothing", 1), "")
			g.wantError(404, "not_found", "GET", strings.Replace(address, "/photos", "/ps5", 1), "")
		}
	})
}

func TestPreviews(t *testing.T) {
	t.Parallel()
	withGallery(t, func(g *gallery) {
		g.scan("photos/a.jpg=one", "photos/broken.jpg=broken", "photos/old.jpg=old", "photos/later.jpg=later", "photos/unread.jpg", "photos/a.xmp=text", "photos/again.jpg=again")
		// What is in the database is never more than a picture to a browser.
		g.made("one", "<html><script>", "", 5)
		g.made("broken", "", "no image: exiftool wrote /secret", 5)
		g.made("old", "", "", 5)
		g.addTape(1, library.Target{Collection: "photos", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		g.must(g.service.OnTape(g.t.Context(), "photos", "u1", 1, []catalog.SHA256{*catalogtest.Hash("old"), *catalogtest.Hash("one")}))
		g.made("again", "from before", "", 5)
		g.made("again", "", "now it is broken", 6)

		var page struct{ Items []Photo }
		g.must(json.Unmarshal(g.call("GET", "/api/v1/collections/photos/photos", "").Body.Bytes(), &page))
		got := map[string]string{}
		for _, p := range page.Items {
			got[strings.TrimPrefix(p.File.Path, g.storage+"/photos/")] = string(p.Preview.Available)
			if (p.Preview.URL != "") != (p.Preview.Available == "local") || p.Preview.Px != 160 || p.Preview.FileID != p.File.ID {
				t.Errorf("the preview is %+v", p.Preview)
			}
		}
		if want := map[string]string{"a.jpg": "local", "broken.jpg": "none", "old.jpg": "on_tape", "later.jpg": "none", "unread.jpg": "none", "again.jpg": "local"}; !maps.Equal(got, want) {
			t.Errorf("the previews are %v", got)
		}

		address := func(name string) string { return fmt.Sprint("/api/v1/previews/", g.files[name]) }
		var local string
		for _, p := range page.Items {
			if p.File.ID == g.files["a.jpg"] {
				local = p.Preview.URL
			}
		}
		wantHeaders := func(rec http.Header, want map[string]string) {
			t.Helper()
			for name, value := range want {
				if got := rec.Get(name); got != value {
					t.Errorf("%s: %q, want %q", name, got, value)
				}
			}
		}
		rec := g.call("GET", local, "")
		tag := rec.Header().Get("ETag")
		if rec.Code != 200 || rec.Body.String() != "<html><script>" || len(tag) < 10 {
			t.Errorf("the picture: %d %s, %s", rec.Code, rec.Body, tag)
		}
		wantHeaders(rec.Header(), map[string]string{"Content-Type": "image/jpeg", "X-Content-Type-Options": "nosniff", "Cache-Control": "private, max-age=31536000, immutable"})
		rec = g.call("GET", address("a.jpg")+"?px=400", "")
		wantHeaders(rec.Header(), map[string]string{"ETag": tag, "Cache-Control": "private, no-cache"})

		for _, have := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
			rec := g.call("GET", local, "", "If-None-Match", have)
			if rec.Code != 304 || rec.Body.Len() != 0 {
				t.Errorf("with %s: %d %s", have, rec.Code, rec.Body)
			}
			wantHeaders(rec.Header(), map[string]string{"ETag": tag, "Cache-Control": "private, max-age=31536000, immutable", "Content-Type": ""})
		}
		g.made("one", "another picture", "", 7)
		rec = g.call("GET", local, "", "If-None-Match", tag)
		if rec.Code != 200 || rec.Body.String() != "another picture" || rec.Header().Get("ETag") == tag || rec.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("another picture: %d %s, %v", rec.Code, rec.Body, rec.Header())
		}
		if rec := g.call("GET", address("again.jpg"), ""); rec.Body.String() != "from before" {
			t.Errorf("after a failure: %d %s", rec.Code, rec.Body)
		}

		for name, reason := range map[string]any{"broken.jpg": "not_possible", "old.jpg": "on_tape", "later.jpg": "not_made", "unread.jpg": "not_made", "a.xmp": "no_photo"} {
			if details := g.wantError(404, "not_found", "GET", address(name), ""); details["reason"] != reason {
				t.Errorf("%s: %v, want %v", name, details, reason)
			}
		}
		if body := g.call("GET", address("broken.jpg"), "").Body.String(); strings.Contains(body, "secret") {
			t.Errorf("the answer has what a program wrote: %s", body)
		}
		for _, missing := range []string{"/api/v1/previews/999", "/api/v1/previews/a"} {
			if details := g.wantError(404, "not_found", "GET", missing, ""); details["reason"] != nil {
				t.Errorf("%s: %v", missing, details)
			}
		}
		for _, px := range []string{"", "0", "100", "big"} {
			g.wantError(400, "bad_request", "GET", address("a.jpg")+"?px="+px, "")
		}
	})
}

func TestLoadAndDeletePreviews(t *testing.T) {
	t.Parallel()
	withGallery(t, func(g *gallery) {
		const address, load = "/api/v1/collections/photos/previews", "/api/v1/collections/photos/previews/load"
		g.scan("photos/a.jpg=one", "photos/b.jpg=two")
		g.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, g.storage+"/games"))
		g.want(204, "", "DELETE", address, "")

		g.made("one", "a picture", "", 5)
		g.made("two", "another", "", 5)
		g.wantError(409, "conflict", "DELETE", address, "")
		g.addTape(1, library.Target{Collection: "photos", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		g.must(g.service.OnTape(g.t.Context(), "photos", "u1", 1, []catalog.SHA256{*catalogtest.Hash("one")}))

		// What the settings say before somebody deletes them.
		announced := func(job int64, want preview.Deletable) {
			t.Helper()
			if got, err := g.app.PreviewsToDelete(g.t.Context(), "photos"); err != nil || got != (app.PreviewsToDelete{Collection: "Photos", Deletable: want, LoadedBy: job}) {
				t.Errorf("announced %+v, %v, want %+v", got, err, want)
			}
		}
		both := preview.Deletable{Files: 1, Bytes: 9, StayFiles: 1, StayBytes: 7}
		announced(0, both)

		j := g.job("POST", load, `{"tape":"T001"}`)
		if j.Kind != "load_previews" || j.Title != `{"collection":"photos","tape":"T001"}` {
			t.Errorf("the job is %+v", j)
		}
		// Two things that would undo each other do not happen at once.
		rec := g.call("DELETE", address, "")
		if want := fmt.Sprintf("Job #%d loads previews of this collection. Cancel it first.", j.ID); rec.Code != 409 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%d %s, want %q", rec.Code, rec.Body, want)
		}
		announced(j.ID, both)
		g.job("POST", jobURL(j.ID, "/cancel"), "")

		g.want(204, "", "DELETE", address, "")
		available := func() string {
			var page struct{ Items []Photo }
			g.must(json.Unmarshal(g.call("GET", "/api/v1/collections/photos/photos", "").Body.Bytes(), &page))
			var all []string
			for _, p := range page.Items {
				all = append(all, filepath.Base(p.File.Path)+" "+string(p.Preview.Available))
			}
			slices.Sort(all)
			return strings.Join(all, ", ")
		}
		if got := available(); got != "a.jpg on_tape, b.jpg local" {
			t.Errorf("after deleting, there are %s", got)
		}
		// Nothing is left that can go, but something is here.
		announced(0, preview.Deletable{StayFiles: 1, StayBytes: 7})
		g.wantError(409, "conflict", "DELETE", address, "")

		for _, other := range []string{"nothing", "ps5"} {
			g.wantError(404, "not_found", "DELETE", strings.Replace(address, "/photos", "/"+other, 1), "")
			if _, err := g.app.PreviewsToDelete(g.t.Context(), other); app.Explain(err).Code != fault.NotFound {
				t.Errorf("%s has previews: %v", other, err)
			}
		}
		g.wantError(400, "bad_request", "POST", load, `{"tapes":["T001"]}`)
	})
}

// From which tape somebody can load the previews that are missing here.
func TestWhereToLoadPreviewsFrom(t *testing.T) {
	t.Parallel()
	withGallery(t, func(g *gallery) {
		g.scan("photos/old.jpg=old", "photos/new.jpg=new")
		g.read("old", catalog.PhotoDetails{Taken: newYear()})
		g.read("new", catalog.PhotoDetails{Taken: newYear().AddDate(1, 0, 0)})
		first := g.addTape(1, library.Target{Collection: "photos", Volume: 1, Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		second := g.addTape(2, library.Target{Collection: "photos", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"})
		t, ctx := g.t, g.t.Context() // those of the bubble
		want := func(when, want string) {
			t.Helper()
			var page struct{ Items []MonthBucket }
			g.must(json.Unmarshal(g.call("GET", "/api/v1/collections/photos/photos/months", "").Body.Bytes(), &page))
			var all []string
			for _, m := range page.Items {
				all = append(all, fmt.Sprintf("%s %s %s", m.Month, m.Previews, cmp.Or(m.PreviewsTape, "-")))
			}
			if got := strings.Join(all, ", "); got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
		}
		g.made("new", "a picture", "", 5)
		g.write(first, true, "photos/old.jpg=old", "photos/new.jpg=new")
		g.write(second, true, "photos/old.jpg=old", "photos/new.jpg=new")
		want("the photo is on the NAS, so its preview is made again", "2020-12 local -, 2019-12 none -")

		number, err := g.catalog.StartScan(ctx, time.Now())
		g.must(err)
		_, err = g.catalog.RecordScan(ctx, catalog.Batch{Scan: number, Collection: 1, Gone: []int64{g.files["old.jpg"]}})
		g.must(err)
		want("nobody knows what the tapes have", "2020-12 local -, 2019-12 none T001")

		g.must(g.service.OnTape(ctx, "photos", "u2", 0, nil))
		want("a job has found nothing", "2020-12 local -, 2019-12 none -")
		g.must(g.service.OnTape(ctx, "photos", "u2", 1, []catalog.SHA256{*catalogtest.Hash("old")}))
		want("only the copy has it", "2020-12 local -, 2019-12 on_tape T101")
		g.must(g.service.OnTape(ctx, "photos", "u1", 1, []catalog.SHA256{*catalogtest.Hash("old")}))
		want("both have it", "2020-12 local -, 2019-12 on_tape T001")
		g.must(g.library.Change(ctx, func(t *library.Tx) error { return t.Suspect(first) }))
		want("somebody doubts the first one", "2020-12 local -, 2019-12 on_tape T101")
		g.must(g.library.Change(ctx, func(t *library.Tx) error { return t.Lose(second) }))
		want("the other one is lost", "2020-12 local -, 2019-12 on_tape T001")
	})
}
