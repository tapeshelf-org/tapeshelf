package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const docsURL = "/api/v1/collections/docs"

// docs creates a collection of snapshots with two files and a tape.
func (w *workshop) docs() {
	w.t.Helper()
	w.waiting(1, "docs", "snapshot", 30, 10)
	w.addTape(7, library.Target{Collection: "docs", Copy: 1}, tape.VolumeInfo{UUID: "a"})
}

// snapshot takes one with nothing on the tape, as it is when nobody could read a file.
func (w *workshop) snapshot(full bool) {
	w.t.Helper()
	w.must(w.store.WriteTx(w.t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(w.t.Context(), q)
		id, err := tx.Freeze("docs", 7, time.Now())
		if err != nil {
			return err
		}
		_, err = tx.PutSnapshotOnTape(id, 1, 1000*id, full)
		return errors.Join(err, tx.SnapshotDone(id))
	}))
	w.bus.Publish(events.SnapshotTaken{Collection: "docs"})
}

func TestSnapshotsInJSON(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		w.want(200, `[]`, "GET", docsURL+"/snapshots", "")
		next := func() *time.Time {
			t.Helper()
			c := get[Collection](w, docsURL)
			return c.Snapshot.NextAt
		}
		if at := next(); at != nil {
			t.Errorf("before the first one, the next one is at %v", at)
		}
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()

		w.snapshot(true)
		at := time.Now()
		first := `{"id":1,"collection":"docs","tape":"T001","taken_at":"` + at.UTC().Format(time.RFC3339) + `","kind":"full","size_bytes":1000,"files":0,"new":0,"changed":0,"deleted":0,"left_out":2,"copies":[]}`
		if e := stream.until("snapshot.taken"); e.data != first {
			t.Errorf("the event has %s, want %s", e.data, first)
		}
		w.pass(48 * time.Hour)
		w.snapshot(false)
		second := strings.NewReplacer(`"id":1`, `"id":2`, "full", "changes", ":1000", ":2000", at.UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)).Replace(first)
		w.want(200, "["+second+","+first+"]", "GET", docsURL+"/snapshots", "")
		at = time.Now()
		if got, want := next(), time.Date(at.Year(), at.Month()+3, at.Day(), 2, 0, 0, 0, time.Local); got == nil || !got.Equal(want) {
			t.Errorf("the next one is at %v, want %v", got, want)
		}

		// Nothing rebuilds the tape, and the plan says what there is instead.
		plan := get[RecoveryPlan](w, tapesURL+"/T001/recovery-plan")
		got, err := json.Marshal(plan.Snapshots)
		w.must(err)
		want := `{"on_tape":2,"also_elsewhere":0,"tapes":[],"newest_on":[],"begins_again":true,"next_at":"` + next().UTC().Format(time.RFC3339) + `","job":null,"refused":""}`
		if string(got) != want || !strings.Contains(plan.Refused, "are not rebuilt") {
			t.Errorf("the plan has %s, want %s, and %q", got, want, plan.Refused)
		}
		// Nor does the card of a failed check say so.
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: "T001", Message: "It went wrong."}, time.Now())
			return err
		}))
		if all, err := w.app.Problems(t.Context()); err != nil || len(all.All) != 1 || !all.All[0].Snapshots {
			t.Errorf("the problems are %+v, %v", all.All, err)
		}
		w.call("POST", tapesURL+"/T001/lost", "")
		refused := w.call("POST", tapesURL+"/T001/rebuild", "")
		if !strings.Contains(refused.Body.String(), plan.Refused) || refused.Code != 409 {
			t.Errorf("rebuild: %d %s", refused.Code, refused.Body)
		}

		w.emptyGames()
		w.wantError(404, "not_found", "GET", gamesURL+"/snapshots", "")
		w.wantError(404, "not_found", "GET", "/api/v1/collections/nothing/snapshots", "")
	})
}

