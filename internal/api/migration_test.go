package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// TestMigration is about the requests and answers. What the choices do to the jobs is in
// test/e2e/generations_test.go.
func TestMigration(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const planURL, applyURL = "/api/v1/migration/plan", "/api/v1/migration/apply"
		ask := func(url, body string) (p MigrationPlan) {
			t.Helper()
			rec := w.call("POST", url, body)
			if rec.Code != 200 {
				t.Fatalf("POST %s %s: %d %s", url, body, rec.Code, rec.Body)
			}
			w.must(json.Unmarshal(rec.Body.Bytes(), &p))
			return p
		}
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive"}`)
		w.addTape(101, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		w.must(w.library.SetBlankTapes(t.Context(), 3))

		p := ask(planURL, `{"generation":"lto9","keep_both":false}`)
		version := p.Version
		w.want(200, strings.NewReplacer("\n", "", "\t", "").Replace(`{"version":"`+version+`","generation":"lto9","generations":["lto6","lto7","lto8","lto9","lto10"],"connected":[],"keep_both":false,"drive":null,"old_drive":"SIMULATOR","applied_at":null,
			"tape_bytes":17549000000000,"old_tapes":[{"generation":"lto5","tapes":1,"readable":false,"writable":false}],"only_old_drive_reads":["T001"],
			"tapes_needed":0,"tapes_to_buy":0,"can_merge":false,"tapes_to_buy_if_merged":0,"old_tapes_needed":0,"old_tapes_to_buy":0,"impossible_copies":0,
			"blank_tapes":{"count":3,"generation":"lto5","freed":0,"useless":3},"source_bytes_per_second":null,"through_staging":false,
			"collections":[{"collection":"ps5","full_volumes":0,"open_tape":"T001","free_bytes":`+freeOf(p)+`,"waiting_bytes":0,"next_volume":2,"start_volume_at_bytes":50000000000,
			"next_snapshot_at":null,"options":[],"choice":"close_open","stuck":true,"new_volumes":0,"new_copies":0}]}`),
			"POST", planURL, `{"generation":"lto9","keep_both":false}`)
		if p := ask(planURL, `{"choices":{"ps5":"keep_chain","nothing":"start_now"}}`); *p.Generation != "lto7" || !p.KeepBoth || *p.CollectionChanges[0].Choice != "finish_open" {
			t.Errorf("without choices that are possible: %+v", p)
		}
		for body, field := range map[string]string{`{"generation":"lto99"}`: "generation", `{"generation":7}`: "generation", `{"old_tapes":"merge"}`: "old_tapes"} {
			if details := w.wantError(400, "bad_request", "POST", planURL, body); details["field"] != field {
				t.Errorf("%s: the details are %v", body, details)
			}
		}

		if details := w.wantError(400, "bad_request", "POST", applyURL, `{}`); details["field"] != "version" {
			t.Errorf("without a version: %v", details)
		}
		w.wantError(409, "conflict", "POST", applyURL, `{"version":"`+version+`"}`) // no drive
		shelf, err := fake.Open(t.TempDir())
		w.must(err)
		newer, err := shelf.AddDrive(fake.DriveOptions{Serial: "NEW", Generation: 7})
		w.must(err)
		w.plugged.Store(newer)
		w.pass(6 * time.Second)
		p = ask(planURL, `{}`)
		if details := w.wantError(409, "conflict", "POST", applyURL, `{"version":"`+version+`"}`); details["version"] != p.Version {
			t.Errorf("the details are %v, and the plan has %s", details, p.Version)
		}
		for _, body := range []string{`"generation":"lto5"`, `"choices":{"ps5":"start_now"}`, `"choices":{"nothing":"start_now"}`} {
			w.wantError(400, "bad_request", "POST", applyURL, `{"version":"`+p.Version+`",`+body+`}`)
		}
		w.wantError(409, "conflict", "POST", applyURL, `{"version":"`+p.Version+`","generation":"lto8"}`)

		p = ask(applyURL, `{"version":"`+p.Version+`","choices":{"ps5":"close_open"}}`)
		if p.AppliedAt == nil || *p.Drive != "NEW" || *p.CollectionChanges[0].Choice != "close_open" || p.Blank.Count != nil {
			t.Errorf("the plan that was applied: %+v", p)
		}
		// A drive whose role does not let it begin volumes has no use for the choices.
		w.call("PATCH", "/api/v1/drives/NEW", `{"version":2,"role":"read_only"}`)
		rec, _ := w.send("POST", applyURL, `{"version":"`+ask(planURL, `{}`).Version+`"}`)
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), "begins no new volumes") {
			t.Errorf("a drive that only reads: %d %s", rec.Code, rec.Body)
		}
	})
}

