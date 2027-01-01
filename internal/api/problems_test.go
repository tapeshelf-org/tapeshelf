package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// problems returns the list that a script gets.
func (w *workshop) problems(query string) (all []Problem, next string) {
	w.t.Helper()
	rec := w.call("GET", problemsURL+query, "")
	var page struct {
		Items      []Problem `json:"items"`
		NextCursor *string   `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("GET %s%s = %d %s", problemsURL, query, rec.Code, rec.Body)
	}
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	return page.Items, next
}

// opener is a kind of job that has a problem of a kind, and ends after the answer.
func opener(kind *problem.Kind, answers *[]string) *jobtest.Kind {
	return &jobtest.Kind{
		OnLook: func(r job.Record, _ tape.Status) (job.Sight, error) {
			if r.Wait.Answer != "" {
				return job.Right, nil
			}
			return job.NotYet, nil
		},
		OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			if run.Wait != nil && run.Wait.Answer != "" {
				*answers = append(*answers, run.Wait.Answer)
				return job.End(), nil
			}
			p := problem.New{Kind: *kind, Drive: simulator.Serial, Message: "It went wrong.", Facts: struct{}{}}
			switch kind.Effect() {
			case problem.Waits:
				return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}).Opening(p), nil
			case problem.WaitsThenStops:
				return job.TryAgain(job.Retry{Every: time.Hour, For: 2 * time.Hour, Waiting: p.Message, GivenUp: p.Message}).Opening(p), nil
			}
			return job.Stop(p.Message, 0).Opening(p), nil
		},
	}
}

// open makes a problem of a kind, and returns it.
func (w *workshop) open(kind problem.Kind) Problem {
	w.t.Helper()
	if kind.Effect() != problem.Reports {
		id := w.job("POST", jobsURL, writeJob).ID
		w.pass(time.Minute)
		j := w.job("GET", jobURL(id, ""), "")
		if j.Problem == nil {
			w.t.Fatalf("%s: the job is %+v", kind, j)
		}
		return w.problem(*j.Problem)
	}
	var id int64
	w.must(w.store.WriteTx(w.t.Context(), func(q *gen.Queries) (err error) {
		id, err = problem.Open(w.t.Context(), q, 0, problem.New{Kind: kind, Tape: "T001", Drive: simulator.Serial, Message: "It went wrong.", Facts: struct{}{}}, time.Now())
		return err
	}))
	return w.problem(id)
}

// The problem of a tape without an end of data has its numbers, and every other one has null there.
func TestNumbersOfATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		if p := w.open(problem.DriveDirty); p.NoEnd != nil {
			t.Errorf("another problem has %+v", p.NoEnd)
		}
		found := time.Date(2026, 12, 18, 20, 15, 0, 0, time.UTC)
		p := w.open(problem.TapeNoEnd)
		if p.NoEnd == nil || p.NoEnd.Counted || p.Job != nil || p.Check != nil {
			t.Fatalf("the new problem is %+v with %+v", p, p.NoEnd)
		}
		w.must(w.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return problem.Update(t.Context(), q, p.ID, problem.New{Kind: problem.TapeNoEnd, Tape: "T001", Message: "M", Facts: problem.NoEndFacts{
				FoundAt: found, Counted: true, Files: 10, Bytes: 100, OnNASFiles: 5, OnNASBytes: 50, OnTapesFiles: 3, OnTapesBytes: 30, OnlyFiles: 2, OnlyBytes: 20,
				NotSeenFiles: 1, NotSeenBytes: 10, Unknown: true,
			}})
		}))
		if got, want := *w.problem(p.ID).NoEnd, (NoEndFacts{found, true, 10, 100, 5, 50, 3, 30, 2, 20, 1, 10, true}); got != want {
			t.Errorf("the numbers are %+v, want %+v", got, want)
		}
	})
}

// The question about the only copy has its numbers, and every other problem has null there. The tape that is full and
// lacks files has no second answer.
func TestNumbersOfTheOnlyCopy(t *testing.T) {
	t.Parallel()
	var next problem.OnlyCopyFacts
	kind := problem.OnlyCopy
	asks := &jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
		if run.Wait != nil {
			return job.End(), nil
		}
		return job.Stop("M", 0).Opening(problem.New{Kind: kind, Tape: "T001", Message: "M", Facts: next}), nil
	}}
	withWorkshop(t, map[string]*jobtest.Kind{"write": asks}, func(t *testing.T, w *workshop) {
		next = problem.OnlyCopyFacts{Files: 10, Bytes: 100, Unsure: 4, Unknown: true, Chain: true}
		p := w.open(kind)
		if want := (OnlyCopyFacts{10, 100, 4, true, true}); p.OnlyCopy == nil || *p.OnlyCopy != want || strings.Join(p.Actions, " ") != "continue use_blank_tape" {
			t.Errorf("the problem is %+v with %+v, want %+v", p, p.OnlyCopy, want)
		}
		w.job("POST", jobURL(*p.Job, "/cancel"), "")
		w.pass(time.Minute)
		next.Adds = true
		p = w.open(kind)
		url := fmt.Sprintf("%s/%d/resolve", problemsURL, p.ID)
		if got := strings.Join(p.Actions, " "); got != "continue" {
			t.Errorf("for a full tape, the actions are %q", got)
		}
		w.wantError(400, "bad_request", "POST", url, `{"action":"use_blank_tape"}`)
		w.readProblem("POST", url, `{"action":"continue"}`)
		w.pass(time.Minute)
		if other := w.open(problem.DriveDirty); other.OnlyCopy != nil {
			t.Errorf("another problem has %+v", other.OnlyCopy)
		}
	})
}

// Each kind takes exactly the actions that its card has, and every other one changes nothing.
func TestEveryKindTakesItsActionsOnly(t *testing.T) {
	t.Parallel()
	want := map[problem.Kind]string{ // the buttons of the screens, and docs/api.md
		problem.Erase: "erase", problem.PowerCut: "continue later", problem.Source: "retry finish_without", problem.WriteError: "use_blank_tape",
		problem.VerifyFailed: "use_blank_tape", problem.TapeUnreadable: "retry use_blank_tape", problem.TapeTooSmall: "use_blank_tape", problem.OnlyCopy: "continue use_blank_tape", problem.TapeCheck: "check_again", problem.TapeNoEnd: "", problem.DriveDirty: "", problem.DriveGone: "continue",
		problem.CommandFailed: "retry",
	}
	actions := []string{"erase", "continue", "retry", "finish_without", "use_blank_tape", "check_again", "later", "", "cancel", "Retry"}
	var answers []string
	var next problem.Kind
	kinds := map[string]*jobtest.Kind{"write": opener(&next, &answers)}
	withWorkshop(t, kinds, func(t *testing.T, w *workshop) {
		if len(problem.Kinds()) != len(want) {
			t.Fatalf("the kinds are %v", problem.Kinds())
		}
		for _, kind := range problem.Kinds() {
			next = kind
			p := w.open(kind)
			if got := strings.Join(p.Actions, " "); got != want[kind] || p.Kind != app.ProblemKind(kind) || p.Message == "" {
				t.Errorf("%s takes %q, want %q: %+v", kind, got, want[kind], p)
			}
			for _, action := range actions {
				url, body := fmt.Sprintf("%s/%d/resolve", problemsURL, p.ID), fmt.Sprintf(`{"action":%q}`, action)
				if !slices.Contains(p.Actions, action) {
					if kind == problem.DriveDirty || kind == problem.TapeNoEnd {
						w.wantError(409, "conflict", "POST", url, body)
					} else if details := w.wantError(400, "bad_request", "POST", url, body); details["field"] != "action" {
						t.Errorf("%s: %s is refused with %v", kind, action, details)
					}
					if same := w.problem(p.ID); same.ResolvedAt != nil || len(same.Actions) != len(p.Actions) {
						t.Errorf("%s: after the refused %s, the problem is %+v", kind, action, same)
					}
				}
			}
			// cancel ends the job, and with it the problem.
			cancel := func() {
				w.job("POST", jobURL(*p.Job, "/cancel"), "")
				w.pass(time.Minute)
				for _, action := range p.Actions {
					body := fmt.Sprintf(`{"action":%q,"confirm":"ERASE"}`, action)
					w.wantError(409, "conflict", "POST", fmt.Sprintf("%s/%d/resolve", problemsURL, p.ID), body)
				}
			}
			holds := kind.Effect() == problem.Waits || kind.Effect() == problem.WaitsThenStops
			if holds {
				cancel() // the drive is needed for the next one
			}
			for _, action := range p.Actions {
				if action == problem.ActionErase || action == problem.CheckAgain {
					continue // these have tests of their own
				}
				one, before := w.open(kind), len(answers)
				url, body := fmt.Sprintf("%s/%d/resolve", problemsURL, one.ID), fmt.Sprintf(`{"action":%q}`, action)
				if answered := w.readProblem("POST", url, body); answered.ResolvedAt == nil || answered.Action != action || len(answered.Actions) > 0 {
					t.Errorf("%s: the answered problem is %+v", kind, answered)
				}
				w.wantError(409, "conflict", "POST", url, body)
				w.pass(time.Minute)
				w.wantError(409, "conflict", "POST", url, body)
				state := w.job("GET", jobURL(*one.Job, ""), "").State
				if action == problem.Later {
					if state != job.Stopped || len(answers) != before {
						t.Errorf("%s: after %s, the job is %s and got %v", kind, action, state, answers[before:])
					}
				} else if state != job.Done || len(answers) != before+1 || answers[before] != action {
					t.Errorf("%s: after %s, the job is %s and got %v", kind, action, state, answers[before:])
				}
				// The first problem of this kind is as it was.
				if same := w.problem(p.ID); !holds && same.ResolvedAt != nil {
					t.Errorf("%s: the answer to problem %d has closed problem %d", kind, one.ID, p.ID)
				}
			}
			if p.Job != nil && !holds {
				cancel()
			}
		}

		// The list has the newest first, and goes on where it has stopped.
		open, _ := w.problems("?open=true")
		for _, p := range open {
			if p.ResolvedAt != nil || p.Job != nil {
				t.Errorf("an open problem is %+v", p)
			}
		}
		all, _ := w.problems("")
		first, next := w.problems("?limit=2")
		second, _ := w.problems("?limit=2&cursor=" + next)
		if len(open) != 3 || len(all) < 10 || len(first) != 2 || len(second) != 2 {
			t.Fatalf("%d of %d problems are open, and the pages have %d and %d", len(open), len(all), len(first), len(second))
		}
		for i, p := range append(first, second...) {
			if p.ID != all[i].ID || i > 0 && p.ID >= all[i-1].ID {
				t.Errorf("number %d of the pages is %d, want %d", i, p.ID, all[i].ID)
			}
		}
		w.wantError(400, "bad_request", "GET", problemsURL+"?open=yes", "")
		w.wantError(404, "not_found", "GET", problemsURL+"/999", "")
		w.wantError(404, "not_found", "POST", problemsURL+"/999/resolve", `{"action":"retry"}`)
	})
}

// The answer is a new job, which comes together with the end of the problem or not at all.
func TestCheckAgain(t *testing.T) {
	t.Parallel()
	refuse := false
	kind := &jobtest.Kind{OnDescribe: func(json.RawMessage) (job.Description, error) {
		if refuse {
			return job.Description{}, fault.New(fault.Conflict, "T001 is lost.")
		}
		return job.Description{Title: "Check", Access: job.ReadTape, Steps: []string{job.StepVerify}}, nil
	}}
	withWorkshop(t, map[string]*jobtest.Kind{checking.Name: kind}, func(t *testing.T, w *workshop) {
		p := w.open(problem.TapeCheck)
		url := fmt.Sprintf("%s/%d/resolve", problemsURL, p.ID)
		refuse = true
		w.wantError(409, "conflict", "POST", url, `{"action":"check_again"}`)
		if p = w.problem(p.ID); p.ResolvedAt != nil || p.Check == nil {
			t.Errorf("the problem is %+v", p)
		}
		refuse = false
		if p = w.readProblem("POST", url, `{"action":"check_again"}`); p.ResolvedAt == nil || p.Action != "check_again" {
			t.Errorf("the problem is %+v", p)
		}
		w.wantError(409, "conflict", "POST", url, `{"action":"check_again"}`)
		if ids, _ := w.jobs(""); len(ids) != 1 {
			t.Errorf("there are %d jobs, want one", len(ids))
		}
	})
}
