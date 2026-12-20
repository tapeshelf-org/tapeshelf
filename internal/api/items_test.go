package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
)

const gamesURL = "/api/v1/collections/games"

// games adds the collection Games with the items retro/doom, with two files, retro/quake,
// and unreal, and what a scan does with them.
func (w *workshop) games() {
	w.t.Helper()
	w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Games","kind":"archive","folders":[{"path":%q}],"archive":{"item_depth":2}}`, w.storage+"/games"))
	w.found(catalog.Found{Path: "games/retro/doom/a", Size: 30e9}, catalog.Found{Path: "games/retro/doom/b", Size: 10e9},
		catalog.Found{Path: "games/retro/quake/a", Size: 20e9}, catalog.Found{Path: "games/unreal", Size: 1400e9})
}

// found records files, the first one as the oldest.
func (w *workshop) found(files ...catalog.Found) {
	w.t.Helper()
	cat, ctx := catalog.New(w.store), w.t.Context()
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	w.must(err)
	for i := range files {
		files[i].ModTime = catalogtest.Now.Add(time.Duration(i) * time.Hour)
	}
	_, err = cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Belongs: collection.Owns(1), Found: files})
	w.must(err)
}

func (w *workshop) choice(url, body string) Choice {
	w.t.Helper()
	rec := w.call("POST", gamesURL+"/choice"+url, strings.ReplaceAll(body, "$", w.storage))
	var c Choice
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil || rec.Code != 200 {
		w.t.Fatalf("%s = %d %s", body, rec.Code, rec.Body)
	}
	return c
}

