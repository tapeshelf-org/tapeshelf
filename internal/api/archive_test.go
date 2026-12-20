package api

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

const archiveURL = gamesURL + "/archive"

func TestArchiveACollection(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const list = jobsURL + "/not-queued"
		w.want(200, `[]`, "GET", list, "")
		w.games()
		w.found(catalog.Found{Path: "games/huge/x/a", Size: 1500e9}, catalog.Found{Path: "games/huge/x/b", Size: 1500e9})
		entry := func(reason string, waits, missing, items, later int, job, force string) string {
			return fmt.Sprintf(`[{"kind":"write","collection":"games","tape":"","copy":null,"reason":%q,"waiting_bytes":%d,"missing_bytes":%d,"later":{"items":%d,"bytes":%d},"job":%s,"can_force":%s,"cannot_read":false}]`, reason, waits, missing, items, later, job, force)
		}
		w.want(200, entry("first_tape", 4460e9, 0, 0, 0, "null", "true"), "GET", list, "")
		w.choice("", `{"version":1,"changes":[{"path":"$/games/retro/quake","choice":"later"}]}`)

		w.want(200, strings.ReplaceAll(`{"collection":"games","title":"Games: 1 new item → Vol. 1",`+
			`"volume":{"number":1,"first_volume":null,"tape":"T001","new":true,"items":1,"bytes":40000000000,"size_on_tape_bytes":40000279504,"missing_bytes":0,"write_seconds":285,"verify_seconds":285,"closes":false},`+
			`"next_volumes":[{"number":2,"first_volume":null,"tape":null,"new":true,"items":1,"bytes":1400000000000,"size_on_tape_bytes":1400000184684,"missing_bytes":0,"write_seconds":10000,"verify_seconds":10000,"closes":true}],`+
			`"waiting_volumes":[],"later":{"items":1,"bytes":20000000000},"too_large":[{"path":"$/games/huge/x","size_bytes":3000002971848,"room_bytes":1417874867128}],"more_too_large":0,"tapes_needed":2,"blank_tapes":null}`,
			"$", w.storage), "POST", archiveURL+"?dry_run=true", "")
		w.call("PUT", "/api/v1/inventory/blank-tapes", `{"count":0}`)
		if got := w.call("POST", archiveURL+"?dry_run=true", `{"force":true}`).Body.String(); !strings.Contains(got, `"blank_tapes":0}`) {
			t.Errorf("with force: %s", got)
		}
		if ids, _ := w.jobs(""); len(ids) != 0 {
			t.Errorf("after the dry runs, the jobs are %v", ids)
		}

		// A double click gives one job, and so does a request that is sent again.
		var all sync.WaitGroup
		codes := make(chan int, 2)
		for range cap(codes) {
			all.Go(func() { codes <- w.call("POST", archiveURL, `{"force":true}`).Code })
		}
		all.Wait()
		if a, b := <-codes, <-codes; a+b != 202+409 {
			t.Errorf("two requests at once give %d and %d", a, b)
		}
		ids, _ := w.jobs("")
		if len(ids) != 1 {
			t.Fatalf("the jobs are %v", ids)
		}
		if details := w.wantError(409, "conflict", "POST", archiveURL, `{"force":true}`); details["job"] != float64(ids[0]) {
			t.Errorf("a second job: %v", details)
		}
		w.wantError(409, "conflict", "POST", archiveURL+"?dry_run=true", "")
		w.want(200, `[]`, "GET", list, "")
		if j := w.job("GET", fmt.Sprintf("%s/%d", jobsURL, ids[0]), ""); j.Title != "Games: 1 new item → Vol. 1" || fmt.Sprint(j.Tapes) != "[T001]" || j.Automatic || j.Progress.TotalBytes != 40e9 {
			t.Errorf("the job is %+v", j)
		}

		w.call("POST", fmt.Sprintf("%s/%d/cancel", jobsURL, ids[0]), "")
		if got := w.call("GET", list, "").Body.String(); !strings.Contains(got, fmt.Sprintf(`"reason":"cancelled","waiting_bytes":4440000000000,"missing_bytes":50000000000,"later":{"items":1,"bytes":20000000000},"job":%d,`, ids[0])) {
			t.Errorf("after a cancelled job: %s", got)
		}
		j := w.job("POST", archiveURL, "", "Idempotency-Key", "k")
		if again := w.job("POST", archiveURL, "", "Idempotency-Key", "k"); again.ID != j.ID {
			t.Errorf("the same request gives the jobs %d and %d", j.ID, again.ID)
		}

		w.wantError(404, "not_found", "POST", "/api/v1/collections/nothing/archive", "")
		w.wantError(404, "not_found", "POST", "/api/v1/collections/nothing/archive?dry_run=true", "")
		w.wantError(400, "bad_request", "POST", archiveURL, `{"forse":true}`)
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", archiveURL, "")
		w.wantError(403, "forbidden_scope", "POST", archiveURL+"?dry_run=true", "")
		w.want(200, `[]`, "GET", list, "")
	})
}
