package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
)

// problem returns the problem with a number.
func (w *workshop) problem(id int64) Problem {
	w.t.Helper()
	return w.readProblem("GET", fmt.Sprintf("%s/%d", problemsURL, id), "")
}

func (w *workshop) readProblem(method, url, body string) Problem {
	w.t.Helper()
	rec := w.call(method, url, body)
	var p Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("%s %s %s = %d %s, want a problem", method, url, body, rec.Code, rec.Body)
	}
	return p
}

// insert puts a new tape of a kind into the drive, and returns its number on the shelf.
func (w *workshop) insert(kind simulator.TapeKind) string {
	w.t.Helper()
	w.must(w.sim.AddTape(kind, 5, false))
	tapes := w.sim.State().Tapes
	id := tapes[len(tapes)-1].ID
	w.must(w.sim.Insert(id))
	w.pass(2 * time.Minute) // the job mounts it
	return id
}

// pass lets time go by on the fake clock.
func (w *workshop) pass(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// A script that erases a tape has to say so in a word, for the tape that is in the drive.
func TestErasingWithAScript(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		events := w.listen("")
		defer events.close()
		id := w.job("POST", driveURL+"/test", "").ID
		w.insert(simulator.TapeVolume)
		var opened Problem
		if err := json.Unmarshal([]byte(events.until("problem.opened").data), &opened); err != nil {
			t.Fatal(err)
		}
		j := w.job("GET", jobURL(id, ""), "")
		if j.State != "waiting" || j.Wait.Reason != "decision" || j.Problem == nil || *j.Problem != opened.ID {
			t.Fatalf("the job is %+v with %+v", j, j.Wait)
		}
		p := w.problem(opened.ID)
		e := p.Erase
		if p.Kind != "erase" || p.Job == nil || *p.Job != id || p.Drive != simulator.Serial || len(p.Actions) != 1 || p.Actions[0] != "erase" || p.ResolvedAt != nil ||
			!strings.Contains(p.Message, "is not blank. It is not in the catalog.") {
			t.Errorf("the problem is %+v", p)
		}
		if e == nil || e.Cartridge == "" || e.Generation != "lto5" || e.Files == nil || e.Tapeshelf || e.Number != "" || e.State != "" {
			t.Errorf("the tape of the question is %+v", e)
		}

		url := fmt.Sprintf("%s/%d/resolve", problemsURL, p.ID)
		for _, body := range []string{
			`{"action":"erase"}`, `{"action":"erase","confirm":""}`, `{"action":"erase","confirm":"erase"}`, `{"action":"erase","confirm":" ERASE"}`,
			`{"action":"erase","confirm":"ERASE "}`, `{"action":"erase","confirm":"yes"}`,
		} {
			w.wantError(400, "confirm_required", "POST", url, body)
		}
		for _, body := range []string{``, `{"confirm":"ERASE"}`, `{"action":"continue","confirm":"ERASE"}`} {
			if details := w.wantError(400, "bad_request", "POST", url, body); details["field"] != "action" {
				t.Errorf("%q: details = %v, want the field action", body, details)
			}
		}
		if d := w.drive(); d.Loaded == nil || d.Loaded.Blank {
			t.Fatalf("after refused answers, the drive has %+v", d.Loaded)
		}

		p = w.readProblem("POST", url, `{"action":"erase","confirm":"ERASE"}`)
		if p.ResolvedAt == nil || p.Action != "erase" || len(p.Actions) != 0 {
			t.Errorf("the answered problem is %+v", p)
		}
		w.wantError(409, "conflict", "POST", url, `{"action":"erase","confirm":"ERASE"}`)
		events.until("problem.resolved")
		for j.State != "done" {
			time.Sleep(time.Minute)
			if j = w.job("GET", jobURL(id, ""), ""); j.State != "running" && j.State != "done" {
				t.Fatalf("after the answer, the job is %+v", j)
			}
		}
	})
}

// The answer is for the tape about which the job has asked.
func TestAnAnswerAboutATapeThatIsGone(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		id := w.job("POST", driveURL+"/test", "").ID
		tape := w.insert(simulator.TapeVolume)
		first := *w.job("GET", jobURL(id, ""), "").Problem
		w.want(204, "", "POST", driveURL+"/eject", "")
		w.must(w.sim.TakeOut())
		w.must(w.sim.Insert(tape))
		url := fmt.Sprintf("%s/%d/resolve", problemsURL, first)
		rec := w.call("POST", url, `{"action":"erase","confirm":"ERASE"}`)
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), "wrong_tape") && !strings.Contains(rec.Body.String(), "conflict") && !strings.Contains(rec.Body.String(), "drive_busy") {
			t.Errorf("the answer about a tape that was taken out is %d %s", rec.Code, rec.Body)
		}
		time.Sleep(2 * time.Minute)
		jobtest.Settle()
		w.wantError(409, "conflict", "POST", url, `{"action":"erase","confirm":"ERASE"}`)
		if p := w.problem(first); p.ResolvedAt == nil || p.Action != "" {
			t.Errorf("the first question is %+v", p)
		}
		j := w.job("GET", jobURL(id, ""), "")
		if j.Problem == nil || *j.Problem == first {
			t.Errorf("the job asks about the problem %v, want a new question", j.Problem)
		}
		if d := w.drive(); d.Loaded == nil || d.Loaded.Blank {
			t.Errorf("the drive has %+v", d.Loaded)
		}
	})
}

// The shortcut goes before the queue, also when it is created like any other job.
func TestCleaningGoesFirst(t *testing.T) {
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		running := w.job("POST", jobsURL, writeJob).ID
		waits := w.job("POST", jobsURL, writeJob).ID
		w.want(204, "", "DELETE", jobURL(w.job("POST", driveURL+"/clean", "").ID, ""), "")
		clean := w.job("POST", jobsURL, `{"kind":"clean","drive":"SIMULATOR"}`)
		if clean.Kind != "clean" || clean.Position != 1 {
			t.Errorf("the cleaning is %+v", clean)
		}
		if ids, _ := w.jobs("?state=queued"); len(ids) != 2 || ids[0] != clean.ID || ids[1] != waits {
			t.Errorf("the queue is %v", ids)
		}
		if details := w.wantError(409, "conflict", "POST", driveURL+"/clean", ""); details["job"] != float64(clean.ID) {
			t.Errorf("a second cleaning: %v", details)
		}
		w.job("POST", jobURL(running, "/cancel"), "")
		j := w.job("GET", jobURL(clean.ID, ""), "")
		if j.State != "waiting" || j.Wait.Reason != "cleaning" || j.Steps[0].Name != "clean" {
			t.Errorf("the cleaning is %+v with %+v", j, j.Wait)
		}
		w.insert(simulator.TapeCleaning)
		time.Sleep(10 * time.Minute)
		if j = w.job("GET", jobURL(clean.ID, ""), ""); j.State != "done" {
			t.Errorf("the cleaning is %+v", j)
		}
		if d := w.drive(); d.LastCleanedAt == nil {
			t.Errorf("after the cleaning, the drive is %+v", d)
		}
		if j = w.job("GET", jobURL(waits, ""), ""); j.StartedAt == nil {
			t.Errorf("after the cleaning, the queue does not go on: %+v", j)
		}
	})
}