func TestPastFiles(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		w.snapshot(true)
		first := time.Now().UTC().Format(time.RFC3339)
		w.pass(48 * time.Hour)
		files, err := w.app.PastFiles(t.Context(), "docs", collection.PastFilter{AsOf: time.Now()}, paging.Request{Limit: 10})
		w.must(err)
		gone := files.Items[0].Folder.Path
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.SetFile(t.Context(), gen.SetFileParams{ID: 1, N: 1, Size: 30e9, Nas: 1, ScanID: 1, ItemID: new(int64(1))})
		}))
		w.snapshot(false)
		second := time.Now().UTC().Format(time.RFC3339)

		list := docsURL + "/snapshots/files"
		newest := get[PastFiles](w, list)
		if newest.Snapshot != 2 || newest.TakenAt.Format(time.RFC3339) != second || newest.NextAt != nil || newest.Folder.Path != w.storage || newest.Folder.LeftOutFiles != 1 {
			t.Errorf("the newest snapshot has %+v", newest)
		}
		deleted := get[PastFiles](w, list+"?only=deleted&as_of="+first)
		if deleted.Snapshot != 1 || deleted.Only != "deleted" || deleted.NextAt == nil || deleted.NextAt.Format(time.RFC3339) != second || deleted.Folder.Files != 1 ||
			len(deleted.Items) != 1 || deleted.Items[0].Folder == nil || deleted.Items[0].File != nil || deleted.Next != nil {
			t.Errorf("what was deleted is %+v", deleted)
		}
		all := get[PastFiles](w, list+"?q=docs&as_of="+first+"&path="+gone)
		if len(all.Items) != 2 || all.Items[0].File == nil || !all.Items[0].File.LeftOut || all.Items[0].File.Same || all.Items[0].File.ModifiedAt != nil || all.Items[0].File.NASStatus == all.Items[1].File.NASStatus {
			t.Errorf("the files are %+v", all)
		}
		for query, field := range map[string]string{"?only=gone": "only", "?only=deleted": "only", "?as_of=yesterday": "as_of", "?as_of=1990-01-01T00:00:00Z": "as_of", "?cursor=x": "cursor", "?path=relative": "path"} {
			if details := w.wantError(400, "bad_request", "GET", list+query, ""); details["field"] != field {
				t.Errorf("%s: the error is about %v, want %s", query, details["field"], field)
			}
		}
		w.wantError(404, "not_found", "GET", list+"?path="+w.storage+"/nothing", "")
		w.wantError(404, "not_found", "GET", "/api/v1/collections/nothing/snapshots/files", "")
		w.emptyGames()
		w.wantError(400, "bad_request", "GET", gamesURL+"/snapshots/files", "")
	})
}

// emptyGames creates the collection games without files.
func (w *workshop) emptyGames() {
	w.t.Helper()
	w.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive","folders":[]}`)
}

func TestTakeASnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		// As the schedule does it.
		spec, at := archiving.SnapshotSpec("docs"), time.Now().AddDate(0, 3, 0)
		spec.Automatic, spec.ScheduledAt = true, &at
		scheduled, err := w.app.QueueJob(t.Context(), spec)
		w.must(err)
		jobtest.Settle()
		if j := w.job("GET", jobURL(scheduled.ID, ""), ""); j.State != "scheduled" || j.Title != "docs: snapshot → Vol. 1" || fmt.Sprint(j.Tapes) != "[T001]" || j.Progress.TotalBytes != 40e9 {
			t.Errorf("the scheduled job is %+v", j)
		}
		planned := func() *SnapshotsElsewhere {
			return get[RecoveryPlan](w, tapesURL+"/T001/recovery-plan").Snapshots
		}
		// A button that begins the scheduled job is not refused.
		if s := planned(); s.Refused != "" || s.Job != nil {
			t.Errorf("before it, the plan has %+v", s)
		}
		if first, err := w.app.FirstTape(t.Context()); err != nil || first.Job != nil {
			t.Errorf("the page First tape shows the next snapshot: %+v, %v", first.Job, err)
		}
		for _, url := range []string{docsURL + "/snapshot", jobsURL} {
			body := ""
			if url == jobsURL {
				body = `{"kind":"snapshot","collection":"docs"}`
			}
			if j := w.job("POST", url, body); j.ID != scheduled.ID || j.State == job.Scheduled {
				t.Errorf("POST %s = %+v, want the scheduled job", url, j)
			}
			if details := w.wantError(409, "conflict", "POST", url, body); details["job"] != float64(scheduled.ID) {
				t.Errorf("a second one: %v", details)
			}
			w.call("POST", jobURL(scheduled.ID, "/cancel"), "")
			w.pass(time.Minute)
			spec.ScheduledAt = new(time.Now().AddDate(0, 3, 0))
			scheduled, err = w.app.QueueJob(t.Context(), spec)
			w.must(err)
		}
		w.must(w.app.RemoveJob(t.Context(), scheduled.ID))
		if j := w.job("POST", docsURL+"/snapshot", ""); j.ID <= scheduled.ID || j.Automatic || j.AddedBy == "" {
			t.Errorf("without a scheduled job: %+v", j)
		}
		if s := planned(); s.Refused == "" || s.Job == nil || s.NextAt != nil {
			t.Errorf("with a job in the queue, the plan has %+v", s)
		}

		w.emptyGames()
		w.wantError(409, "conflict", "POST", gamesURL+"/snapshot", "")
		w.wantError(404, "not_found", "POST", "/api/v1/collections/nothing/snapshot", "")
	})
}