func TestItemsAndTheirChoice(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.games()
		list := func(query, want string) {
			t.Helper()
			w.want(200, strings.ReplaceAll(`{"items":[`+want+`],"next_cursor":null}`, "$", w.storage), "GET", gamesURL+"/items"+strings.ReplaceAll(query, "$", url.QueryEscape(w.storage)), "")
		}
		folder := func(path string, size, files, items int, now, later string) string {
			return fmt.Sprintf(`{"folder":{"path":"$/%s","size_bytes":%d,"files":%d,"items":%d,"now":%s,"later":%s},"item":null}`, path, size, files, items, now, later)
		}
		item := func(id int, path string, size, files int, state, choice string, changed int) string {
			waits, later := [2]int{files, size}, [2]int{}
			if state == "later" {
				waits, later = later, waits
			}
			return fmt.Sprintf(`{"folder":null,"item":{"id":%d,"collection":"games","path":"$/%s","status":%q,"files":%d,"size_bytes":%d,"waiting_files":%d,"waiting_bytes":%d,"later_files":%d,"later_bytes":%d,`+
				`"gone_files":0,"choice":%q,"changed_at":%q,"volume":null,"on_tapes":[]}}`,
				id, path, state, files, size, waits[0], waits[1], later[0], later[1], choice, catalogtest.Now.Add(time.Duration(changed)*time.Hour).UTC().Format(time.RFC3339))
		}
		const none = `{"items":0,"bytes":0}`
		list("", folder("games", 1460e9, 4, 3, `{"items":3,"bytes":1460000000000}`, none))
		list("?path=$/games", folder("games/retro", 60e9, 3, 2, `{"items":2,"bytes":60000000000}`, none)+","+item(3, "games/unreal", 1400e9, 1, "waiting", "now", 3))
		list("?path=$/games/retro", item(2, "games/retro/quake", 20e9, 1, "waiting", "now", 2)+","+item(1, "games/retro/doom", 40e9, 2, "waiting", "now", 1))
		list("?show=later", folder("games", 1460e9, 4, 3, `{"items":3,"bytes":1460000000000}`, none))
		list("?path=$/games&show=later", "")

		// A dry run says the same as the real one, and changes nothing.
		const entries = `"changes":[{"all":true,"choice":"later"},{"path":"$/games/retro","choice":"now"},{"item":2,"choice":"later"}]}`
		const answer = `"now":{"items":1,"bytes":40000000000},"later":{"items":2,"bytes":1420000000000},"was_now_bytes":1460000000000,"changed_items":2,"tapes_needed":1,"jobs":[],"removed_jobs":[]}`
		body := strings.ReplaceAll(`{"version":1,`+entries, "$", w.storage)
		w.want(200, `{"version":1,`+answer, "POST", gamesURL+"/choice?dry_run=true", body)
		list("?path=$/games&show=later", "")
		w.want(200, `{"version":2,`+answer, "POST", gamesURL+"/choice", body, "Idempotency-Key", "k")
		w.want(200, `{"version":2,`+answer, "POST", gamesURL+"/choice", body, "Idempotency-Key", "k")

		list("?path=$/games&show=later", folder("games/retro", 60e9, 3, 2, `{"items":1,"bytes":40000000000}`, `{"items":1,"bytes":20000000000}`)+","+item(3, "games/unreal", 1400e9, 1, "later", "later", 3))
		list("?q=QUA", item(2, "games/retro/quake", 20e9, 1, "later", "later", 2))
		for _, part := range []string{`"waiting_bytes":40000000000,"later_items":2,"later_bytes":1420000000000,"items":3,"files":4,`, `"planned_bytes":40000000000,`} {
			if got := w.call("GET", gamesURL, "").Body.String(); !strings.Contains(got, part) {
				t.Errorf("the collection is %s, want %s in it", got, part)
			}
		}
		changes := w.call("GET", changesURL, "").Body.String()
		if strings.Count(changes, `"new_or_changed":{"items":1,"files":2,"bytes":40000000000}`) != 2 || !strings.Contains(changes, `"later_items":2,"later_bytes":1420000000000,`) {
			t.Errorf("the changes are %s", changes)
		}
		if files := w.call("GET", changesURL+"/files", "").Body.String(); strings.Count(files, `"path"`) != 2 || strings.Contains(files, "quake") {
			t.Errorf("the changed files are %s", files)
		}
		if preview := w.call("POST", "/api/v1/collections/preview", `{"collection":"games"}`).Body.String(); !strings.Contains(preview, `"waiting_bytes":40000000000,"later_bytes":1420000000000,`) {
			t.Errorf("the preview is %s", preview)
		}

		// Somebody else has chosen in the meantime.
		for _, url := range []string{"/choice", "/choice?dry_run=true"} {
			if details := w.wantError(409, "conflict", "POST", gamesURL+url, `{"version":1,"changes":[{"all":true,"choice":"now"}]}`); details["version"] != 2.0 {
				t.Errorf("the details of a stale version are %v", details)
			}
		}
		if details := w.wantError(409, "conflict", "POST", gamesURL+"/choice", `{"version":2,"changes":[{"all":true,"choice":"now"},{"item":99,"choice":"now"},{"item":98,"choice":"now"}]}`); fmt.Sprint(details["items"]) != "[98 99]" {
			t.Errorf("the details of an item that is gone are %v", details)
		}
		for body, field := range map[string]string{
			`{"changes":[{"all":true,"choice":"now"}]}`: "version",
			`{"version":2}`:                                                      "changes",
			`{"version":2,"new_items":""}`:                                       "new_items",
			`{"version":2,"new_items":"never"}`:                                  "archive.new_items",
			`{"version":2,"changes":[{"choice":"now"}]}`:                         "changes[0]",
			`{"version":2,"changes":[{"all":true}]}`:                             "changes[0].choice",
			`{"version":2,"changes":[{"path":"/etc","choice":"now"}]}`:           "changes[0].path",
			`{"version":2,"dry_run":true,"changes":[{"all":true,"choice":"x"}]}`: "dry_run",
		} {
			rec, _ := w.send("POST", gamesURL+"/choice", body)
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"`+field+`"`) {
				t.Errorf("%s = %d %s, want %s", body, rec.Code, rec.Body, field)
			}
		}
		w.wantError(404, "not_found", "GET", gamesURL+"/items?path="+url.QueryEscape(w.storage+"/downloads"), "")
		for _, query := range []string{"path=/etc", "show=everything", "limit=0", "cursor=x"} {
			if rec, _ := w.send("GET", gamesURL+"/items?"+query, ""); rec.Code != 400 {
				t.Errorf("%s = %d %s", query, rec.Code, rec.Body)
			}
		}

		// Without changes, a dry run says how it is, and "new_items" is saved alone.
		w.want(200, `{"version":2,"now":{"items":1,"bytes":40000000000},"later":{"items":2,"bytes":1420000000000},"was_now_bytes":40000000000,"changed_items":0,"tapes_needed":1,"jobs":[],"removed_jobs":[]}`,
			"POST", gamesURL+"/choice?dry_run=true", `{"version":2}`)
		if got := w.choice("", `{"version":2,"new_items":"later"}`); got.Version != 3 || got.Changed != 0 {
			t.Errorf("a choice for new items gives %+v", got)
		}
		if got := w.call("GET", gamesURL, "").Body.String(); !strings.Contains(got, `"new_items":"later"`) {
			t.Errorf("the collection is %s", got)
		}

		// Photos can begin with later, and a collection of snapshots has no choice.
		w.call("POST", "/api/v1/collections", `{"name":"Films","kind":"photos","archive":{"new_items":"later"}}`)
		if got := w.call("GET", "/api/v1/collections/films", "").Body.String(); !strings.Contains(got, `"new_items":"later"`) {
			t.Errorf("the new collection is %s", got)
		}
		w.call("POST", "/api/v1/collections", `{"name":"Docs","kind":"snapshot"}`)
		w.wantError(400, "bad_request", "POST", "/api/v1/collections/docs/choice", `{"version":1,"changes":[{"all":true,"choice":"now"}]}`)
		w.wantError(400, "bad_request", "PATCH", "/api/v1/collections/films", `{"version":1,"archive":{"new_items":"never"}}`)

		w.caller = withScope(access.Queue)
		w.wantError(403, "forbidden_scope", "POST", gamesURL+"/choice?dry_run=true", body)
		w.caller = withScope(access.Read)
		list("?q=quake", item(2, "games/retro/quake", 20e9, 1, "later", "later", 2))
	})
}

// A job that has not begun follows the choice. With nothing left it leaves the queue. The
// tests of the package archiving and test/e2e do that with real ones.
func TestAJobWithoutItemsLeavesTheQueue(t *testing.T) {
	t.Parallel()
	describe := func(size int64) func(json.RawMessage) (job.Description, error) {
		return func(json.RawMessage) (job.Description, error) {
			return job.Description{
				Title: "Games · Vol. 1", Collection: "games", Access: job.WriteNewTape, Steps: []string{job.StepWrite}, Total: job.Amount{Bytes: size},
			}, nil
		}
	}
	write := &jobtest.Kind{OnDescribe: describe(3e12), OnFollow: describe(1.4e12)}
	withWorkshop(t, map[string]*jobtest.Kind{collection.WriteJob: write}, func(t *testing.T, w *workshop) {
		w.games()
		tomorrow := time.Now().Add(24 * time.Hour)
		queued, err := w.app.QueueJob(access.With(t.Context(), accesstest.Owner), job.Spec{Kind: collection.WriteJob, ScheduledAt: &tomorrow})
		w.must(err)

		if c := w.choice("", `{"version":1,"changes":[{"path":"$/games/retro","choice":"later"}]}`); fmt.Sprint(c.Jobs, c.RemovedJobs) != fmt.Sprintf("[%d] []", queued.ID) {
			t.Errorf("a job that shrinks: %+v", c)
		}
		if j, err := w.app.Job(t.Context(), queued.ID); err != nil || j.Progress == nil || j.Progress.Total.Bytes != 1.4e12 {
			t.Errorf("the job is %+v, %v", j, err)
		}
		const rest = `{"version":2,"changes":[{"all":true,"choice":"later"}]}`
		want := fmt.Sprintf("[] [%d]", queued.ID)
		if c := w.choice("?dry_run=true", rest); fmt.Sprint(c.Jobs, c.RemovedJobs) != want {
			t.Errorf("a dry run says %+v, want the jobs %s", c, want)
		}
		if ids, _ := w.jobs(""); len(ids) != 1 {
			t.Errorf("after a dry run, the jobs are %v", ids)
		}
		write.OnFollow = func(json.RawMessage) (job.Description, error) { return job.Description{}, job.ErrNothingLeft }
		if c := w.choice("", rest); fmt.Sprint(c.Jobs, c.RemovedJobs) != want {
			t.Errorf("a job with nothing left: %+v, want the jobs %s", c, want)
		}
		if ids, _ := w.jobs(""); len(ids) != 0 {
			t.Errorf("the jobs are %v", ids)
		}
	})
}
