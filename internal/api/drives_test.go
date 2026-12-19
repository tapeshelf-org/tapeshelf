package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

func TestDrives(t *testing.T) {
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		w.insertBlank()
		w.must(w.sim.FailDrive(simulator.FaultAlert, int64(tape.AlertCleanNow)))
		time.Sleep(3 * time.Second)
		rec := w.call("GET", drivesURL, "")
		var list []Drive
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
			t.Fatalf("GET %s = %d %s", drivesURL, rec.Code, rec.Body)
		}
		d := w.drive()
		if !reflect.DeepEqual(list[0], d) {
			t.Errorf("the list has %+v, but the drive is %+v", list[0], d)
		}
		if d.ID != simulator.Serial || d.Generation != "lto5" || d.Role != "all" || d.Version != 1 || d.State != "needs_cleaning" || d.Job != nil || d.Loads != 1 ||
			len(d.TapeAlerts) != 1 || d.TapeAlerts[0] != "Clean Now" || d.Loaded == nil || *d.Loaded != (LoadedTape{Blank: true}) {
			t.Errorf("the drive is %+v with %+v", d, d.Loaded)
		}

		// While a job uses the drive, nobody can have it.
		id := w.job("POST", jobsURL, writeJob).ID
		if d = w.drive(); d.State != "busy" || d.Job == nil || *d.Job != id {
			t.Errorf("during the job, the drive is %s with the job %v", d.State, d.Job)
		}
		for _, action := range []string{"/eject", "/test"} {
			if details := w.wantError(409, "drive_busy", "POST", driveURL+action, ""); details["job"] != float64(id) {
				t.Errorf("%s: details = %v, want the job %d", action, details, id)
			}
		}
		w.job("POST", jobURL(id, "/cancel"), "")

		w.want(204, "", "POST", driveURL+"/eject", "")
		if d = w.drive(); d.Loaded != nil {
			t.Errorf("after eject, the drive has %+v", d.Loaded)
		}
		w.want(204, "", "POST", driveURL+"/eject", "") // there is no tape

		w.must(w.sim.FailDrive(simulator.FaultPowerOff, 0))
		time.Sleep(6 * time.Second)
		if d = w.drive(); d.State != "gone" {
			t.Errorf("without power, the drive is %s", d.State)
		}
		w.wantError(409, "no_drive", "POST", driveURL+"/eject", "")
		w.wantError(409, "no_drive", "POST", driveURL+"/test", "")
		w.wantError(409, "no_drive", "POST", jobsURL, `{"kind":"drive_test","drive":"SIMULATOR"}`)
	})
}

// The simulated drive needs a third of a second, in which the client can leave.
func TestEjectGoesOnWithoutTheClient(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.insertBlank()
		time.Sleep(3 * time.Second)
		ctx, leave := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			r := httptest.NewRequestWithContext(ctx, "POST", driveURL+"/eject", nil)
			accesstest.As(w.caller, w.api).ServeHTTP(httptest.NewRecorder(), r)
		}()
		time.Sleep(time.Millisecond)
		leave()
		// A second one is not needed, and changes nothing.
		w.wantError(409, "drive_busy", "POST", driveURL+"/eject", "")
		<-ended
		time.Sleep(3 * time.Second)
		if d := w.drive(); d.State != "idle" || d.Loaded != nil {
			t.Errorf("the drive is %s with %+v, want idle without a tape", d.State, d.Loaded)
		}
	})
}

func TestEjectWhenTheServerStops(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.insertBlank()
		time.Sleep(3 * time.Second)
		answer := make(chan *httptest.ResponseRecorder)
		go func() { answer <- w.call("POST", driveURL+"/eject", "", "Idempotency-Key", "k") }()
		time.Sleep(time.Millisecond)
		start := time.Now()
		w.stop()
		if rec := <-answer; rec.Code != http.StatusInternalServerError || time.Since(start) > 0 {
			t.Errorf("after %v, the answer is %d %s", time.Since(start), rec.Code, rec.Body)
		}
		time.Sleep(time.Second)
	})
}

func TestDateOfTheCleaning(t *testing.T) {
	at := time.Date(2026, 11, 7, 21, 30, 0, 0, time.FixedZone("", 3600))
	got, err := json.Marshal(toDrive(drives.Drive{CleanedAt: at}))
	if want := `"last_cleaned_at":"2026-11-07T20:30:00Z"`; err != nil || !strings.Contains(string(got), want) {
		t.Errorf("%s, %v, want %s", got, err, want)
	}
}

func TestNewDriveHasNoRole(t *testing.T) {
	got, err := json.Marshal(toDrive(drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU1"}, Version: 1, State: drives.StateNew, Alerts: []tape.Alert{20, 40}}))
	const want = `{"id":"HU1","vendor":"","model":"","generation":"","device":"","firmware":"","role":"","version":1,"state":"new","loaded":null,"job":null,` +
		`"tape_alerts":["Clean Now","TapeAlert 40"],"power_on_hours":0,"loads":0,"last_cleaned_at":null}`
	if err != nil || string(got) != want {
		t.Errorf("a new drive is\n%s, %v, want\n%s", got, err, want)
	}
	if err := newClient(t, app.Versions{}).spec.checkSchema("Drive", want); err != nil {
		t.Error(err)
	}
}

// TestDriveTest is the script of docs/api.md: it queues a test, watches it, pauses
// it and cancels it.
func TestDriveTest(t *testing.T) {
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		events := w.listen("")
		defer events.close()
		if e := events.next(); e.name != "stale" || e.id != "" || e.data != "{}" {
			t.Errorf("the stream begins with %+v", e)
		}
		id := w.job("POST", driveURL+"/test", "").ID
		watch := func(what string, reached func(Job) bool) Job {
			t.Helper()
			for {
				j := events.until("job.updated", "job.progress").job(t)
				if j.ID == id && reached(j) {
					return j
				}
				if j.State == "failed" || j.FinishedAt != nil {
					t.Fatalf("waiting for %s, but the job is %+v", what, j)
				}
			}
		}
		j := watch("the request for a tape", func(j Job) bool { return j.State == "waiting" })
		if j.Wait.Reason != "blank_tape" || j.Wait.Generation != "lto5" {
			t.Errorf("the job waits for %+v", j.Wait)
		}
		w.insertBlank()
		j = watch("progress", func(j Job) bool { return j.Progress != nil && j.Progress.DoneBytes > 0 })
		w.job("POST", jobURL(id, "/pause"), "")
		watch("the pause", func(j Job) bool { return j.State == "paused" })
		w.job("POST", jobURL(id, "/resume"), "")
		watch("the rest", func(j Job) bool { return j.State == "running" })
		w.job("POST", jobURL(id, "/cancel"), "")
		j = watch("the end", func(j Job) bool { return j.State == "cancelled" })
		if j.FinishedAt == nil {
			t.Errorf("at the end, the job is %+v", j)
		}
		jobtest.Settle()
	})
}
