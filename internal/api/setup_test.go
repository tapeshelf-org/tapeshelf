package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const (
	setupURL    = "/api/v1/setup"
	completeURL = setupURL + "/complete"
	startFirst  = `{"start_first_tape":true}`
	skipFirst   = `{"start_first_tape":false}`
)

// wantSetup compares the state of the setup.
func (w *workshop) wantSetup(when, want string) {
	w.t.Helper()
	if got := w.call("GET", setupURL, "").Body.String(); got != want {
		w.t.Errorf("%s: the setup is %s, want %s", when, got, want)
	}
}

func inStep(step setup.Step) string {
	return fmt.Sprintf(`{"step":%q,"done":false,"checklist":null}`, step)
}

// started returns the job of an answer of POST /setup/complete, or nil.
func (w *workshop) started(body string) *Job {
	w.t.Helper()
	rec := w.call("POST", completeURL, body)
	var answer struct{ Job *Job }
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("POST %s %s = %d %s", completeURL, body, rec.Code, rec.Body)
	}
	jobtest.Settle()
	return answer.Job
}

// Each step follows from what the user has done, and nothing that happens by itself goes on.
// Without a tape, the setup ends all the same.
func TestTheStepsOfTheSetup(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		w.wantSetup("with a drive that was found", inStep(setup.StepDrive))
		id := w.job("POST", driveURL+"/test", "").ID
		w.wantSetup("with a test of the drive", inStep(setup.StepStorage))
		w.job("POST", jobURL(id, "/cancel"), "")
		w.wantSetup("with a test that was cancelled", inStep(setup.StepStorage))
		w.call("PUT", "/api/v1/storage/exclusions", `{"paths":["`+w.storage+`/games"]}`)
		w.wantSetup("with a folder that is left out", inStep(setup.StepData))
		w.waiting(1, "films", "archive", 1300, 1300)
		w.waiting(2, "photos", "photos", 1300)
		w.wantSetup("with collections", inStep(setup.StepPlan))
		version := w.plan("GET", planURL, "").Version
		w.plan("PUT", planURL, `{"version":"`+version+`","order":["films","photos"],"later":[]}`)
		w.wantSetup("with an order", inStep(setup.StepFirstTape))
		w.plan("POST", planURL+"/reset", "")
		w.wantSetup("without it", inStep(setup.StepPlan))
		w.call("PUT", blankURL, `{"count":2}`)
		w.wantSetup("with blank tapes", inStep(setup.StepFirstTape))

		w.wantError(400, "bad_request", "POST", completeURL, `{}`)
		w.wantError(400, "bad_request", "POST", completeURL, `{"start_first_tape":false,"collection":"films"}`)
		caller := w.caller
		w.caller = withScope(access.Manage)
		w.wantError(403, "forbidden_scope", "POST", completeURL, skipFirst)
		w.caller = caller
		w.wantSetup("after what was refused", inStep(setup.StepFirstTape))

		const day = `{"step":null,"done":true,"checklist":{"hidden":%t,"items":[{"id":"notifications","done":%t},{"id":"labels","done":false},{"id":"blank_tapes","done":%t}]}}`
		for range 2 {
			if j := w.started(skipFirst); j != nil {
				t.Errorf("without a tape, there is the job %+v", j)
			}
			w.wantSetup("after the end", fmt.Sprintf(day, false, false, false))
		}
		if ids, _ := w.jobs("?state=queued,waiting,running"); len(ids) != 0 {
			t.Errorf("after the end without a tape, the jobs are %v", ids)
		}
		// Nothing ticks an item but what has happened.
		w.call("PUT", blankURL, `{"count":4}`)
		w.must(w.setup.SetTested(t.Context(), notify.Email))
		w.wantSetup("with enough tapes and a message", fmt.Sprintf(day, false, true, true))
		w.want(204, "", "POST", setupURL+"/checklist/hide", "")
		w.wantSetup("closed", fmt.Sprintf(day, true, true, true))
		w.want(204, "", "DELETE", "/api/v1/collections/films", "")
		w.want(204, "", "DELETE", "/api/v1/collections/photos", "")
		w.wantSetup("without a plan", `{"step":null,"done":true,"checklist":{"hidden":true,"items":[{"id":"notifications","done":true}]}}`)
	})
}

