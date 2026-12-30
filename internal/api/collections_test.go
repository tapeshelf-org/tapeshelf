package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

const archiveDefaults = `{"item_depth":1,"pack_below_bytes":1048576,"pack_max_bytes":1073741824,` +
	`"start_volume_at_bytes":50000000000,"keep_open_above_bytes":50000000000,"fill_gaps":true,"new_items":"now"}`

const noStats = `"exporter":null,"stats":{"on_tape_bytes":0,"waiting_bytes":0,"later_items":0,"later_bytes":0,"items":0,"files":0,"volumes":0},"volumes":[],"too_large":null}`

func TestCollections(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const all = "/api/v1/collections"
	const one = all + "/retro-games"
	retro := c.storage + "/games/retro"

	c.want(200, `[]`, "GET", all, "")
	folder := fmt.Sprintf(`{"id":1,"path":%q,"include_subfolders":true,"size_bytes":null,"mount_kind":"local"}`, retro)
	created := `{"id":"retro-games","name":"Retro Games","kind":"archive","state":"active","version":1,"folders":[` + folder + `],` +
		`"copies":2,"copy_places":[],"label_name":"Retro Games","color":"magenta","archive":` + strings.Replace(archiveDefaults, `:1,`, `:2,`, 1) +
		`,"snapshot":null,"photos":null,` + noStats
	c.want(201, created, "POST", all,
		fmt.Sprintf(`{"name":"Retro Games","kind":"archive","copies":2,"folders":[{"path":%q}],"archive":{"item_depth":2}}`, retro))
	planned := func(c string) string { return strings.Replace(c, `"too_large":null`, `"too_large":[]`, 1) }
	c.want(200, planned(created), "GET", one, "")
	c.want(200, `[`+created+`]`, "GET", all, "")

	changed := strings.NewReplacer(`"version":1`, `"version":2`, `"name":"Retro Games","kind"`, `"name":"Old games","kind"`,
		`"fill_gaps":true`, `"fill_gaps":false`).Replace(created)
	c.want(200, changed, "PATCH", one, `{"version":1,"name":"Old games","archive":{"fill_gaps":false}}`)
	if details := c.wantError(409, "conflict", "PATCH", one, `{"version":1,"copies":1}`); details["version"] != 2.0 {
		t.Errorf("the details of a stale version are %v", details)
	}
	c.wantError(400, "bad_request", "PATCH", one, `{"copies":1}`)

	c.want(204, "", "POST", one+"/stop", "")
	stopped := strings.NewReplacer(`"version":2`, `"version":3`, `"active"`, `"stopped"`).Replace(changed)
	c.want(200, planned(stopped), "GET", one, "")
	c.want(200, strings.NewReplacer(`"version":3`, `"version":4`, `"copy_places":[]`, `"copy_places":["home"]`).Replace(stopped),
		"PATCH", one, `{"version":3,"copy_places":["home"]}`)

	c.want(204, "", "DELETE", one+"/folders/1", "")
	c.want(201, fmt.Sprintf(`{"id":1,"path":%q,"include_subfolders":false,"size_bytes":null,"mount_kind":"local"}`, c.storage+"/games"),
		"POST", one+"/folders", fmt.Sprintf(`{"path":%q,"include_subfolders":false}`, c.storage+"/games/"))

	// Several at once, or none: the second one is in the collection already.
	batch := func(folders ...string) string {
		for i, f := range folders {
			folders[i] = fmt.Sprintf(`{"path":%q,"include_subfolders":false}`, c.storage+f)
		}
		return `{"folders":[` + strings.Join(folders, ",") + `]}`
	}
	c.wantError(409, "conflict", "POST", one+"/folders/batch", batch("/games/retro", "/games"))
	c.want(204, "", "DELETE", one+"/folders/1", "")
	c.want(201, strings.ReplaceAll(`[{"id":1,"path":"DIR/games/retro","include_subfolders":false,"size_bytes":null,"mount_kind":"local"},`+
		`{"id":2,"path":"DIR/games","include_subfolders":false,"size_bytes":null,"mount_kind":"local"}]`, "DIR", c.storage),
		"POST", one+"/folders/batch", batch("/games/retro", "/games"))

	c.want(204, "", "DELETE", one, "")
	c.want(200, `[]`, "GET", all, "")
}

