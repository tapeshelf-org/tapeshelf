package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const films = "/api/v1/collections/films"

func TestExporterSettings(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	settings := func(body string) string {
		t.Helper()
		var got struct{ Exporter json.RawMessage }
		rec := c.call("PATCH", films, body)
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
		return string(got.Exporter)
	}
	c.call("POST", "/api/v1/collections", `{"name":"Films","kind":"photos","exporter":{"address":"http://films:8080"}}`)
	const defaults = `{"address":"http://films:8080","time_limit_minutes":10,"max_bundle_bytes":8589934592}`
	for i, s := range []struct{ body, want string }{
		{`"name":"My films"`, defaults},
		{`"exporter":{"time_limit_minutes":60}`, strings.Replace(defaults, ":10,", ":60,", 1)},
		{`"exporter":{}`, strings.Replace(defaults, ":10,", ":60,", 1)},
		{`"exporter":null`, "null"},
		{`"exporter":{"address":" https://films.example/x ","max_bundle_bytes":1048576}`, `{"address":"https://films.example/x","time_limit_minutes":10,"max_bundle_bytes":1048576}`},
		// Snapshots have none, and back in another kind it is gone.
		{`"kind":"snapshot"`, "null"}, {`"exporter":null`, "null"}, {`"kind":"archive"`, "null"},
	} {
		var version struct{ Version int64 }
		if err := json.Unmarshal(c.call("GET", films, "").Body.Bytes(), &version); err != nil {
			t.Fatal(err)
		}
		if got := settings(fmt.Sprintf(`{"version":%d,%s}`, version.Version, s.body)); got != s.want {
			t.Errorf("%d: %s gives %s, want %s", i, s.body, got, s.want)
		}
	}
	c.call("POST", "/api/v1/collections", `{"name":"Docs","kind":"snapshot"}`)
	for _, wrong := range []struct{ url, exporter, field string }{
		{"films", `{}`, "exporter.address"},
		{"films", `{"address":"films:8080"}`, "exporter.address"},
		{"films", `{"address":"http://me:secret@films"}`, "exporter.address"},
		{"films", `{"address":"http://films/` + strings.Repeat("x", 500) + `"}`, "exporter.address"},
		{"films", `{"address":7}`, "exporter.address"},
		{"films", `{"address":"http://films","time_limit_minutes":0}`, "exporter.time_limit_minutes"},
		{"films", `{"address":"http://films","time_limit_minutes":61}`, "exporter.time_limit_minutes"},
		{"films", `{"address":"http://films","max_bundle_bytes":0}`, "exporter.max_bundle_bytes"},
		{"films", `{"address":"http://films","seconds":1}`, "seconds"},
		{"docs", `{"address":"http://films"}`, "exporter"},
	} {
		url := "/api/v1/collections/" + wrong.url
		var version struct{ Version int64 }
		if err := json.Unmarshal(c.call("GET", url, "").Body.Bytes(), &version); err != nil {
			t.Fatal(err)
		}
		rec, _ := c.send("PATCH", url, fmt.Sprintf(`{"version":%d,"exporter":%s}`, version.Version, wrong.exporter))
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"`+wrong.field+`"`) || strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("%s: %d %s", wrong.exporter, rec.Code, rec.Body)
		}
	}
}

func TestSummaryInJSON(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Films","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		nothing := `{"collection":"films","exporter":null,"running":null,"last":null,"failure":null}`
		w.want(200, nothing, "GET", films+"/summary", "")
		w.wantError(409, "conflict", "POST", films+"/summary/update", "")
		w.wantError(409, "conflict", "POST", films+"/summary/test", "")
		w.want(200, `{"ok":true,"detail":"films, version 1.2, has answered.","exporter":"films","exporter_version":"1.2","contracts":[1]}`,
			"POST", films+"/summary/test", `{"address":"http://somewhere:1"}`)
		for _, wrong := range []string{`{"address":"ftp://films"}`, `{"url":"http://films"}`} {
			w.wantError(400, "bad_request", "POST", films+"/summary/test", wrong)
		}
		w.wantError(404, "not_found", "GET", "/api/v1/collections/none/summary", "")

		w.call("PATCH", films, `{"version":1,"exporter":{"address":"http://films:8080"}}`)
		stream := w.listen("")
		defer stream.close()
		stream.until("stale")
		w.exporter.Answer(func(rw http.ResponseWriter, _ *http.Request) {
			time.Sleep(48 * time.Second)
			rw.Write(summarytest.Bundle(t, []string{`{"path":"games/none"}`, `{"title":"x"}`}))
		})
		began := time.Now().UTC().Format(time.RFC3339)
		running := strings.Replace(strings.Replace(nothing, `"running":null`, `"running":{"since":"`+began+`","reason":"update","job":null,"time_limit_seconds":600}`, 1),
			`"exporter":null`, `"exporter":{"address":"http://films:8080","time_limit_minutes":10,"max_bundle_bytes":8589934592}`, 1)
		w.want(202, running, "POST", films+"/summary/update", "")
		w.wantError(409, "conflict", "POST", films+"/summary/update", "")
		if e := stream.until("summary.updated"); e.data != running {
			t.Errorf("the event at the beginning is %s", e.data)
		}
		w.pass(time.Minute)
		synctest.Wait()
		at := time.Now().Add(-12 * time.Second).UTC().Format(time.RFC3339)
		last := `"last":{"at":"` + at + `","reason":"update","took_seconds":48,"exporter":"films","exporter_version":"1.2","generated_at":"2026-12-18T19:00:00Z",` +
			`"entry_one":"film","entry_many":"films","entries":0,"kept_entries":0,"things":0,"pictures":0,"picture_files":null,"entries_without_path":1,"left_out_entries":1,"items_without_entry":0,` +
			`"problems":[{"line":3,"file":"","reason":"path is missing"}],"more_problems":0}`
		got := w.call("GET", films+"/summary", "").Body.String()
		if !strings.Contains(got, last) || !strings.Contains(got, `"running":null`) || !strings.Contains(got, `"failure":null`) {
			t.Errorf("after the run: %s, want %s", got, last)
		}
		if e := stream.until("summary.updated"); e.data != got {
			t.Errorf("the event at the end is %s", e.data)
		}

		w.exporter.Gone()
		w.call("POST", films+"/summary/update", "")
		synctest.Wait()
		after := w.call("GET", films+"/summary", "").Body.String()
		if !strings.Contains(after, last) || !strings.Contains(after, `"failure":{"at":"`) || !strings.Contains(after, `"message":"No summary from the exporter films: nothing answers`) {
			t.Errorf("after a failure: %s", after)
		}
		w.want(200, `{"ok":false,"detail":"Nothing answers at this port; check the address, and whether the exporter is running.","exporter":"","exporter_version":"","contracts":[]}`,
			"POST", films+"/summary/test", "{}")

		// A script that adds jobs may ask the exporter, and only one that manages may choose an
		// address.
		w.caller = access.Caller{Name: "script", Scope: access.Queue}
		w.call("POST", films+"/summary/update", "")
		w.wantError(403, "forbidden_scope", "POST", films+"/summary/test", "{}")
	})
}

// The pictures that could not be made are among those that were left out, and among the
// problems.
func TestPicturesOfASummaryInJSON(t *testing.T) {
	t.Parallel()
	last := &catalog.Summary{Run: 1, PicturesLeftOut: 2, ProblemCount: 2, Problems: []summary.Problem{{Line: 4, Reason: "its picture is not in the bundle"}, {File: "pictures/1", Reason: "it is not a JPEG, PNG or WebP"}}}
	for want, pictures := range map[string]*describing.PictureState{
		`null,"more_problems":0`: nil,
		`{"ready":5,"waiting":4,"left_out":3,"missing":1,"trouble":null},{"line":null,"file":"pictures/2","reason":"broken"},"more_problems":0`:  {Ready: 5, Waiting: 4, LeftOut: 1, Missing: 1, Reasons: []summary.Problem{{File: "pictures/2", Reason: "broken"}}},
		`{"ready":0,"waiting":4,"left_out":9,"missing":0,"trouble":"No."},{"line":null,"file":"pictures/2","reason":"broken"},"more_problems":6`: {Waiting: 4, LeftOut: 7, Trouble: "No.", Reasons: []summary.Problem{{File: "pictures/2", Reason: "broken"}}},
	} {
		s := toSummary(describing.Summary{Last: last, Pictures: pictures})
		files, err := json.Marshal(s.Last.PictureFiles)
		got := string(files)
		for _, p := range s.Last.Problems[2:] {
			text, _ := json.Marshal(p)
			got += "," + string(text)
		}
		if got += fmt.Sprintf(`,"more_problems":%d`, s.Last.MoreProblems); got != want || err != nil {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// One entry with everything, as the panel on the page Summary shows it.
func TestAnEntryInJSON(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Films","kind":"archive","copies":2,"folders":[{"path":%q}]}`, w.storage+"/games"))
		w.call("PATCH", films, `{"version":1,"exporter":{"address":"http://films:8080"}}`)
		s.scan(map[int64][]string{1: {"games/a.mkv=four", "games/b/1=one", "games/b/2=second", "games/b/3=3", "games/new.mkv=waits"}}, nil)
		for n := 1; n <= 3; n++ { // scan looks only into the first folder
			name := fmt.Sprint("games/b/", n)
			var page struct{ Items []File }
			w.must(json.Unmarshal(w.call("GET", "/api/v1/search?q="+url.QueryEscape(w.storage+"/"+name), "").Body.Bytes(), &page))
			s.files[name] = page.Items[0].ID
		}
		first := w.addTape(1, library.Target{Collection: "films", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		second := w.addTape(2, library.Target{Collection: "films", Copy: 1, Volume: 2}, tape.VolumeInfo{UUID: "u2"})
		copied := w.addTape(3, library.Target{Collection: "films", Copy: 2, Volume: 1}, tape.VolumeInfo{UUID: "u3"})
		s.write(first, true, "games/a.mkv=four", "games/b/1=one")
		s.write(second, true, "games/b/2=second")
		s.write(copied, true, "games/a.mkv=four", "games/b/1=one")
		w.exporter.Sends(summarytest.Bundle(t, []string{
			`{"path":"games/a.mkv","title":"A","subtitle":"Drama","year":1999,"description":"One\nTwo","edition":"Cut","tags":["x"],"group":"g","fields":{"other":1.5,"studio":["P","Q"]},"links":{"B":"https://b/","A":"http://a/"}}`,
			`{"path":"games/new.mkv","title":"A","edition":"Boxed","group":"g"}`, `{"path":"games/b","title":"B"}`}))
		w.call("POST", films+"/summary/update", "")
		synctest.Wait()

		share := func(tape string, copy, volume int, files, bytes int64, condition string) string {
			return fmt.Sprintf(`{"tape":%q,"copy_number":%d,"condition":%q,"files":%d,"size_bytes":%d,"volume":%d,"place":"home","counts":%t}`, tape, copy, condition, files, bytes, volume, condition == "ok")
		}
		file := func(reads, tapes string, restorable bool) string {
			return fmt.Sprintf(`{"path":"games/a.mkv","title":"A","edition":"Cut","year":1999,"kind":"file","file_id":%d,"version":1,"nas_status":"present","size_bytes":4,"restorable":%t,"restore_tapes":[%s],"on_tapes":[%s]}`,
				s.files["games/a.mkv"], restorable, reads, tapes)
		}
		waits := fmt.Sprintf(`{"path":"games/new.mkv","title":"A","edition":"Boxed","year":null,"kind":"file","file_id":%d,"version":1,"nas_status":"present","size_bytes":5,"restorable":false,"restore_tapes":[],"on_tapes":[]}`, s.files["games/new.mkv"])
		entry := films + "/summary/entry?path="
		a := func(reads, tapes string) {
			t.Helper()
			one := file(reads, tapes, true)
			w.want(200, strings.TrimSuffix(one, "}")+`,"collection":"films","subtitle":"Drama","description":"One\nTwo","kept":false,"picture":null,"tags":["x"],"fields":[{"name":"studio","label":"Studio","value":["P","Q"]}],`+
				`"links":[{"label":"A","address":"http://a/"},{"label":"B","address":"https://b/"}],"versions":[`+waits+","+one+`],"more_versions":false}`, "GET", entry+"games/a.mkv", "")
		}
		a(`"`+first+`"`, share(first, 1, 1, 1, 4, "ok")+","+share(copied, 2, 1, 1, 4, "ok"))
		rest := `,"collection":"films","subtitle":"","description":"","kept":false,"picture":null,"tags":[],"fields":[],"links":[],"versions":[],"more_versions":false}`
		folder := func(files, reads, tapes string) {
			t.Helper()
			w.want(200, `{"path":"games/b","title":"B","edition":"","year":null,"kind":"folder","file_id":null,"version":null,"nas_status":`+files+`,"restorable":true,"restore_tapes":[`+reads+`],"on_tapes":[`+tapes+`]`+rest, "GET", entry+"games/b", "")
		}
		folder(`"present","size_bytes":9`, `"`+first+`","`+second+`"`, share(first, 1, 1, 1, 3, "ok")+","+share(second, 1, 2, 1, 6, "ok")+","+share(copied, 2, 1, 1, 3, "ok"))

		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Lose(first) }))
		a(`"`+copied+`"`, share(copied, 2, 1, 1, 4, "ok")+","+share(first, 1, 1, 1, 4, "lost"))
		s.scan(nil, map[int64][]string{1: {"games/b/1", "games/b/2", "games/b/3"}})
		folder(`"deleted","size_bytes":9`, `"`+second+`","`+copied+`"`, share(second, 1, 2, 1, 6, "ok")+","+share(copied, 2, 1, 1, 3, "ok")+","+share(first, 1, 1, 1, 3, "lost"))

		for _, path := range []string{"", "games", "games/none", "/games/b", url.QueryEscape("\x00"), "%ff", strings.Repeat("a", 5000)} {
			w.wantError(404, "not_found", "GET", entry+path, "")
		}
		w.wantError(404, "not_found", "GET", "/api/v1/collections/none/summary/entry?path=games/b", "")
	})
}