// The setup ends together with the job for the first tape, which is for the first collection
// of the plan, however often somebody clicks.
func TestTheSetupEndsWithTheFirstTape(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "films", "archive", 1300, 1300)
		w.waiting(2, "photos", "photos", 1300)
		refused := func(when, code, message, body string) {
			t.Helper()
			rec := w.call("POST", completeURL, body)
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) || !strings.Contains(rec.Body.String(), message) {
				t.Errorf("%s: %d %s, want %s with %q", when, rec.Code, rec.Body, code, message)
			}
			w.wantSetup(when, inStep(setup.StepPlan))
			if ids, _ := w.jobs(""); len(ids) != 0 {
				t.Errorf("%s: the jobs are %v", when, ids)
			}
		}
		refused("without a tape", "conflict", "No blank tape is ready", startFirst)
		w.must(w.sim.AddTape(simulator.TapeVolume, 5, true))
		w.must(w.sim.Insert(w.sim.State().Tapes[0].ID))
		w.pass(time.Minute)
		refused("with a write-protected tape of somebody else", "conflict", "is not blank", startFirst)
		w.want(204, "", "POST", driveURL+"/eject", "")
		w.must(w.sim.TakeOut())
		w.insertBlank()
		w.pass(time.Minute)
		refused("for another collection", "conflict", "The plan was changed", `{"start_first_tape":true,"collection":"films"}`)

		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		const start = `{"start_first_tape":true,"collection":"photos"}`
		var both sync.WaitGroup
		answers := make(chan string, 2)
		for range cap(answers) {
			both.Go(func() {
				rec := w.call("POST", completeURL, start)
				answers <- fmt.Sprint(rec.Code, rec.Body.String()[:strings.Index(rec.Body.String(), `"title"`)])
			})
		}
		both.Wait()
		if a, b := <-answers, <-answers; a != b || !strings.HasPrefix(a, `200{"job":{"id":1,`) {
			t.Errorf("two clicks give\n%s\n%s", a, b)
		}
		ids, _ := w.jobs("")
		if len(ids) != 1 {
			t.Fatalf("after two clicks, the jobs are %v", ids)
		}
		if j := w.started(start); j == nil || j.ID != ids[0] || j.Collection != "photos" || fmt.Sprint(j.Tapes) != "[T001]" || j.Automatic {
			t.Errorf("a third click gives %+v", j)
		}
		if j := w.started(startFirst); j == nil || j.ID != ids[0] {
			t.Errorf("without the collection: %+v", j)
		}
		w.wantError(409, "conflict", "POST", completeURL, `{"start_first_tape":true,"collection":"films"}`)
		if s := w.call("GET", setupURL, "").Body.String(); !strings.Contains(s, `"done":true`) {
			t.Errorf("with the job, the setup is %s", s)
		}
		for {
			e := stream.next()
			if e.name == "end" {
				t.Fatal("there was no event for the end of the setup")
			}
			if e.name == "setup.updated" && strings.Contains(e.data, `"done":true`) {
				break
			}
		}
	})
}

// With a tape that has data, the job begins and asks. Nothing on the tape changes before the answer, and
// a tape on which the library counts starts nothing.
func TestTheFirstTapeHasData(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "docs", "snapshot", 300, 400)
		w.insert(simulator.TapeVolume)
		before := w.sim.State().Tapes[0]
		j := w.started(startFirst)
		if j == nil || j.Collection != "docs" || fmt.Sprint(j.Tapes) != "[T001]" {
			t.Fatalf("the first tape gives %+v", j)
		}
		if s := w.call("GET", setupURL, "").Body.String(); !strings.Contains(s, `"done":true`) {
			t.Errorf("with the job, the setup is %s", s)
		}
		w.pass(10 * time.Minute)
		if after := w.sim.State().Tapes[0]; !reflect.DeepEqual(after, before) {
			t.Errorf("without an answer, the tape was %+v and is %+v", before, after)
		}
	})
}

// After the end without a tape, nothing begins by itself, and the first tape can still be
// started by hand. That also works with a collection that has little.
func TestTheFirstTapeAfterTheSetup(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "films", "archive", 10)
		w.wantError(409, "setup_incomplete", "POST", "/api/v1/collections/films/archive", `{"force":true}`)
		w.started(skipFirst)
		w.insertBlank()
		w.pass(time.Minute)
		if ids, _ := w.jobs(""); len(ids) != 0 {
			t.Errorf("a blank tape gives the jobs %v", ids)
		}
		j := w.started(startFirst)
		if j == nil || j.Collection != "films" {
			t.Fatalf("the first tape gives %+v", j)
		}
		w.pass(10 * time.Minute) // the folder is empty, so the job stops before it formats the tape
		w.job("POST", jobURL(j.ID, "/cancel"), "")
		if again := w.started(startFirst); again == nil || again.ID == j.ID || again.Tapes[0] != "T001" {
			t.Errorf("after a job that has written nothing: %+v", again)
		} else {
			w.pass(10 * time.Minute)
			w.job("POST", jobURL(again.ID, "/cancel"), "")
		}
		w.addTape(9, library.Target{Collection: "films", Copy: 1}, tape.VolumeInfo{UUID: "u"})
		w.wantError(409, "conflict", "POST", completeURL, startFirst)
		if j := w.started(skipFirst); j != nil {
			t.Errorf("the end gives %+v", j)
		}
	})
}