func TestKindsInJSON(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	c.want(201, `{"id":"docs","name":"Docs","kind":"snapshot","state":"later","version":1,"folders":[],"copies":1,"copy_places":[],`+
		`"label_name":"Documents","color":"magenta","archive":null,"snapshot":{"every_months":3,"mode":"incremental","pre_command":"","chain_tapes":1,"next_at":null},"photos":null,`+noStats,
		"POST", "/api/v1/collections", `{"name":"Docs","kind":"snapshot","state":"later","label_name":"Documents","copy_places":[]}`)
	c.want(201, `{"id":"photos","name":"Photos","kind":"photos","state":"active","version":1,"folders":[],"copies":1,"copy_places":[],`+
		`"label_name":"Photos","color":"blue","archive":`+archiveDefaults+`,"snapshot":null,"photos":{"preview_px":256,"keep_local":"5y","save_gps":false},`+noStats,
		"POST", "/api/v1/collections", `{"name":"Photos","kind":"photos","photos":{"keep_local":"5y"}}`)
}

func TestChainTapesInJSON(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const all = "/api/v1/collections"
	want := func(rec *httptest.ResponseRecorder, id, snapshot string) {
		t.Helper()
		var got struct {
			ID       string
			Snapshot json.RawMessage
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ID != id || string(got.Snapshot) != snapshot {
			t.Errorf("the settings of %s are %s, %v; want %s", id, rec.Body, err, snapshot)
		}
	}
	want(c.call("POST", all, `{"name":"Docs","kind":"snapshot"}`), "docs", `{"every_months":3,"mode":"incremental","pre_command":"","chain_tapes":1,"next_at":null}`)
	const three = `{"every_months":3,"mode":"incremental","pre_command":"","chain_tapes":3,"next_at":null}`
	want(c.call("PATCH", all+"/docs", `{"version":1,"snapshot":{"chain_tapes":3}}`), "docs", three)
	want(c.call("GET", all+"/docs", ""), "docs", three)
	// Whoever does not know the field leaves it as it is.
	want(c.call("PATCH", all+"/docs", `{"version":2,"snapshot":{"every_months":6}}`), "docs", strings.Replace(three, ":3,", ":6,", 1))
	want(c.call("POST", all, `{"name":"Code","kind":"snapshot","snapshot":{"chain_tapes":32}}`), "code", strings.Replace(three, `tapes":3`, `tapes":32`, 1))

	for _, wrong := range []string{"0", "33", "-1", "1.5", `"2"`} {
		// The document does not allow them either.
		rec, _ := c.send("PATCH", all+"/docs", `{"version":3,"snapshot":{"chain_tapes":`+wrong+`}}`)
		var answer errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusBadRequest || answer.Error.Details["field"] != "snapshot.chain_tapes" {
			t.Errorf("%s tapes: %d %s", wrong, rec.Code, rec.Body)
		}
		if number, err := strconv.Atoi(wrong); err == nil && answer.Error.Message != "snapshot.chain_tapes must be a whole number from 1 to 32." {
			t.Errorf("%d tapes: %s", number, answer.Error.Message)
		}
	}
	c.call("POST", all, `{"name":"Games","kind":"archive"}`)
	if details := c.wantError(400, "bad_request", "PATCH", all+"/games", `{"version":1,"snapshot":{"chain_tapes":2}}`); details["field"] != "snapshot" {
		t.Errorf("an archive says %v", details)
	}
}

// The document has every colour of the palette, or call would fail.
func TestColoursInJSON(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	for i, colour := range label.Colours() {
		c.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"c%d","kind":"archive","color":"gray"}`, i))
		rec := c.call("PATCH", fmt.Sprintf("/api/v1/collections/c%d", i), fmt.Sprintf(`{"version":1,"color":%q}`, colour))
		if want := fmt.Sprintf(`"color":%q`, colour); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", colour, rec.Code, rec.Body)
		}
	}
}

func TestExclusions(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const url = "/api/v1/storage/exclusions"
	const defaults = `"patterns":["node_modules/",".cache/",".Trash*/","*.tmp","Thumbs.db",".DS_Store","@Recycle/","@Recently-Snapshot/",".@__thumb/","#recycle/","#snapshot/","@eaDir/","@tmp/",".zfs/",".recycle/",".Recycle.Bin/","$RECYCLE.BIN/","System Volume Information/",".Spotlight-V100/",".fseventsd/",".TemporaryItems/","lost+found/"],"left_out":{"counted_at":null,"patterns":[],"skipped":[],"unread":[]}`
	c.want(200, `{"paths":[],`+defaults+`}`, "GET", url, "")
	list := fmt.Sprintf(`{"paths":[%q,%q],`, c.storage+"/games", c.storage+"/movies")
	c.want(200, list+defaults+`}`, "PUT", url, fmt.Sprintf(`{"paths":[%[1]q,%[2]q,%[1]q]}`, c.storage+"/movies", c.storage+"/games/"))
	c.want(200, list+defaults+`}`, "GET", url, "")
	for _, wrong := range []string{``, `{}`, `{"paths":null}`, `{"paths":["movies"]}`, `{"paths":"/movies"}`,
		`{"patterns":["a/b"]}`, `{"patterns":["*/"]}`, `{"patterns":[""]}`, `{"patterns":"*.tmp"}`, `{"paths":[],"patterns":["?"]}`} {
		// The document does not allow most of them either.
		if rec, _ := c.send("PUT", url, wrong); rec.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d %s", wrong, rec.Code, rec.Body)
		}
	}
	c.want(200, list+defaults+`}`, "GET", url, "")
	// The patterns alone, with spaces and a duplicate; the folders stay.
	const patterns = `"patterns":["*.iso","cache/"],"left_out":{"counted_at":null,"patterns":[],"skipped":[],"unread":[]}`
	c.want(200, list+patterns+`}`, "PUT", url, `{"patterns":[" *.iso","cache/","*.iso"]}`)
	c.want(200, `{"paths":[],`+patterns+`}`, "PUT", url, `{"paths":[]}`)
	c.want(200, `{"paths":[],"patterns":[],"left_out":{"counted_at":null,"patterns":[],"skipped":[],"unread":[]}}`, "PUT", url, `{"patterns":[]}`)
}

// Every refusal leaves everything as it was.
func TestCollectionRefusals(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const all = "/api/v1/collections"
	c.call("POST", all, fmt.Sprintf(`{"name":"Games","kind":"archive","folders":[{"path":%q}]}`, c.storage+"/games"))
	c.call("POST", all, `{"name":"Other","kind":"archive"}`)
	before := c.call("GET", all, "").Body.String()

	games := fmt.Sprintf(`{"path":%q}`, c.storage+"/games")
	for _, r := range []struct {
		status                  int
		code, method, url, body string
		field                   string
	}{
		{400, "bad_request", "POST", all, `{"kind":"archive"}`, "name"},
		{400, "bad_request", "POST", all, `{"name":"x"}`, "kind"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"movies"}`, "kind"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","id":"x"}`, "id"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","version":1}`, "version"},
		{400, "bad_request", "POST", all, `{"name":7,"kind":"archive"}`, "name"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","archive":{"depth":2}}`, "depth"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","archive":{"item_depth":"2"}}`, "archive.item_depth"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","folders":[{"path":"/etc"}]}`, "path"},
		{409, "conflict", "POST", all, `{"name":"x","kind":"archive","folders":[` + games + `]}`, ""},
		{400, "bad_request", "PATCH", all + "/games", `{"version":1,"copies":4}`, "copies"},
		{400, "bad_request", "POST", all, `{"name":"x","kind":"archive","color":"#a23c7a"}`, "color"},
		{400, "bad_request", "PATCH", all + "/games", `{"version":1,"color":"pink"}`, "color"},
		{400, "bad_request", "PATCH", all + "/games", `{"version":1,"copy_places":["nowhere"]}`, "copy_places"},
		{400, "bad_request", "PATCH", all + "/games", `{"version":1,"folders":[]}`, "folders"},
		{400, "bad_request", "PATCH", all + "/games", `{"version":1,"photos":{"save_gps":true}}`, "photos"},
		{409, "conflict", "POST", all + "/other/folders", games, ""},
		{409, "conflict", "PUT", "/api/v1/storage/exclusions", fmt.Sprintf(`{"paths":[%q]}`, c.storage+"/games"), ""},
		{404, "not_found", "GET", all + "/nothing", "", ""},
		{404, "not_found", "PATCH", all + "/nothing", `{"version":1}`, ""},
		{404, "not_found", "DELETE", all + "/nothing", "", ""},
		{404, "not_found", "POST", all + "/nothing/stop", "", ""},
		{404, "not_found", "POST", all + "/nothing/folders", games, ""},
		{404, "not_found", "POST", all + "/nothing/folders/batch", `{"folders":[` + games + `]}`, ""},
		{400, "bad_request", "POST", all + "/other/folders/batch", `{"folders":[]}`, "folders"},
		{404, "not_found", "DELETE", all + "/other/folders/1", "", ""},
		{404, "not_found", "DELETE", all + "/games/folders/x", "", ""},
	} {
		// Many of these bodies are not what the document allows, which is the point.
		rec, _ := c.send(r.method, r.url, r.body)
		var answer errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != r.status || string(answer.Error.Code) != r.code {
			t.Errorf("%s %s %s = %d %s, want %d %s", r.method, r.url, r.body, rec.Code, rec.Body, r.status, r.code)
		}
		if field, _ := answer.Error.Details["field"].(string); field != r.field {
			t.Errorf("%s %s %s names the field %q, want %q", r.method, r.url, r.body, field, r.field)
		}
	}
	c.want(200, before, "GET", all, "")
}

func TestCollectionOnTape(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const one = "/api/v1/collections/games"
	c.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Games","kind":"archive","folders":[{"path":%q}]}`, c.storage+"/games"))
	c.archive("games", "games/doom.zip", 7)

	c.wantError(409, "kind_immutable", "PATCH", one, `{"version":1,"kind":"photos"}`)
	c.wantError(409, "conflict", "DELETE", one, "")
	rec := c.call("GET", one, "")
	if want := `"stats":{"on_tape_bytes":7,"waiting_bytes":0,"later_items":0,"later_bytes":0,"items":0,"files":1,"volumes":1},"volumes":[{"collection":"games","number":1,"first_volume":null,"state":"open","used_bytes":0,"capacity_bytes":0,"planned_bytes":0,"missing_bytes":0,"copies":[{"number":1,"tape":"T001","place":"home","state":"written","complete":false}],"older_copies":[]}],"too_large":[]}`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("%s has not %s", rec.Body, want)
	}
}

