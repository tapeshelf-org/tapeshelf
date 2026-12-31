package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// A tape is lost, and its volume gets another one. Copy 2 lacks two files, which are on the NAS
// and on copy 3.
func TestRebuildATape(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb", "games/c=ccc"}}, nil)
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/a=a", "games/b=bb", "games/c=ccc")
		second := w.addTape(2, library.Target{Collection: "ps5", Volume: 1, Copy: 2}, tape.VolumeInfo{UUID: "u2"})
		s.write(second, true, "games/a=a")
		third := w.addTape(3, library.Target{Collection: "ps5", Volume: 1, Copy: 3}, tape.VolumeInfo{UUID: "u3"})
		s.write(third, true, "games/b=bb")
		s.scan(nil, map[int64][]string{1: {"games/b"}})
		const url, list = tapesURL + "/T001/rebuild", tapesURL + "/T101/missing"

		w.want(200, `{"items":[],"next_cursor":null}`, "GET", list, "")
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			return errors.Join(tx.Miss(2), tx.Miss(3), tx.MoveMissing(1, 2))
		}))
		if got := w.call("GET", tapesURL+"/T101", "").Body.String(); !strings.Contains(got, `"missing_files":2`) {
			t.Errorf("the tape is %s", got)
		}
		var page struct {
			Items []UnreadableFile `json:"items"`
			Next  *string          `json:"next_cursor"`
		}
		rec := w.call("GET", list+"?limit=1", "")
		w.must(json.Unmarshal(rec.Body.Bytes(), &page))
		if len(page.Items) != 1 || page.Next == nil || page.Items[0].Path != w.storage+"/games/b" || page.Items[0].OnNAS || len(page.Items[0].Tapes) != 1 || page.Items[0].Tapes[0].Tape != third {
			t.Fatalf("the first page is %s", rec.Body)
		}
		if got := w.call("GET", list+"?limit=1&cursor="+*page.Next, "").Body.String(); !strings.Contains(got, "/games/c") || !strings.Contains(got, `"on_nas":true`) || !strings.HasSuffix(got, `"next_cursor":null}`) {
			t.Errorf("the second page is %s", got)
		}

		w.staging = 1e15
		w.wantError(409, "conflict", "POST", url, "") // nothing is wrong with it
		w.call("POST", tapesURL+"/T001/lost", "")
		w.staging = 0
		rec = w.call("POST", url, "")
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"needed_bytes":`) || !strings.Contains(rec.Body.String(), `"free_bytes":0`) {
			t.Errorf("without room: %d %s", rec.Code, rec.Body)
		}
		w.staging = 1e15
		w.wantError(400, "bad_request", "POST", url, `{"wait_for_copy":"yes"}`)
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/rebuild", "")
		w.wantError(404, "not_found", "GET", tapesURL+"/T099/missing", "")
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", url, "")
		w.caller = withScope(access.Queue)
		// The job may have started before the answer was read, and then has the tapes that it reads too.
		j := w.job("POST", url, `{"wait_for_copy":true}`)
		if j.Kind != "rebuild" || len(j.Tapes) < 2 || fmt.Sprint(j.Tapes[:2]) != "[T001 T002]" || j.Automatic || j.Title != "Rebuild PS5 Vol. 1" {
			t.Errorf("the job is %+v", j)
		}
		if got := w.call("GET", tapesURL+"/T001/recovery-plan", "").Body.String(); !strings.Contains(got, fmt.Sprintf(`"successor":"T002","next_tape":"T003","rebuild_job":%d,"rebuild_refused":"",`, j.ID)) || !strings.HasSuffix(got, `"snapshots":null}`) {
			t.Errorf("the plan is %s", got)
		}
		rec = w.call("POST", url, "")
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"details":{"job":%d}`, j.ID)) {
			t.Errorf("a second job: %d %s", rec.Code, rec.Body)
		}
		w.job("POST", jobURL(j.ID, "/cancel"), "")

		// The same request gives a tape that counts what it lacks.
		if j := w.job("POST", tapesURL+"/T101/rebuild", ""); j.Title != "Add what T101 lacks" || len(j.Tapes) == 0 || j.Tapes[0] != "T101" {
			t.Errorf("the job is %+v", j)
		}
		// The other way to say it.
		if j := w.job("POST", jobsURL, `{"kind":"rebuild","tape":"T001"}`); j.Title != "Rebuild PS5 Vol. 1" {
			t.Errorf("the job is %+v", j)
		}
	})
}