// The first tape can be the first snapshot of a collection.
func TestTheFirstTapeIsASnapshot(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		w.waiting(1, "docs", "snapshot", 300, 400)
		w.insertBlank()
		w.pass(time.Minute)
		j := w.started(startFirst)
		if j == nil || j.Kind != archiving.SnapshotName || j.Collection != "docs" || j.Title != "docs: snapshot → Vol. 1" || fmt.Sprint(j.Tapes) != "[T001]" {
			t.Fatalf("the first tape gives %+v", j)
		}
		if again := w.started(startFirst); again == nil || again.ID != j.ID {
			t.Errorf("a second click gives %+v", again)
		}
		w.pass(time.Minute) // the folder is empty, so the job waits for it
		w.job("POST", jobURL(j.ID, "/cancel"), "")
		// A script starts one like every other job.
		w.wantError(400, "bad_request", "POST", jobsURL, `{"kind":"snapshot","collection":"docs","force":true}`)
		w.pass(time.Minute)
		if again := w.job("POST", jobsURL, `{"kind":"snapshot","collection":"docs"}`); again.ID == j.ID || again.Steps[0].Name != "prepare" {
			t.Errorf("POST /jobs gives %+v", again)
		}
	})
}

// Only a blank tape in a drive is enough, and the message says what else is in the way.
func TestNothingToStart(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		check := func(when, code, message string) {
			t.Helper()
			rec := w.call("POST", completeURL, startFirst)
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) || !strings.Contains(rec.Body.String(), message) {
				t.Errorf("%s: %d %s, want %s with %q", when, rec.Code, rec.Body, code, message)
			}
		}
		w.insertBlank()
		w.pass(time.Minute)
		check("without a collection", "conflict", "Nothing is planned")
		w.waiting(1, "docs", "snapshot", 900, 900)
		check("with a snapshot that is larger than a tape", "conflict", "no tape has room for")
		version := w.plan("GET", planURL, "").Version
		w.plan("PUT", planURL, `{"version":"`+version+`","order":[],"later":["docs"]}`)
		check("with everything for later", "conflict", "Nothing is planned")
		w.waiting(2, "films", "archive", 1300)
		id := w.job("POST", driveURL+"/test", "").ID
		check("during the test of the drive", "conflict", fmt.Sprintf("Job %d is using the drive", id))
		w.wantSetup("after all that", inStep(setup.StepFirstTape))
		if j := w.started(skipFirst); j != nil {
			t.Errorf("the end gives %+v", j)
		}
	})
}

// Whoever adds an endpoint that changes something decides in duringSetup whether the setup
// needs it. Reading is always possible. The codes before that stay the same, so nobody without
// the scope learns anything.
func TestWhatWorksDuringTheSetup(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		refused := map[string]bool{}
		for _, rt := range w.api.routes {
			method, path, _ := strings.Cut(rt.on, " ")
			if method == http.MethodGet || rt.stream != nil {
				continue
			}
			url := strings.NewReplacer("{id}", "1", "{fid}", "1", "{kind}", "case").Replace(path)
			if rt.on == "POST "+completeURL || rt.on == "POST "+recoveryURL+"/read-tape" {
				continue // the second one has no body, and adds a job
			}
			// The body is wrong on purpose, so nothing happens if the request gets through.
			rec, _ := w.send(method, url, `{"no_such_field":1}`)
			if strings.Contains(rec.Body.String(), `"setup_incomplete"`) {
				refused[rt.on] = true
				if !strings.Contains(rec.Body.String(), `"details":{"step":"drive"}`) || rec.Code != http.StatusConflict {
					t.Errorf("%s: %d %s", rt.on, rec.Code, rec.Body)
				}
			}
		}
		for _, on := range []string{
			"POST /api/v1/collections/{id}/archive", "PATCH /api/v1/tapes/{id}", "POST /api/v1/tapes/{id}/lost", "POST /api/v1/trips/{id}/pack", "POST /api/v1/trips/{id}/arrive",
		} {
			if !refused[on] {
				t.Errorf("%s works before the setup has ended", on)
			}
		}
		for _, on := range []string{
			"POST /api/v1/drives/{id}/test", "POST /api/v1/problems/{id}/resolve", "PATCH /api/v1/settings", "POST /api/v1/tokens", "PUT /api/v1/plan",
		} {
			if refused[on] {
				t.Errorf("%s does not work before the setup has ended", on)
			}
		}
		w.waiting(1, "films", "archive", 1300)
		w.wantError(409, "setup_incomplete", "POST", jobsURL, `{"kind":"`+archiving.Name+`","collection":"films"}`)
		if ids, _ := w.jobs(""); slices.Contains(ids, 1) {
			t.Errorf("the jobs are %v", ids)
		}
		caller := w.caller
		w.caller = withScope(access.Read)
		w.wantError(403, "forbidden_scope", "POST", "/api/v1/collections/films/archive", "")
		w.caller = caller
	})
}