// The second copy of the newest snapshot: what waits, the job, and what is wrong with a request.
func TestCopyASnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const waiting = jobsURL + "/not-queued"
		w.docs()
		body := `{"kind":"snapshot_copy","collection":"docs","copy":2}`
		w.wantError(409, "conflict", "POST", jobsURL, body) // it keeps one copy
		w.call("PATCH", docsURL, `{"version":1,"copies":2}`)
		w.wantError(409, "conflict", "POST", jobsURL, body) // it has no snapshot
		w.snapshot(true)
		w.must(w.library.SetBlankTapes(t.Context(), 0))
		row := func(reason, job string, force bool) string {
			return fmt.Sprintf(`[{"kind":"snapshot_copy","collection":"docs","tape":"T001","copy":2,"reason":"%s","waiting_bytes":0,"missing_bytes":0,"later":{"items":0,"bytes":0},"job":%s,"can_force":%t,"cannot_read":false}]`, reason, job, force)
		}
		w.want(200, row("blank_tape", "null", true), "GET", waiting, "")
		w.must(w.library.SetBlankTapes(t.Context(), 2))
		w.want(200, row("soon", "null", true), "GET", waiting, "")

		w.wantError(409, "conflict", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"docs","copy":3}`)
		w.wantError(400, "bad_request", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"docs","copy":1}`)
		w.wantError(400, "bad_request", "POST", jobsURL, `{"kind":"snapshot_copy","collection":"nothing","copy":2}`)
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", jobsURL, body)
		w.caller = withScope(access.Queue)
		j := w.job("POST", jobsURL, body)
		if j.Kind != "snapshot_copy" || fmt.Sprint(j.Tapes) != "[T101]" || j.Title != "docs: snapshot → Vol. 1, copy 2" {
			t.Errorf("the job is %+v", j)
		}
		w.want(200, `[]`, "GET", waiting, "")
		if details := w.wantError(409, "conflict", "POST", jobsURL, body); details["job"] != float64(j.ID) {
			t.Errorf("a second one: %v", details)
		}
		w.call("POST", jobURL(j.ID, "/cancel"), "")
		w.want(200, row("cancelled", fmt.Sprint(j.ID), true), "GET", waiting, "")
	})
}

// What the page Snapshots says about the next snapshot, besides its date.
func TestWhyNoSnapshot(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.docs()
		want := func(when string, first, job, skipped bool) {
			t.Helper()
			got, err := w.app.Snapshots(t.Context(), "docs")
			w.must(err)
			if (got.First != nil) != first || (got.Job != nil) != job || got.Skipped.IsZero() == skipped {
				t.Errorf("%s: first %+v, job %+v, skipped %v", when, got.First, got.Job, got.Skipped)
			}
		}
		want("before the first one", true, false, false)
		spec := archiving.SnapshotSpec("docs")
		spec.Automatic, spec.ScheduledAt = true, new(time.Now().AddDate(0, 3, 0))
		scheduled, err := w.app.QueueJob(t.Context(), spec)
		w.must(err)
		jobtest.Settle()
		want("scheduled", false, false, false)
		w.job("POST", docsURL+"/snapshot", "")
		want("in the queue", false, true, false)
		w.call("POST", jobURL(scheduled.ID, "/cancel"), "")
		w.pass(time.Minute)
		want("cancelled", false, false, true)
		w.snapshot(true)
		want("after a snapshot", false, false, false)
		w.call("PATCH", docsURL, `{"version":1,"state":"stopped"}`)
		want("stopped", false, false, false)

		// What is on a tape that is gone is still history.
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Retire("T001") }))
		got, err := w.app.Snapshots(t.Context(), "docs")
		if err != nil || len(got.Taken) != 1 || got.Taken[0].Tape != "T001" {
			t.Errorf("with a retired tape: %+v, %v", got.Taken, err)
		}
	})
}