func TestPictureOfAnEntry(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		pictures, replaced, err := store.OpenPreviews(t.Context(), t.TempDir())
		if err = errors.Join(err, replaced); err != nil {
			t.Fatal(err)
		}
		defer pictures.Close()
		made := &preview.Entries{Store: pictures}
		w.call("POST", "/api/v1/collections", `{"name":"Films","kind":"archive"}`)
		w.app.UseSummaries(describing.New(describing.Config{Collections: collection.New(w.store, w.bus, storage.New(storage.Config{Root: w.storage, Log: slog.New(slog.DiscardHandler), Bus: w.bus})), Catalog: catalog.New(w.store), Bus: w.bus, Pictures: &describing.Pictures{Store: made}}))
		hash := *catalogtest.Hash("cover")
		if err := made.Keep(t.Context(), 1, 1, []preview.MadeEntry{{Hash: hash, JPEG: []byte("<html><script>")}}); err != nil {
			t.Fatal(err)
		}
		tags, err := w.app.EntryPictures(t.Context(), "films", []catalog.SHA256{hash, *catalogtest.Hash("another")})
		if err != nil || len(tags) != 1 {
			t.Fatalf("the pictures are %v, %v", tags, err)
		}
		address := films + "/summary/pictures/" + hash.String()
		rec := w.call("GET", address+"?v="+tags[hash], "")
		tag, kept := rec.Header().Get("ETag"), rec.Header().Get("Cache-Control")
		if rec.Code != 200 || rec.Body.String() != "<html><script>" || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			tag != `"`+tags[hash]+`"` || !strings.Contains(kept, "immutable") {
			t.Errorf("the picture: %d %s, %v", rec.Code, rec.Body, rec.Header())
		}
		if rec := w.call("GET", address, "", "If-None-Match", tag); rec.Code != 304 || rec.Body.Len() != 0 || rec.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("once more: %d %s, %v", rec.Code, rec.Body, rec.Header())
		}
		for _, missing := range []string{films + "/summary/pictures/" + catalogtest.Hash("another").String(), films + "/summary/pictures/xyz", films + "/summary/pictures/0a", strings.Replace(address, "films", "none", 1)} {
			w.wantError(404, "not_found", "GET", missing, "")
		}
	})
}
