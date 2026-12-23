package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const changesURL = "/api/v1/changes"

// seed does what scans and jobs do with the files of a workshop.
type seed struct {
	*workshop
	catalog *catalog.Catalog
	files   map[string]int64 // by path
	block   int64
}

// scan records one scan. found has files such as
// "games/a=text" or, for a move, "games/b<games/a=text".
func (s *seed) scan(found map[int64][]string, gone map[int64][]string) {
	s.t.Helper()
	ctx := s.t.Context()
	scan, err := s.catalog.StartScan(ctx, time.Now())
	s.must(err)
	var complete []int64
	for collection := range int64(2) {
		collection++
		batch := catalog.Batch{Scan: scan, Collection: collection}
		for _, one := range found[collection] {
			path, text, _ := strings.Cut(one, "=")
			path, from, _ := strings.Cut(path, "<")
			batch.Found = append(batch.Found, catalog.Found{
				Path: path, Item: path, Size: int64(len(text)), ModTime: time.Now().Truncate(time.Second), SHA256: catalogtest.Hash(text), MovedFrom: s.files[from],
			})
		}
		for _, path := range gone[collection] {
			batch.Gone = append(batch.Gone, s.files[path])
		}
		_, err := s.catalog.RecordScan(ctx, batch)
		s.must(err)
		sources, err := s.catalog.Sources(ctx, collection)
		s.must(err)
		for _, source := range sources {
			complete = append(complete, source.ID)
			folder, err := s.catalog.Folder(ctx, collection, source.Path)
			if err != nil {
				continue // nothing was found in it yet
			}
			for _, f := range catalogtest.All(s.t, 100, func(p paging.Request) (paging.Page[catalog.File], error) { return s.catalog.Files(ctx, folder.ID, p) }) {
				s.files[f.Path] = f.ID
			}
		}
	}
	s.must(s.catalog.SetFolderStats(ctx, scan, []catalog.FolderStats{
		{Path: "", Amount: catalog.Amount{Files: 20, Bytes: 100}},
		{Path: "games", Amount: catalog.Amount{Files: 8, Bytes: 40}},
		{Path: "projects", Amount: catalog.Amount{Files: 2, Bytes: 10}},
		{Path: "downloads", Amount: catalog.Amount{Files: 10, Bytes: 50}},
	}, nil))
	s.must(s.catalog.FinishScan(ctx, scan, time.Now(), complete))
}

// write puts files such as "games/a=text" on a tape.
func (s *seed) write(id string, verified bool, files ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	var row int64
	s.must(s.library.Change(ctx, func(t *library.Tx) error {
		one, err := t.Tape(id)
		row = one.Row
		return errors.Join(err, t.Written(id, one.Usage))
	}))
	for _, file := range files {
		path, text, _ := strings.Cut(file, "=")
		s.block++
		ids, err := s.catalog.RecordWritten(ctx, row, 1, time.Now(), []catalog.Written{{Partition: "b", Block: s.block, Size: int64(len(text)), Content: &catalog.WrittenContent{
			File: s.files[path], Size: int64(len(text)), ModTime: time.Now(), SHA256: *catalogtest.Hash(text),
		}}})
		s.must(err)
		if verified {
			s.must(s.catalog.Verified(ctx, ids, time.Now()))
		}
	}
}

