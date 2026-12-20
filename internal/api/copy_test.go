package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// A collection keeps two copies of a volume, and has one. The second tape has nothing to do with
// that.
func TestCopyATape(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/places", `{"name":"Family house"}`)
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","copies":2,"copy_places":["family-house"],"folders":[{"path":%q}]}`, w.storage+"/games"))
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb"}}, nil)
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/a=a", "games/b=bb")
		const url, waiting = tapesURL + "/T001/copy", jobsURL + "/not-queued"
		w.wantError(409, "conflict", "POST", url, "") // it is open
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Fill(first) }))

		row := func(reason, job string, force bool) {
			t.Helper()
			want := fmt.Sprintf(`{"kind":"copy","collection":"ps5","tape":"T001","copy":2,"reason":%q,"waiting_bytes":%d,"missing_bytes":0,"later":{"items":0,"bytes":0},"job":%s,"can_force":%v,"cannot_read":false}`,
				reason, w.usedOf(first), job, force)
			if got := w.call("GET", waiting, "").Body.String(); !strings.Contains(got, want) {
				t.Errorf("what waits is %s, without %s", got, want)
			}
		}
		row("staging", "null", false)
		rec := w.call("POST", url, "")
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"needed_bytes":`) || !strings.Contains(rec.Body.String(), `"free_bytes":0`) {
			t.Errorf("without room: %d %s", rec.Code, rec.Body)
		}
		w.staging = 1e15
		w.call("PUT", "/api/v1/inventory/blank-tapes", `{"count":0}`)
		row("blank_tape", "null", true)

		rec = w.call("POST", url+"?dry_run=true", "")
		var plan CopyPlan
		w.must(json.Unmarshal(rec.Body.Bytes(), &plan))
		if rec.Code != 200 || plan.Title != "Copy 2 of PS5 Vol. 1" || plan.Tape != "T001" || plan.NewTape != "T101" || plan.Copy != 2 || !plan.Wanted || plan.Continues ||
			plan.Place != "family-house" || plan.Files != 2 || plan.Bytes != 3 || plan.Staging.FreeBytes != 1e15 || plan.Staging.NeededBytes <= plan.Bytes || plan.BlankTapes == nil || *plan.BlankTapes != 0 {
			t.Errorf("the plan is %d %s", rec.Code, rec.Body)
		}
		row("blank_tape", "null", true) // a dry run adds nothing

		w.wantError(400, "bad_request", "POST", url, `{"place":"moon"}`)
		w.wantError(400, "bad_request", "POST", url+"?dry_run=true", `{"place":"moon"}`)
		w.wantError(400, "bad_request", "POST", url, `{"copy":1}`)
		w.wantError(404, "not_found", "POST", tapesURL+"/T099/copy", "")
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", url, "")
		w.caller = withScope(access.Queue)
		j := w.job("POST", url, `{"copy":2}`)
		if j.Kind != "copy" || fmt.Sprint(j.Tapes) != "[T001 T101]" || j.Automatic || j.Title != plan.Title {
			t.Errorf("the job is %+v", j)
		}
		if got := w.call("GET", waiting, "").Body.String(); strings.Contains(got, `"copy"`+`,"collection"`) {
			t.Errorf("with a job, what waits is %s", got)
		}
		rec = w.call("POST", url, "")
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"details":{"job":%d}`, j.ID)) {
			t.Errorf("a second job: %d %s", rec.Code, rec.Body)
		}
		w.job("POST", jobURL(j.ID, "/cancel"), "")
		row("cancelled", fmt.Sprint(j.ID), true)

		// The other way to say the same.
		if j := w.job("POST", jobsURL, `{"kind":"copy","tape":"T001","copy":2}`); j.Title != plan.Title {
			t.Errorf("the job is %+v", j)
		}
	})
}

func (w *workshop) usedOf(id string) int64 {
	w.t.Helper()
	one, err := w.library.Tape(w.t.Context(), id)
	w.must(err)
	return one.Usage.Used()
}
