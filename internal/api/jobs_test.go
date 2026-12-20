package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// testKinds are a job that writes for ten minutes, one that waits for the tape T010,
// and one that fails.
func testKinds() map[string]*jobtest.Kind {
	return map[string]*jobtest.Kind{
		"write": {OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			total := job.Amount{Bytes: 6000, Files: 60}
			for i := range int64(6000) {
				if run.PauseRequested() {
					return job.Pause(), nil
				}
				select {
				case <-time.After(100 * time.Millisecond):
					run.Progress(job.Amount{Bytes: i + 1, Files: (i + 1) / 100}, total)
				case <-ctx.Done():
					return job.Outcome{}, ctx.Err()
				}
			}
			return job.End(), nil
		}},
		"copy": {OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
			return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T010", Generation: 5}), nil
		}},
		"check": {OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
			return job.Outcome{}, fmt.Errorf("read /dev/nst0: %w", tape.ErrWrongTape)
		}},
	}
}

const (
	writeJob = `{"kind":"write"}`
	copyJob  = `{"kind":"copy"}`
)

// TestJobActions does with jobs what every row of "Jobs and queue" in docs/api.md
// says, and what is impossible in each state.
func TestJobActions(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		refused := func(message, method, url, body string) {
			t.Helper()
			rec := w.call(method, url, body)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"conflict","message":"`+message+`"`) {
				t.Errorf("%s %s = %d %s, want a conflict with the message %q", method, url, rec.Code, rec.Body, message)
			}
		}
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", jobsURL, "")

		first := w.job("POST", jobsURL, writeJob).ID
		second := w.job("POST", jobsURL, copyJob).ID
		third := w.job("POST", jobsURL, writeJob).ID
		time.Sleep(10 * time.Second)
		jobtest.Settle()
		j := w.job("GET", jobURL(first, ""), "")
		p := j.Progress
		if j.State != "running" || j.AddedBy != accesstest.Owner.Name || j.Drive != simulator.Serial || j.StartedAt == nil || len(j.Steps) != 1 {
			t.Errorf("the job that runs is %+v", j)
		}
		// It has moved 10 of 6000 bytes a second for ten seconds.
		if p == nil || p.DoneBytes != 100 || p.TotalBytes != 6000 || p.Rate < 9 || p.Rate > 10 || p.ETA == nil || *p.ETA < 580 || *p.ETA > 600 || p.FilesDone != 1 || p.FilesTotal != 60 {
			t.Errorf("its progress is %+v", p)
		}
		refused("Job 1 is running, so it cannot be removed.", "DELETE", jobURL(first, ""), "")
		refused("Job 1 is running, so it cannot be moved.", "POST", jobURL(first, "/move"), `{"to":"up"}`)
		refused("Job 1 is running, so it cannot be resumed.", "POST", jobURL(first, "/resume"), "")
		refused("Job 1 is running, so it cannot be started early.", "POST", jobURL(first, "/run-now"), "")
		refused("Job 1 is running, so it cannot be skipped.", "POST", jobURL(first, "/skip"), "")
		refused("Job 1 is running, so it cannot be snoozed.", "POST", jobURL(first, "/snooze"), `{"seconds":60}`)
		refused("Job 2 is in the queue, so it cannot be paused.", "POST", jobURL(second, "/pause"), "")
		refused("Job 2 is in the queue, so it cannot be resumed.", "POST", jobURL(second, "/resume"), "")

		if j = w.job("POST", jobURL(first, "/pause"), ""); j.State != "pausing" {
			t.Errorf("after pause, the job is %s", j.State)
		}
		time.Sleep(time.Second)
		jobtest.Settle()
		if j = w.job("GET", jobURL(first, ""), ""); j.State != "paused" {
			t.Errorf("a moment after pause, the job is %s", j.State)
		}

		// While it is paused, nothing else starts.
		if j = w.job("POST", jobURL(third, "/move"), `{"to":"up"}`); j.Position != 1 {
			t.Errorf("after up, the job is at %d", j.Position)
		}
		if j = w.job("POST", jobURL(third, "/move"), `{"to":"down"}`); j.Position != 2 {
			t.Errorf("after down, the job is at %d", j.Position)
		}
		if j = w.job("POST", jobURL(third, "/move"), `{"to":"front"}`); j.Position != 1 {
			t.Errorf("after front, the job is at %d", j.Position)
		}
		at := time.Now().Add(time.Hour)
		scheduled, err := w.app.QueueJob(access.With(t.Context(), accesstest.Owner), job.Spec{Kind: "write", ScheduledAt: &at})
		w.must(err)
		if j = w.job("GET", jobURL(scheduled.ID, ""), ""); j.State != "scheduled" || j.Position != 3 || j.ScheduledAt == nil || !j.ScheduledAt.Equal(at.Truncate(time.Second)) {
			t.Errorf("the scheduled job is %+v", j)
		}
		if j = w.job("POST", jobURL(scheduled.ID, "/run-now"), ""); j.State != "queued" || j.Position != 1 {
			t.Errorf("after run-now, the job is %s at %d", j.State, j.Position)
		}
		if ids, _ := w.jobs(""); !slices.Equal(ids, []int64{first, scheduled.ID, third, second}) {
			t.Errorf("the jobs are %v", ids)
		}
		w.want(204, "", "DELETE", jobURL(scheduled.ID, ""), "")
		w.wantError(404, "not_found", "GET", jobURL(scheduled.ID, ""), "")
		w.want(204, "", "DELETE", jobURL(third, ""), "")

		// The drive is free, so the job can have begun before the answer is put together.
		if j = w.job("POST", jobURL(first, "/resume"), ""); j.State != "queued" && j.State != "running" {
			t.Errorf("after resume, the job is %s", j.State)
		}
		w.job("POST", jobURL(first, "/cancel"), "")
		time.Sleep(time.Second)
		jobtest.Settle()
		if j = w.job("GET", jobURL(first, ""), ""); j.State != "cancelled" || j.FinishedAt == nil || j.Steps[0].State != "cancelled" {
			t.Errorf("after cancel, the job is %+v", j)
		}
		refused("Job 1 is cancelled, so it cannot be cancelled.", "POST", jobURL(first, "/cancel"), "")
		refused("Job 1 is cancelled, so it cannot be removed.", "DELETE", jobURL(first, ""), "")

		// The next one waits for a tape.
		j = w.job("GET", jobURL(second, ""), "")
		if j.State != "waiting" || j.Wait == nil || j.Wait.Since.IsZero() {
			t.Fatalf("the job is %s and waits for %+v", j.State, j.Wait)
		}
		if want := (JobWait{Reason: "tape", Tape: "T010", Generation: "lto5", Since: j.Wait.Since}); *j.Wait != want {
			t.Errorf("the job waits for %+v, want %+v", j.Wait, want)
		}
		seen, before := j.Wait.Since.Format(time.RFC3339Nano), j.Wait.Since.Add(-time.Minute).Format(time.RFC3339Nano)
		w.wantError(409, "conflict", "POST", jobURL(second, "/snooze"), `{"seconds":60,"since":"`+before+`"}`)
		w.wantError(409, "conflict", "POST", jobURL(second, "/skip"), `{"since":"`+before+`"}`)
		if j = w.job("POST", jobURL(second, "/snooze"), `{"seconds":3600}`); j.Wait.SnoozedUntil == nil || time.Until(*j.Wait.SnoozedUntil) < 59*time.Minute {
			t.Errorf("after snooze, the job waits for %+v", j.Wait)
		}
		// The fourth is a minute when it is in nanoseconds in 64 bits.
		for _, seconds := range []string{"0", "-1", "604801", "18446744134", "9223372036854775807"} {
			if details := w.wantError(400, "bad_request", "POST", jobURL(second, "/snooze"), `{"seconds":`+seconds+`}`); details["field"] != "seconds" {
				t.Errorf("snooze for %s: details = %v", seconds, details)
			}
		}
		failing := w.job("POST", jobsURL, `{"kind":"check"}`).ID
		if j = w.job("GET", jobURL(failing, ""), ""); j.State != "queued" {
			t.Errorf("behind a job that waits, the next one is %s", j.State)
		}
		w.job("POST", jobURL(second, "/skip"), `{"since":"`+seen+`"}`)
		refused("Job 2 does not keep other jobs from running.", "POST", jobURL(second, "/skip"), "")

		// The reason of a failure is in its step, and the log has it too.
		const reason = "Another tape than the expected one is in the drive."
		if j = w.job("GET", jobURL(failing, ""), ""); j.State != "failed" || j.Steps[0].State != "failed" || j.Steps[0].Detail != reason {
			t.Errorf("the failed job is %+v", j)
		}
		rec := w.call("GET", jobURL(failing, "/log"), "")
		var lines []JobLogLine
		if err := json.Unmarshal(rec.Body.Bytes(), &lines); err != nil || len(lines) != 2 || lines[1].Text != "Failed: "+reason {
			t.Errorf("the log is %s, %v", rec.Body, err)
		}
		if strings.Contains(rec.Body.String(), "/dev/nst0") {
			t.Errorf("the log says more than the user may know: %s", rec.Body)
		}
	})
}

// Another drive or worker can take a job between the moment when a script has read
// it and the moment when it moves it.
func TestMoveAJobThatHasJustBegun(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		waiting := w.job("POST", jobsURL, copyJob).ID
		next := w.job("POST", jobsURL, writeJob).ID
		if j := w.job("GET", jobURL(next, ""), ""); j.State != "queued" {
			t.Fatalf("the job is %s", j.State)
		}
		w.job("POST", jobURL(waiting, "/cancel"), "")
		time.Sleep(time.Second)
		w.wantError(409, "conflict", "POST", jobURL(next, "/move"), `{"to":"up"}`)
		w.wantError(409, "conflict", "DELETE", jobURL(next, ""), "")
	})
}

func TestCreateJobRefuses(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		for body, want := range map[string]struct{ field, message string }{
			`{}`:                    {"kind", "kind must be a kind of job that this version knows. Possible are catalog_rebuild, check, clean, copy, drive_check, drive_test, migrate, rebuild, write."},
			`{"kind":"restore"}`:    {"kind", "kind must be a kind of job that this version knows. Possible are catalog_rebuild, check, clean, copy, drive_check, drive_test, migrate, rebuild, write."},
			`{"kind":7}`:            {"kind", "kind must be a text."},
			`{"kind":"drive_test"}`: {"drive", "drive must be the serial number of a drive."},
			`{"kind":"drive_test","drive":"HU1","files":[1]}`: {"", "A drive test has only the parameter drive, the serial number of the drive."},
			`{"kind":"drive_test","drive":7}`:                 {"", "A drive test has only the parameter drive, the serial number of the drive."},
			`{"kind":"drive_test","drive":"SIMULATOR"`:        {"", "The body is not valid JSON."},
			`[]`: {"", "The body must be a JSON object."},
		} {
			rec := w.call("POST", jobsURL, body)
			var answer errorBody
			err := json.Unmarshal(rec.Body.Bytes(), &answer)
			field, _ := answer.Error.Details["field"].(string)
			if err != nil || rec.Code != 400 || field != want.field || answer.Error.Message != want.message {
				t.Errorf("POST %s = %d %s, want the field %q and the message %q", body, rec.Code, rec.Body, want.field, want.message)
			}
		}
		w.wantError(404, "not_found", "POST", jobsURL, `{"kind":"drive_test","drive":"HU1"}`)
		if details := w.wantError(400, "bad_request", "POST", jobsURL+"?dry_run=true", writeJob); details["field"] != "dry_run" {
			t.Errorf("a dry run of a job that writes: %v", details)
		}

		// POST /drives/{id}/test needs the same scope, and this is not a way around it.
		w.caller = withScope(access.Queue)
		if details := w.wantError(403, "forbidden_scope", "POST", jobsURL, `{"kind":"drive_test","drive":"SIMULATOR"}`); details["scope"] != "admin" {
			t.Errorf("details = %v, want the scope admin", details)
		}
		if ids, _ := w.jobs(""); len(ids) != 0 {
			t.Errorf("refused requests have created the jobs %v", ids)
		}
		w.job("POST", jobsURL, writeJob)
	})
}

// A client that gets no answer repeats its request, perhaps while the first one
// still runs.
func TestCreateJobOnce(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		const clients = 20
		answers := make(chan *httptest.ResponseRecorder)
		for range clients {
			go func() { answers <- w.call("POST", jobsURL, writeJob, "Idempotency-Key", "k") }()
		}
		created := 0
		for range clients {
			rec := <-answers
			switch {
			case rec.Code == http.StatusAccepted && strings.HasPrefix(rec.Body.String(), `{"id":1,`):
				created++
			case rec.Code == http.StatusConflict && strings.Contains(rec.Body.String(), string(fault.RequestInProgress)):
			default:
				t.Errorf("got %d %s", rec.Code, rec.Body)
			}
		}
		again := w.call("POST", jobsURL, writeJob, "Idempotency-Key", "k")
		if created == 0 || again.Header().Get("Idempotency-Replayed") != "true" || !strings.HasPrefix(again.Body.String(), `{"id":1,`) {
			t.Errorf("%d requests got the job, and a later one %d %s", created, again.Code, again.Body)
		}
		if ids, _ := w.jobs(""); len(ids) != 1 {
			t.Errorf("there are the jobs %v, want one", ids)
		}
		w.wantError(422, "idempotency_key_reused", "POST", jobsURL, copyJob, "Idempotency-Key", "k")
	})
}

// TestHistoryWhileJobsFinish reads the history in pages while new jobs get into it.
func TestHistoryWhileJobsFinish(t *testing.T) {
	t.Parallel()
	withWorkshop(t, map[string]*jobtest.Kind{"write": {}}, func(t *testing.T, w *workshop) {
		// Several end in the same second.
		finish := func(n int) {
			for range n {
				w.job("POST", jobsURL, writeJob)
			}
		}
		finish(7)
		time.Sleep(time.Minute)
		var ids []int64
		query := "?state=done,failed,cancelled&limit=2"
		next := "first"
		for next != "" {
			var page []int64
			if next == "first" {
				page, next = w.jobs(query)
			} else {
				page, next = w.jobs(query + "&cursor=" + next)
			}
			ids = append(ids, page...)
			finish(1)
		}
		if want := []int64{7, 6, 5, 4, 3, 2, 1}; !slices.Equal(ids, want) {
			t.Errorf("the pages have %v, want %v", ids, want)
		}
		if ids, _ := w.jobs("?state=running&state=queued"); len(ids) != 0 {
			t.Errorf("no job is under way, but the list has %v", ids)
		}
		for query, field := range map[string]string{"?state=finished": "state", "?state=": "state", "?state=done,": "state", "?cursor=x": "cursor", "?limit=0": "limit"} {
			if details := w.wantError(400, "bad_request", "GET", jobsURL+query, ""); details["field"] != field {
				t.Errorf("%s: details = %v, want the field %s", query, details, field)
			}
		}
	})
}

// TestEveryRouteChecksItsCallerFirst sends requests for things that do not exist to
// every endpoint.
func TestEveryRouteChecksItsCallerFirst(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	c.api.Walk(func(pattern string, needed access.Scope, _ ...any) {
		i := slices.Index(access.Scopes, needed)
		method, path, _ := strings.Cut(pattern, " ")
		path = wildcard.ReplaceAllString(path, "999")
		if needed != access.None {
			rec := httptest.NewRecorder()
			requestid.Middleware(c.api).ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s without a caller = %d, want 401", pattern, rec.Code)
			}
		}
		if i > 0 {
			c.caller = withScope(access.Scopes[i-1])
			if details := c.wantError(403, "forbidden_scope", method, path, ""); details["scope"] != string(needed) {
				t.Errorf("%s: details = %v, want the scope %s", pattern, details, needed)
			}
		}
	})
}

func TestJobsAndDrivesThatDoNotExist(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.api.Walk(func(pattern string, _ access.Scope, _ ...any) {
			method, path, _ := strings.Cut(pattern, " ")
			if !strings.HasPrefix(path, jobsURL+"/{id}") && !strings.HasPrefix(path, drivesURL+"/{id}") && !strings.HasPrefix(path, problemsURL+"/{id}") {
				return
			}
			body := ""
			switch {
			case strings.HasSuffix(path, "/move"):
				body = `{"to":"up"}`
			case strings.HasSuffix(path, "/snooze"):
				body = `{"seconds":60}`
			case strings.HasSuffix(path, "/adopt"):
				body = `{"mode":"replace"}`
			}
			for _, id := range []string{"999", "x"} {
				w.wantError(404, "not_found", method, strings.Replace(path, "{id}", id, 1), body)
			}
		})
	})
}