// list returns the files as "new games/a never", for a query of two in a page.
func (s *seed) list(query string) string {
	s.t.Helper()
	var all []string
	for cursor := ""; ; {
		rec := s.call("GET", changesURL+"/files?limit=2&"+query+"&cursor="+url.QueryEscape(cursor), "")
		var page struct {
			Items []ChangedFile `json:"items"`
			Next  *string       `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 {
			s.t.Fatalf("%s = %d %s", query, rec.Code, rec.Body)
		}
		for _, f := range page.Items {
			all = append(all, fmt.Sprintf("%s %s %s", f.Change, strings.TrimPrefix(f.Path, s.storage+"/"), f.TapeState))
		}
		if page.Next == nil {
			return strings.Join(all, ", ")
		}
		cursor = *page.Next
	}
}

// The screen "What changed" from a catalog with every kind of change.
func TestChanges(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.want(200, `{"scanned_at":null,"new_or_changed":{"items":0,"files":0,"bytes":0},"moved":{"files":0,"bytes":0},"deleted":{"files":0,"bytes":0},`+
			`"deleted_not_on_tape":{"files":0,"bytes":0},"not_in_collection":{"files":0,"bytes":0,"folders":[],"more_folders":0,"loose":{"files":0,"bytes":0}},"collections":[]}`,
			"GET", changesURL, "")
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", changesURL+"/files", "")

		for _, folder := range []string{"projects", "downloads"} {
			w.must(os.Mkdir(w.storage+"/"+folder, 0o755))
		}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","copies":2,"folders":[{"path":%q}]}`, w.storage+"/games"))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Projects","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/projects"))
		time.Sleep(time.Hour)
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb", "games/c=ccc", "games/d=dddd", "games/e=eeeee"}}, nil)
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		time.Sleep(time.Minute)
		s.write(first, true, "games/a=a", "games/b=bb", "games/c=ccc")
		time.Sleep(time.Minute)
		s.write(first, false, "games/d=dddd")
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Reserve(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2})
			return err
		}))
		written := time.Now().UTC().Truncate(time.Second)
		time.Sleep(time.Hour)
		s.scan(map[int64][]string{
			1: {"games/a=a has changed", "games/b2<games/b=bb", "games/f=f"},
			2: {"projects/p=new"},
		}, map[int64][]string{1: {"games/c", "games/e"}})
		scanned := time.Now().UTC().Truncate(time.Second)

		var got, want any
		rec := w.call("GET", changesURL, "")
		w.must(json.Unmarshal(rec.Body.Bytes(), &got))
		// d and the new version of a, and f, are 4+13+1 bytes. e was never written.
		w.must(json.Unmarshal([]byte(strings.NewReplacer("$", w.storage, "SCANNED", scanned.Format(time.RFC3339), "WRITTEN", written.Format(time.RFC3339)).Replace(`{
			"scanned_at": "SCANNED",
			"new_or_changed": {"items": 4, "files": 4, "bytes": 21},
			"moved": {"files": 1, "bytes": 2},
			"deleted": {"files": 2, "bytes": 8},
			"deleted_not_on_tape": {"files": 1, "bytes": 5},
			"not_in_collection": {"files": 10, "bytes": 50, "more_folders": 0, "loose": {"files": 0, "bytes": 0}, "folders": [
				{"path": "$/downloads", "whole": true, "files": 10, "bytes": 50, "scanned_at": "SCANNED"}
			]},
			"collections": [{
				"collection": "ps5", "name": "PS5", "kind": "archive", "state": "active", "copies": 2, "scanned_at": "SCANNED", "since": "WRITTEN",
				"new_or_changed": {"items": 3, "files": 3, "bytes": 18},
				"moved": {"files": 1, "bytes": 2},
				"deleted": {"files": 2, "bytes": 8},
				"deleted_not_on_tape": {"files": 1, "bytes": 5},
				"later_items": 0, "later_bytes": 0, "volumes": [{"collection": "ps5", "number": 1, "first_volume": null, "older_copies": [], "state": "open", "used_bytes": 1000000000, "capacity_bytes": 1400000000000, "planned_bytes": null, "missing_bytes": null, "copies": [
					{"number": 1, "tape": "T001", "place": "home", "state": "written", "complete": false}, {"number": 2, "tape": "T101", "place": "home", "state": "queued", "complete": false}]}]
			}, {
				"collection": "projects", "name": "Projects", "kind": "archive", "state": "active", "copies": 1, "scanned_at": "SCANNED", "since": null,
				"new_or_changed": {"items": 1, "files": 1, "bytes": 3},
				"moved": {"files": 0, "bytes": 0},
				"deleted": {"files": 0, "bytes": 0},
				"deleted_not_on_tape": {"files": 0, "bytes": 0},
				"later_items": 0, "later_bytes": 0, "volumes": []
			}]
		}`)), &want))
		if a, b := pretty(got), pretty(want); a != b {
			t.Errorf("the changes are\n%s\nwant\n%s", a, b)
		}

		const waiting = "changed games/a older_version, new games/d unverified, new games/f never, new projects/p never"
		const gone = "deleted games/c copies_missing, deleted games/e never"
		for query, want := range map[string]string{
			"":                      waiting + ", moved games/b copies_missing, " + gone,
			"change=new_or_changed": waiting,
			"change=moved":          "moved games/b copies_missing",
			"change=deleted":        gone,
			"collection=projects":   "new projects/p never",
			"path=$/projects":       "new projects/p never",
			"path=$/games/nothing":  "",
			"path=$/":               waiting + ", moved games/b copies_missing, " + gone,
			"path=$/games&change=deleted&collection=ps5": gone,
			"path=$/games&collection=projects":           "",
		} {
			if got := s.list(strings.ReplaceAll(query, "$", w.storage)); got != want {
				t.Errorf("%q: %s, want %s", query, got, want)
			}
		}
		w.want(200, strings.NewReplacer("$", w.storage, "SCANNED", scanned.Format(time.RFC3339)).Replace(
			`{"items":[{"id":2,"collection":"ps5","path":"$/games/b","change":"moved","found_at":"SCANNED","moved_to":"$/games/b2","size_bytes":2,`+
				`"modified_at":"`+scanned.Add(-time.Hour-2*time.Minute).Format(time.RFC3339)+`","version":1,"tape_state":"copies_missing","on_tapes":[`+
				`{"version":1,"tape":"T001","copy_number":1,"condition":"ok","written_at":"`+written.Add(-time.Minute).Format(time.RFC3339)+`","verified":true}]}],"next_cursor":null}`),
			"GET", changesURL+"/files?change=moved", "")

		for query, field := range map[string]string{"change=new": "change", "path=/etc": "path", "path=games": "path", "cursor=x": "cursor", "limit=0": "limit"} {
			rec, _ := w.send("GET", changesURL+"/files?"+query, "")
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
				t.Errorf("%s = %d %s", query, rec.Code, rec.Body)
			}
		}
		w.wantError(404, "not_found", "GET", changesURL+"/files?collection=none", "")

		// The second copy, and then the loss of both.
		second := w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"})
		time.Sleep(time.Minute)
		s.write(second, true, "games/b=bb", "games/c=ccc")
		// It is a copy and knows nothing new, so everything still counts.
		if got := s.list("change=deleted"); got != "deleted games/c saved, deleted games/e never" {
			t.Errorf("with the second copy: %s", got)
		}
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error { return errors.Join(t.Lose(first), t.Lose(second)) }))
		if got := s.list(""); got != "changed games/a lost, new games/b2 lost, new games/d lost, new games/f never, new projects/p never, "+
			"moved games/b lost, deleted games/c lost, deleted games/e never" {
			t.Errorf("without a tape: %s", got)
		}

		w.caller = withScope(access.Read)
		for _, url := range []string{changesURL, changesURL + "/files"} {
			if rec := w.call("GET", url, ""); rec.Code != 200 {
				t.Errorf("GET %s with the scope read = %d", url, rec.Code)
			}
		}
	})
}

func pretty(v any) string {
	text, err := json.MarshalIndent(v, "", "  ")
	return fmt.Sprint(string(text), err)
}