// archive records a file that was found and written to a tape.
func (c *client) archive(id, path string, size int64) {
	c.t.Helper()
	var number int64
	ctx := c.t.Context()
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		all, err := catalog.In(ctx, q).Collections()
		for _, one := range all {
			if one.Slug == id {
				number = one.ID
			}
		}
		return err
	})
	must := func(err error) {
		if err != nil {
			c.t.Helper()
			c.t.Fatal(err)
		}
	}
	must(err)
	cat := catalog.New(c.store)
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	_, err = cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: number, Found: []catalog.Found{
		{Path: path, Size: size, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)},
	}})
	must(err)
	ids, err := cat.RecordWritten(ctx, catalogtest.Tape(c.t, c.store, number), 0, catalogtest.Now, []catalog.Written{{Size: size, Content: &catalog.WrittenContent{
		File: 1, Size: size, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(path),
	}}})
	must(err)
	must(cat.Verified(ctx, ids, catalogtest.Now))
}

func TestCollectionPreview(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const url = "/api/v1/collections/preview"
		retro := w.storage + "/games/retro"
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Retro","kind":"archive","folders":[{"path":%q}]}`, retro))
		unknown := fmt.Sprintf(`{"folders":[{"path":%q,"known":"nothing","scanned_at":null}],"estimated":true,"files":null,"bytes":null,"waiting_bytes":null,"later_bytes":null,`+
			`"items":null,"marked_items":null,"largest_item_bytes":null,"packed_files":null,"packs":null,"tapes_needed":null,"tape_generation":"lto5","too_large_items":null,"chain":null}`, retro)
		w.want(200, unknown, "POST", url, `{"collection":"retro"}`)

		cat, ctx := catalog.New(w.store), t.Context()
		scan, err := cat.StartScan(ctx, catalogtest.Now)
		w.must(err)
		batch := catalog.Batch{Scan: scan, Collection: 1, Belongs: collection.Owns(1)}
		for path, size := range map[string]int64{"ff7/cd1": 1.4e12, "ff7/cue": 100, "saves/1/.tapeshelf-item": 0, "saves/1/a": 500, "saves/b": 5, "rom": 200e9} {
			batch.Found = append(batch.Found, catalog.Found{Path: "games/retro/" + path, Size: size, ModTime: catalogtest.Now})
		}
		_, err = cat.RecordScan(ctx, batch)
		w.must(err)
		w.must(cat.FinishScan(ctx, scan, catalogtest.Now, []int64{1}))
		known := fmt.Sprintf(`{"folders":[{"path":%q,"known":"files","scanned_at":"2026-12-18T21:05:00Z"}],"estimated":false,"files":6,"bytes":1600000000605,"waiting_bytes":1600000000605,"later_bytes":0,`+
			`"items":4,"marked_items":1,"largest_item_bytes":1400000000100,"packed_files":4,"packs":3,"tapes_needed":2,"tape_generation":"lto5","too_large_items":0,"chain":null}`, retro)
		w.want(200, known, "POST", url, `{"collection":"retro"}`)
		w.want(200, strings.NewReplacer(`"items":4`, `"items":5`, `1400000000100`, `1400000000000`, `"packed_files":4,"packs":3`, `"packed_files":0,"packs":0`).Replace(known),
			"POST", url, fmt.Sprintf(`{"kind":"archive","folders":[{"path":%q}],"archive":{"item_depth":2,"pack_below_bytes":0}}`, retro))
		if rec := w.call("GET", "/api/v1/collections/retro", ""); !strings.Contains(rec.Body.String(), `"item_depth":1`) || !strings.Contains(rec.Body.String(), `"version":1`) {
			t.Errorf("after a preview, the collection is %s", rec.Body)
		}

		// What waits does not fit one tape. The test does not know which item is the oldest.
		volume := func(number int, planned, missing int64) string {
			return fmt.Sprintf(`{"collection":"retro","number":%d,"first_volume":null,"state":"planned","used_bytes":0,"capacity_bytes":1425000000000,"planned_bytes":%d,"missing_bytes":%d,`+
				`"copies":[{"number":1,"tape":"","place":"","state":"planned","complete":false}],"older_copies":[]}`, number, planned, missing)
		}
		var volumes [2]struct {
			Planned int64 `json:"planned_bytes"`
		}
		url1 := "/api/v1/collections/retro"
		w.must(json.Unmarshal(w.call("GET", url1+"/volumes", "").Body.Bytes(), &volumes))
		all := `[` + volume(1, volumes[0].Planned, 0) + `,` + volume(2, volumes[1].Planned, 0) + `]`
		w.want(200, all, "GET", url1+"/volumes", "")
		if a, b := volumes[0].Planned, volumes[1].Planned; a+b != 1600000000605 || max(a, b) < 1.4e12 {
			t.Errorf("the volumes get %d and %d bytes", a, b)
		}
		if body := w.call("GET", url1, "").Body.String(); !strings.HasSuffix(body, `"volumes":0},"volumes":`+all+`,"too_large":[]}`) {
			t.Errorf("the collection is %s", body)
		}
		if body := w.call("GET", "/api/v1/collections", "").Body.String(); !strings.HasSuffix(body, `"volumes":0},"volumes":[],"too_large":null}]`) {
			t.Errorf("the list of collections has a plan: %s", body)
		}
		// With a higher threshold, only the first one begins.
		w.call("PATCH", url1, `{"version":1,"archive":{"start_volume_at_bytes":1500000000000}}`)
		if body := w.call("GET", url1+"/volumes", "").Body.String(); strings.Count(body, `"missing_bytes":0`) != 1 || !strings.Contains(body, volume(2, volumes[1].Planned, 1500000000000-volumes[1].Planned)) {
			t.Errorf("with a higher threshold, the volumes are %s", body)
		}

		for _, wrong := range []string{`{}`, `{"kind":"archive"}`, `{"folders":[]}`, `{"kind":"snapshot","folders":[],"archive":{"item_depth":2}}`,
			`{"collection":"retro","archive":{"item_depth":4}}`, `{"collection":"retro","folders":[{"path":"/etc"}]}`, `{"collection":"retro","name":"x"}`} {
			if rec, _ := w.send("POST", url, wrong); rec.Code != http.StatusBadRequest {
				t.Errorf("%s = %d %s", wrong, rec.Code, rec.Body)
			}
		}
		w.wantError(404, "not_found", "POST", url, `{"collection":"nobody"}`)
		w.caller = withScope(access.Read)
		w.want(200, known, "POST", url, `{"collection":"retro"}`)

		// The folder grows, and is larger than a tape.
		w.caller = withScope(access.Admin)
		scan, err = cat.StartScan(ctx, catalogtest.Now)
		w.must(err)
		_, err = cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Belongs: collection.Owns(1), Found: []catalog.Found{
			{Path: "games/retro/ff7/cd2", Size: 100e9, ModTime: catalogtest.Now},
		}})
		w.must(err)
		if body := w.call("GET", url1, "").Body.String(); !strings.Contains(body, fmt.Sprintf(`"too_large":[{"path":"%s/ff7","size_bytes":1500`, retro)) {
			t.Errorf("the collection with an item that fits on no tape is %s", body)
		}
		if body := w.call("POST", url, `{"collection":"retro"}`).Body.String(); !strings.HasSuffix(body, `"tapes_needed":1,"tape_generation":"lto5","too_large_items":1,"chain":null}`) {
			t.Errorf("the preview with an item that fits on no tape is %s", body)
		}
	})
}

