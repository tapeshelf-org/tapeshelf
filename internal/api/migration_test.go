package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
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
