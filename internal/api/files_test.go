package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// pages follows a list with two entries in a page to its end, and describes each entry.
func pages[T any](s *seed, list string, describe func(T) string) string {
	s.t.Helper()
	address, query, _ := strings.Cut(strings.ReplaceAll(list, "$", s.storage), "?")
	var all []string
	for cursor := ""; ; {
		rec := s.call("GET", "/api/v1"+address+"?limit=2&"+strings.ReplaceAll(query, " ", "%20")+"&cursor="+url.QueryEscape(cursor), "")
		var page struct {
			Items []T     `json:"items"`
			Next  *string `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || len(page.Items) > 2 {
			s.t.Fatalf("%s = %d %s", list, rec.Code, rec.Body)
		}
		for _, one := range page.Items {
			all = append(all, describe(one))
		}
		if page.Next == nil {
			return strings.Join(all, ", ")
		}
		cursor = *page.Next
	}
}

// describe returns a file as "games/a on_tape".
func (s *seed) describe(f File) string {
	return strings.TrimPrefix(f.Path, s.storage+"/") + " " + string(f.TapeStatus)
}

func (s *seed) entry(e FolderEntry) string {
	if e.Folder == nil {
		return s.describe(*e.File)
	}
	if e.File != nil {
		s.t.Errorf("%s is a folder and a file", e.Folder.Path)
	}
	return s.node(*e.Folder)
}

// node returns a folder as "games/x/ waiting 2+1", with the files that are there and those
// that are gone.
func (s *seed) node(f FolderNode) string {
	return fmt.Sprintf("%s/ %s %d+%d", strings.TrimPrefix(f.Path, s.storage+"/"), f.Status, f.Files, f.GoneFiles)
}

// The screens Files, FileDetail, Search and TapeDetail from a catalog with files in every
// state.
func TestFiles(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","copies":2,"folders":[{"path":%q}]}`, w.storage+"/games"))
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", "/api/v1/collections/ps5/files", "")
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", "/api/v1/search?q=games", "")

		scan := func(found map[string]string, gone ...string) {
			t.Helper()
			number, err := s.catalog.StartScan(t.Context(), time.Now())
			w.must(err)
			batch := catalog.Batch{Scan: number, Collection: 1}
			for path, text := range found {
				path, from, _ := strings.Cut(path, "<")
				item := strings.Join(strings.Split(path, "/")[:2], "/")
				batch.Found = append(batch.Found, catalog.Found{
					Path: path, Item: item, Size: int64(len(text)), ModTime: time.Now().Truncate(time.Second), SHA256: catalogtest.Hash(text), MovedFrom: s.files[from],
				})
			}
			for _, path := range gone {
				batch.Gone = append(batch.Gone, s.files[path])
			}
			_, err = s.catalog.RecordScan(t.Context(), batch)
			w.must(err)
			w.must(s.catalog.FinishScan(t.Context(), number, time.Now(), nil))
			for path := range found {
				path, _, _ := strings.Cut(path, "<")
				rec := w.call("GET", "/api/v1/search?include_deleted=true&q="+url.QueryEscape(w.storage+"/"+path), "")
				var page struct{ Items []File }
				w.must(json.Unmarshal(rec.Body.Bytes(), &page))
				for _, f := range page.Items {
					if f.Path == w.storage+"/"+path {
						s.files[path] = f.ID
					}
				}
			}
		}
		scan(map[string]string{"games/Żubr/disc.iso": "disc", "games/Żubr/sub/save.dat": "save"})
		scan(map[string]string{"games/Żubr/readme": "readme", "games/Other/a.bin": "a", "games/Other/b.bin": "b"})
		scan(map[string]string{"games/lone.zip": "lone", "games/Waits/new.iso": "new"})
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/Żubr/sub/save.dat=save", "games/Żubr/disc.iso=disc", "games/Other/a.bin=a", "games/lone.zip=lone")
		second := w.addTape(2, library.Target{Collection: "ps5", Copy: 1, Volume: 2}, tape.VolumeInfo{UUID: "u2"})
		s.write(second, true, "games/Other/b.bin=b")
		// Two small files in a pack.
		var tapeRow, item int64
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error {
			one, err := t.Tape(first)
			tapeRow = one.Row
			return err
		}))
		readme, err := s.catalog.File(t.Context(), s.files["games/Żubr/readme"])
		w.must(err)
		item = readme.Item
		s.block++
		written := time.Now().UTC().Truncate(time.Second)
		ids, err := s.catalog.RecordWritten(t.Context(), tapeRow, 1, time.Now(), []catalog.Written{{Partition: "b", Block: s.block, Size: 10240, Pack: &catalog.WrittenPack{Item: item, Members: []catalog.PackMember{
			{WrittenContent: catalog.WrittenContent{File: readme.ID, Size: 6, ModTime: readme.ModTime, SHA256: *catalogtest.Hash("readme")}, Offset: 512},
		}}}})
		w.must(err)
		w.must(s.catalog.Verified(t.Context(), ids, time.Now()))
		time.Sleep(time.Hour)
		scan(map[string]string{"games/Żubr/disc.iso": "disc has changed", "games/moved.zip<games/lone.zip": "lone"}, "games/Żubr/sub/save.dat", "games/Other/b.bin")

		const all = "games/Other/ on_tape 1+1, games/Waits/ waiting 1+0, games/Żubr/ waiting 2+1, games/lone.zip on_tape, games/moved.zip on_tape"
		list := func(address, want string) {
			t.Helper()
			if got := pages(s, address, s.entry); got != want {
				t.Errorf("%s:\n got %s\nwant %s", address, got, want)
			}
		}
		lists := func() {
			t.Helper()
			list("/collections/ps5/files", "games/ waiting 5+3")
			list("/collections/ps5/files?path=$", "games/ waiting 5+3")
			list("/collections/ps5/files?path=$/games", all)
			list("/collections/ps5/files?path=$/games/", all)
			list("/collections/ps5/files?path=$/games&status=not_on_tape", "games/Waits/ waiting 1+0, games/Żubr/ waiting 2+1")
			list("/collections/ps5/files?path=$/games/Żubr&status=not_on_tape", "games/Żubr/disc.iso waiting")
			list("/collections/ps5/files?path=$/games&status=only_on_tape", "games/Other/ on_tape 1+1, games/Żubr/ waiting 2+1")
			list("/collections/ps5/files?path=$/games/Żubr/sub&status=only_on_tape", "games/Żubr/sub/save.dat only_copy")
			list("/collections/ps5/files?path=$/games&status=deleted", "games/Other/ on_tape 1+1, games/Żubr/ waiting 2+1")
		}
		lists()
		if got, want := pages(s, "/collections/ps5/tree?path=$/games", s.node), "games/Other/ on_tape 1+1, games/Waits/ waiting 1+0, games/Żubr/ waiting 2+1"; got != want {
			t.Errorf("the tree is %s, want %s", got, want)
		}

		onTape := func(address, want string) {
			t.Helper()
			got := pages(s, address, func(e TapeEntry) string {
				if e.Folder != nil {
					if e.Version != nil || e.Location != nil {
						t.Errorf("%s has a place", e.Folder.Path)
					}
					return s.entry(e.FolderEntry)
				}
				return fmt.Sprintf("%s v%d at %s:%d", strings.TrimPrefix(e.File.Path, w.storage+"/"), *e.Version, e.Location.Partition, e.Location.StartBlock)
			})
			if got != want {
				t.Errorf("%s:\n got %s\nwant %s", address, got, want)
			}
		}
		const inOrder = "games/Żubr/sub/save.dat v1 at b:1, games/Żubr/disc.iso v1 at b:2, games/Other/a.bin v1 at b:3, games/lone.zip v1 at b:4, games/Żubr/readme v1 at b:6"
		onTape("/tapes/T001/files?order=written", inOrder)
		onTape("/tapes/T001/files?order=written&path=$/games/Żubr", "games/Żubr/sub/save.dat v1 at b:1, games/Żubr/disc.iso v1 at b:2, games/Żubr/readme v1 at b:6")
		onTape("/tapes/T001/files?path=$/games", "games/Other/ on_tape 1+1, games/Żubr/ waiting 2+1, games/lone.zip v1 at b:4")
		onTape("/tapes/T001/files?order=folder&path=$/games/Żubr", "games/Żubr/sub/ gone 0+1, games/Żubr/disc.iso v1 at b:2, games/Żubr/readme v1 at b:6")
		onTape("/tapes/T002/files?order=written", "games/Other/b.bin v1 at b:5")

		search := func(query, want string) {
			t.Helper()
			if got := pages(s, "/search?"+query, s.describe); got != want {
				t.Errorf("%s:\n got %s\nwant %s", query, got, want)
			}
		}
		search("q=ZUBR disc", "games/Żubr/disc.iso waiting")
		search("q=games bin", "games/Other/a.bin on_tape")
		search("q=save", "")
		search("q=save&include_deleted=true", "games/Żubr/sub/save.dat only_copy")
		search("q=save&include_deleted=true&collection=ps5", "games/Żubr/sub/save.dat only_copy")
		search("q=$/games/Żubr/readme", "games/Żubr/readme on_tape")
		w.wantError(404, "not_found", "GET", "/api/v1/search?q=a&collection=none", "")

		at := func(path string) string { return fmt.Sprint("/api/v1/files/", s.files[path]) }
		var f File
		w.must(json.Unmarshal(w.call("GET", at("games/Żubr/disc.iso"), "").Body.Bytes(), &f))
		if len(f.Versions) != 2 || *f.Versions[0].Job != 1 || f.Versions[0].SHA256 != catalogtest.Hash("disc").String() || f.Versions[0].Locations[0].Tape != first ||
			f.Versions[1].WrittenAt != nil || f.Versions[1].Job != nil || len(f.Versions[1].Locations) != 0 || f.SizeBytes != 16 || f.NASStatus != catalog.Present {
			t.Errorf("a file with two versions is %+v", f)
		}
		w.must(json.Unmarshal(w.call("GET", at("games/lone.zip"), "").Body.Bytes(), &f))
		if f.NASStatus != catalog.Moved || f.MovedTo != w.storage+"/games/moved.zip" {
			t.Errorf("a file that was moved is %+v", f)
		}
		modified := readme.ModTime.UTC().Format(time.RFC3339)
		sha := catalogtest.Hash("readme").String()
		w.want(200, strings.NewReplacer("$", w.storage, "ID", fmt.Sprint(readme.ID), "ITEM", fmt.Sprint(item), "SHA", sha, "MODIFIED", modified, "WRITTEN", written.Format(time.RFC3339)).Replace(
			`{"id":ID,"collection":"ps5","item_id":ITEM,"path":"$/games/Żubr/readme","size_bytes":6,"modified_at":"MODIFIED","sha256":"SHA","nas_status":"present","moved_to":"","tape_status":"on_tape",`+
				`"versions":[{"n":1,"written_at":"WRITTEN","job":1,"sha256":"SHA","size_bytes":6,"modified_at":"MODIFIED","locations":[`+
				`{"tape":"T001","copy_number":1,"condition":"ok","counts":true,"pack":"1","offset":512,"partition":"b","start_block":6,"part_offset":0,"size_bytes":6,"written_at":"WRITTEN","verified_at":"WRITTEN"}]}],"meta":null}`),
			"GET", at("games/Żubr/readme"), "")

		// What is known besides. The value of an attribute can be secret, so only its size is here.
		meta := func(owner *filemeta.Owner, a filemeta.Attributes, kind, want string) {
			t.Helper()
			seen := catalog.Seen{Owner: owner, Attributes: &a}
			found := catalog.Found{Path: "games/Żubr/readme", Item: "games/Żubr", Size: 6, ModTime: readme.ModTime, SHA256: catalogtest.Hash("readme"), Type: kind, Seen: seen}
			_, err := s.catalog.RecordScan(t.Context(), catalog.Batch{Scan: 4, Collection: 1, Found: []catalog.Found{found}})
			w.must(err)
			var f struct{ Meta json.RawMessage }
			w.must(json.Unmarshal(w.call("GET", at("games/Żubr/readme"), "").Body.Bytes(), &f))
			want = strings.TrimSuffix(want, "}") + `,"taken_at":null,"utc_offset_minutes":null,"camera":"","duration_seconds":0,"gps":null}`
			if string(f.Meta) != want {
				t.Errorf("meta is\n%s, want\n%s", f.Meta, want)
			}
		}
		meta(nil, filemeta.Attributes{LeftOut: 1}, "", `{"owner":null,"mode":"","mime":"","xattrs":[],"xattrs_left_out":1}`)
		meta(&filemeta.Owner{UID: 1<<32 - 1, GID: 100, Mode: 0o640}, filemeta.Attributes{List: []filemeta.Attribute{{Name: "user.password", Value: []byte("hunter2")}}}, "text/plain",
			`{"owner":{"uid":4294967295,"gid":100},"mode":"0640","mime":"text/plain","xattrs":[{"name":"user.password","size_bytes":7}],"xattrs_left_out":0}`)
		changed := readme.ModTime.Add(time.Hour).UTC().Format(time.RFC3339)
		w.want(200, fmt.Sprintf(`{"id":%d,"collection":"ps5","path":"%s/games/Żubr","status":"waiting","files":2,"size_bytes":22,"waiting_files":1,"waiting_bytes":16,"later_files":0,"later_bytes":0,"gone_files":1,"choice":"now","changed_at":%q,"volume":1,`+
			`"on_tapes":[{"tape":"T001","copy_number":1,"condition":"ok","files":3,"size_bytes":14}]}`, item, w.storage, changed), "GET", fmt.Sprint("/api/v1/items/", item), "")
		lone, err := s.catalog.File(t.Context(), s.files["games/moved.zip"])
		w.must(err)
		w.want(200, fmt.Sprintf(`{"id":%d,"collection":"ps5","path":"%s/games/moved.zip","status":"on_tape","files":1,"size_bytes":4,"waiting_files":0,"waiting_bytes":0,"later_files":0,"later_bytes":0,"gone_files":0,`+
			`"choice":null,"changed_at":%q,"volume":1,"on_tapes":[{"tape":"T001","copy_number":1,"condition":"ok","files":1,"size_bytes":4}]}`, lone.Item, w.storage, changed), "GET", fmt.Sprint("/api/v1/items/", lone.Item), "")

		get := func(address string) (i Item) {
			t.Helper()
			w.must(json.Unmarshal(w.call("GET", "/api/v1"+address, "").Body.Bytes(), &i))
			return i
		}

		// What is kept for later is not on tape either, and every list says so.
		choose := func(path, choice string) {
			t.Helper()
			var c struct{ Version int }
			w.must(json.Unmarshal(w.call("GET", "/api/v1/collections/ps5", "").Body.Bytes(), &c))
			w.call("POST", "/api/v1/collections/ps5/choice", fmt.Sprintf(`{"version":%d,"changes":[{"path":%q,"choice":%q}]}`, c.Version, w.storage+path, choice))
		}
		choose("/games/Waits", "later")
		list("/collections/ps5/files", "games/ waiting 5+3")
		list("/collections/ps5/files?path=$/games&status=not_on_tape", "games/Waits/ later 1+0, games/Żubr/ waiting 2+1")
		list("/collections/ps5/files?path=$/games&status=later", "games/Waits/ later 1+0")
		if got, want := pages(s, "/collections/ps5/files?status=later", func(e FolderEntry) string {
			return fmt.Sprintln(e.Folder.WaitingFiles, e.Folder.WaitingBytes, e.Folder.LaterFiles, e.Folder.LaterBytes)
		}), "1 16 1 3\n"; got != want {
			t.Errorf("the folder has %swant %s", got, want)
		}
		list("/collections/ps5/files?path=$/games/Waits&status=not_on_tape", "games/Waits/new.iso later")
		list("/collections/ps5/files?path=$/games/Żubr&status=later", "")
		search("q=games iso", "games/Żubr/disc.iso waiting, games/Waits/new.iso later")
		choose("/games/Żubr", "later")
		list("/collections/ps5/files", "games/ later 5+3")
		list("/collections/ps5/files?path=$/games/Żubr&status=later", "games/Żubr/disc.iso later")
		if i := get(fmt.Sprint("/items/", item)); i.Status != catalog.SomeLater || *i.Choice != "later" || i.WaitingFiles != 0 || i.LaterFiles != 1 || i.LaterBytes != 16 || *i.Volume != 1 {
			t.Errorf("an item that is kept for later is %+v", i)
		}
		// The list of the items to choose has the same.
		var chosen struct{ Items []ItemEntry }
		w.must(json.Unmarshal(w.call("GET", "/api/v1/collections/ps5/items?show=all&path="+url.QueryEscape(w.storage+"/games"), "").Body.Bytes(), &chosen))
		if len(chosen.Items) != 4 {
			t.Errorf("the collection has %d items to choose, want 4", len(chosen.Items))
		}
		for _, e := range chosen.Items {
			if i := get(fmt.Sprint("/items/", e.Item.ID)); !reflect.DeepEqual(i, *e.Item) {
				t.Errorf("the list has the item %+v, and by itself it is %+v", *e.Item, i)
			}
		}
		choose("/games", "now")
		lists()

		// A lost tape does not count, but the lists still say what was on it.
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error { return errors.Join(t.Lose(first)) }))
		list("/collections/ps5/files?path=$/games/Żubr/sub", "games/Żubr/sub/save.dat lost")
		list("/collections/ps5/files?path=$/games&status=not_on_tape", "games/Other/ waiting 1+1, games/Waits/ waiting 1+0, games/Żubr/ waiting 2+1, games/moved.zip waiting")
		list("/collections/ps5/files?path=$/games&status=only_on_tape", "games/Other/ waiting 1+1")
		onTape("/tapes/T001/files?order=written", inOrder)
		w.must(json.Unmarshal(w.call("GET", at("games/Żubr/readme"), "").Body.Bytes(), &f))
		if on := f.Versions[0].Locations[0]; f.TapeStatus != catalog.Waiting || on.Condition != library.Lost || on.Counts {
			t.Errorf("a file on a lost tape is %+v", f)
		}
		if i := get(fmt.Sprint("/items/", item)); i.Volume != nil || i.Status != catalog.SomeWaiting {
			t.Errorf("an item on a lost tape is %+v", i)
		}
		w.must(w.library.Change(t.Context(), func(t *library.Tx) error { return t.Find(first) }))
		lists()

		// The same tape gets the new version too.
		s.write(first, true, "games/Żubr/disc.iso=disc has changed")
		onTape("/tapes/T001/files?path=$/games/Żubr", "games/Żubr/sub/ gone 0+1, games/Żubr/disc.iso v2 at b:7, games/Żubr/readme v1 at b:6")
		onTape("/tapes/T001/files?order=written", inOrder+", games/Żubr/disc.iso v2 at b:7")

		for address, field := range map[string]string{
			"/collections/ps5/files?status=x": "status", "/collections/ps5/files?path=/etc": "path", "/collections/ps5/files?limit=0": "limit", "/collections/ps5/files?cursor=x": "cursor",
			"/collections/ps5/tree?path=games": "path", "/tapes/T001/files?order=size": "order", "/tapes/T001/files?path=/etc": "path",
			"/search": "q", "/search?q=a&include_deleted=x": "include_deleted", "/search?q=" + strings.Repeat("a", 201): "q",
		} {
			rec, _ := w.send("GET", "/api/v1"+address, "")
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
				t.Errorf("%s = %d %s", address, rec.Code, rec.Body)
			}
		}
		for _, address := range []string{"/collections/none/files", "/collections/none/tree", "/collections/ps5/files?path=" + w.storage + "/none", "/tapes/T099/files", "/files/99", "/items/99"} {
			w.wantError(404, "not_found", "GET", "/api/v1"+address, "")
		}
		w.caller = withScope(access.Read)
		for _, address := range []string{"/collections/ps5/files", "/collections/ps5/tree", "/tapes/T001/files", "/files/1", "/items/1", "/search?q=a"} {
			if rec := w.call("GET", "/api/v1"+address, ""); rec.Code != 200 {
				t.Errorf("GET %s with the scope read = %d", address, rec.Code)
			}
		}
	})
}