// Without a drive of the generation of the plan, the plan is not applied, and nothing of it is stored:
// the plan has the same version afterwards, and was never applied. First there is no newer drive at all,
// then one of another generation.
func TestApplyNeedsADriveOfThatGeneration(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive"}`)
		w.addTape(101, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		plan := func(generation string) (p MigrationPlan) {
			t.Helper()
			rec := w.call("POST", "/api/v1/migration/plan", `{"generation":"`+generation+`"}`)
			if rec.Code != 200 {
				t.Fatalf("the plan for %s: %d %s", generation, rec.Code, rec.Body)
			}
			w.must(json.Unmarshal(rec.Body.Bytes(), &p))
			return p
		}
		refused := func(generation, says string) {
			t.Helper()
			before := plan(generation)
			if before.Drive != nil || len(before.CollectionChanges) != 1 || before.CollectionChanges[0].Choice == nil {
				t.Fatalf("the plan for %s is %+v", generation, before)
			}
			body := fmt.Sprintf(`{"version":%q,"generation":%q,"choices":{"ps5":%q}}`, before.Version, generation, *before.CollectionChanges[0].Choice)
			rec := w.call("POST", "/api/v1/migration/apply", body)
			var answer errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != 409 || answer.Error.Code != "conflict" || answer.Error.Message != says {
				t.Errorf("%s: the answer is %d %s", generation, rec.Code, rec.Body)
			}
			if after := plan(generation); after.Version != before.Version || after.AppliedAt != nil || *after.CollectionChanges[0].Choice != *before.CollectionChanges[0].Choice {
				t.Errorf("%s: before %+v, and after %+v", generation, before, after)
			}
		}
		refused("lto7", "No LTO-7 drive is connected, so there is nothing to apply yet.")

		shelf, err := fake.Open(t.TempDir())
		w.must(err)
		newer, err := shelf.AddDrive(fake.DriveOptions{Serial: "NEW", Generation: 7})
		w.must(err)
		w.plugged.Store(newer)
		w.pass(6 * time.Second)
		if p := plan("lto7"); p.Drive == nil || *p.Drive != "NEW" {
			t.Fatalf("the LTO-7 drive is not there: %+v", p)
		}
		refused("lto8", "No LTO-8 drive is connected, so there is nothing to apply yet.")
		var d Drive
		w.must(json.Unmarshal(w.call("GET", drivesURL+"/NEW", "").Body.Bytes(), &d))
		if d.State != drives.StateNew || d.Role != "" {
			t.Errorf("the LTO-7 drive was given jobs: %+v", d)
		}
	})
}

func freeOf(p MigrationPlan) string {
	text, _ := json.Marshal(p.CollectionChanges[0].FreeBytes)
	return string(text)
}

// A home whose tapes are of the newest generation has nothing to plan.
func TestNothingNewer(t *testing.T) {
	t.Parallel()
	withDrive(t, 10, func(t *testing.T, w *workshop) {
		var p MigrationPlan
		w.must(json.Unmarshal(w.call("POST", "/api/v1/migration/plan", `{}`).Body.Bytes(), &p))
		if p.Generation != nil || len(p.Generations) != 0 || p.CollectionChanges == nil {
			t.Errorf("the plan is %+v", p)
		}
		w.wantError(409, "conflict", "POST", "/api/v1/migration/apply", `{"version":"`+p.Version+`"}`)
	})
}

// A drive of a newer generation is here, and an old tape has a whole volume.
func TestMoveACollection(t *testing.T) {
	t.Parallel()
	withDrive(t, 7, func(t *testing.T, w *workshop) {
		const url = "/api/v1/migration/collections/ps5/start"
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		w.staging = 1e15
		if rec := w.call("POST", url, ""); rec.Code != 409 || !strings.Contains(rec.Body.String(), "nothing on tapes that are older than LTO-7") {
			t.Errorf("without a tape: %d %s", rec.Code, rec.Body)
		}
		s.scan(map[int64][]string{1: {"games/a=a", "games/b=bb"}}, nil)
		s.write(w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"}), true, "games/a=a")

		w.wantError(404, "not_found", "POST", "/api/v1/migration/collections/ps9/start", "")
		w.staging = 0
		if details := w.wantError(409, "conflict", "POST", url, ""); details["free_bytes"] != float64(0) || details["needed_bytes"] == nil {
			t.Errorf("without room: %v", details)
		}
		w.staging = 1e15
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", url, "")
		w.caller = withScope(access.Queue)
		j := w.job("POST", url, "")
		if j.Kind != "migrate" || j.Title != "Move PS5 to LTO-7" || j.Collection != "ps5" || fmt.Sprint(j.Tapes) != "[T001 T002]" {
			t.Errorf("the job is %+v", j)
		}
		if details := w.wantError(409, "conflict", "POST", jobsURL, `{"kind":"migrate","collection":"ps5"}`); details["job"] != float64(j.ID) {
			t.Errorf("a second one: %v", details)
		}
		// Nothing is added to the old tapes meanwhile.
		if rec := w.call("POST", "/api/v1/collections/ps5/archive", `{"force":true}`); rec.Code != 409 || !strings.Contains(rec.Body.String(), "moves PS5 to new tapes") {
			t.Errorf("a job that writes: %d %s", rec.Code, rec.Body)
		}
		if got := w.call("GET", "/api/v1/jobs/not-queued", "").Body.String(); !strings.Contains(got, `"reason":"moving"`) {
			t.Errorf("what waits: %s", got)
		}
		w.job("POST", jobURL(j.ID, "/cancel"), "")
		w.job("POST", "/api/v1/collections/ps5/archive", `{"force":true}`)
	})
}