// The preview of a snapshot collection says what the tapes of a chain mean.
func TestChainInAPreview(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const url = "/api/v1/collections/preview"
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Docs","kind":"snapshot","folders":[{"path":%q}]}`, w.storage+"/games/retro"))
		if body := w.call("POST", url, `{"collection":"docs"}`).Body.String(); !strings.Contains(body, `"chain":null`) {
			t.Errorf("before a scan, the preview knows a chain: %s", body)
		}
		cat, ctx := catalog.New(w.store), t.Context()
		scan, err := cat.StartScan(ctx, catalogtest.Now)
		w.must(err)
		found := func(name string, size int64) {
			_, err := cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Belongs: collection.Owns(1), Found: []catalog.Found{{Path: "games/retro/" + name, Size: size, ModTime: catalogtest.Now}}})
			w.must(err)
		}
		found("a", 1.3e12)
		var p struct {
			TapesNeeded int           `json:"tapes_needed"`
			Chain       *ChainOutlook `json:"chain"`
		}
		preview := func(set string) ChainOutlook {
			p.Chain = nil
			w.must(json.Unmarshal(w.call("POST", url, `{"collection":"docs","snapshot":{`+set+`}}`).Body.Bytes(), &p))
			return *p.Chain
		}
		c := preview(`"chain_tapes":2`)
		if c.ChainTapes != 2 || c.TapeGeneration != "lto5" || c.AssumedGeneration || c.FullCopyBytes != 1.3e12 || c.FullCopyTapes != 1 || c.TooLarge ||
			*c.RoomBytes/1e9 != 1535 || c.ChangeBytes != nil || c.Snapshots != nil || c.FullCopyEveryMonths != nil || c.NewTapeEveryMonths != nil {
			t.Errorf("1.3 TB on 2 tapes: %+v", c)
		}
		if c := preview(`"mode":"full","every_months":6`); *c.ChangeBytes != 1.3e12 || *c.Snapshots != 1 || *c.FullCopyEveryMonths != 6 || *c.NewTapeEveryMonths != 6 {
			t.Errorf("everything each time: %+v", c)
		}
		found("b", 1.3e12)
		if c := preview(""); !c.TooLarge || c.FullCopyTapes != 2 || *c.FullCopyFitsFrom != "lto7" || c.RoomBytes != nil || p.TapesNeeded != 2 {
			t.Errorf("2.6 TB: %+v, %d tapes", c, p.TapesNeeded)
		}
		w.wantError(400, "bad_request", "POST", url, `{"collection":"docs","snapshot":{"chain_tapes":33}}`)
	})
}

func TestScopesOfCollections(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	c.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive"}`)
	const one = "/api/v1/collections/games"
	for _, r := range [][2]string{
		{"POST", "/api/v1/collections"}, {"PATCH", one}, {"DELETE", one}, {"POST", one + "/folders"}, {"DELETE", one + "/folders/1"},
		{"POST", one + "/stop"}, {"PUT", "/api/v1/storage/exclusions"},
	} {
		c.caller = withScope(access.Queue)
		rec, _ := c.send(r[0], r[1], "")
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"scope":"manage"`) {
			t.Errorf("%s %s with the scope queue = %d %s", r[0], r[1], rec.Code, rec.Body)
		}
		c.caller = withScope(access.Manage)
		if rec, _ := c.send(r[0], r[1], ""); rec.Code == http.StatusForbidden {
			t.Errorf("%s %s with the scope manage = %d %s", r[0], r[1], rec.Code, rec.Body)
		}
	}
	c.caller = withScope(access.Read)
	for _, url := range []string{"/api/v1/collections", "/api/v1/storage/exclusions"} {
		if rec := c.call("GET", url, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s with the scope read = %d %s", url, rec.Code, rec.Body)
		}
	}
}

// A first copy that a recovery of the catalog has kept is an older copy with the number 1.
func TestAnOlderCopyCanBeTheFirst(t *testing.T) {
	t.Parallel()
	spec := newClient(t, app.Versions{}).spec
	for number, ok := range map[int]bool{0: false, 1: true, 3: true, 4: false} {
		volume := fmt.Sprintf(`{"collection":"games","number":1,"first_volume":null,"state":"closed","used_bytes":1,"capacity_bytes":2,"planned_bytes":null,"missing_bytes":null,`+
			`"copies":[],"older_copies":[{"number":%d,"tape":"T001","place":"home","state":"written","complete":true}]}`, number)
		if err := spec.checkSchema("Volume", volume); (err == nil) != ok {
			t.Errorf("an older copy with the number %d: %v", number, err)
		}
	}
}
