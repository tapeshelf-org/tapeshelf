package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func TestDrives(t *testing.T) {
	t.Parallel()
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
		if d.ID != simulator.Serial || d.Generation != "lto5" || d.Role != "all" || d.Version != 1 || d.State != "needs_cleaning" || d.Job != nil || *d.Loads != 1 ||
			len(d.TapeAlerts) != 1 || d.TapeAlerts[0] != "Clean Now" || d.Loaded == nil || d.Loaded.Stay == "" || *d.Loaded != (LoadedTape{Blank: true, Stay: d.Loaded.Stay}) {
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

		// Somebody has inserted another tape since the script has looked.
		seen := d.Loaded.Stay
		w.want(204, "", "POST", driveURL+"/eject", "")
		w.must(w.sim.TakeOut())
		w.insertBlank()
		time.Sleep(3 * time.Second)
		w.wantError(409, "conflict", "POST", driveURL+"/eject", `{"stay":"`+seen+`"}`)
		if d = w.drive(); d.Loaded == nil || d.Loaded.Stay == seen {
			t.Fatalf("after eject for another tape, the drive has %+v", d.Loaded)
		}
		w.want(204, "", "POST", driveURL+"/eject", `{"stay":"`+d.Loaded.Stay+`"}`)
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
// TestTapesThatComeOut has the setting for tapes that no job needs, and the way to keep one.
func TestTapesThatComeOut(t *testing.T) {
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		w.must(w.setup.End(t.Context()))
		change := func(minutes int) {
			t.Helper()
			s, err := w.settings.Get(t.Context())
			w.must(err)
			body := fmt.Sprintf(`{"version":%d,"drives":{"eject_after_minutes":%d}}`, s.Version, minutes)
			if rec := w.call("PATCH", settingsURL, body); rec.Code != http.StatusOK {
				t.Fatalf("PATCH %s = %d %s", body, rec.Code, rec.Body)
			}
			jobtest.Settle()
		}
		w.insertBlank()
		time.Sleep(25 * time.Hour)
		d := w.drive()
		if d.Loaded == nil || d.Loaded.EjectsAt != nil {
			t.Fatalf("without the setting, the drive has %+v", d.Loaded)
		}
		w.wantError(409, "conflict", "POST", driveURL+"/keep", "")

		change(30)
		due := time.Now().Add(30 * time.Minute)
		if d = w.drive(); d.Loaded.EjectsAt == nil || d.Loaded.EjectsAt.Sub(due).Abs() > 5*time.Second || d.Loaded.EjectsAt.Location() != time.UTC {
			t.Errorf("the tape comes out at %v, want %v", d.Loaded.EjectsAt, due)
		}
		w.wantError(409, "conflict", "POST", driveURL+"/keep", `{"stay":"another"}`)
		w.want(204, "", "POST", driveURL+"/keep", `{"stay":"`+d.Loaded.Stay+`"}`)
		time.Sleep(time.Hour)
		if d = w.drive(); d.Loaded == nil || d.Loaded.EjectsAt != nil || !d.Loaded.Kept || d.Loaded.Stuck {
			t.Fatalf("after keep, the drive has %+v", d.Loaded)
		}

		// Switching it off forgets that.
		change(0)
		change(30)
		time.Sleep(time.Hour)
		if d = w.drive(); d.Loaded != nil {
			t.Errorf("after its time, the tape is still in the drive: %+v", d.Loaded)
		}
	})
}

func TestEjectGoesOnWithoutTheClient(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	at := time.Date(2026, 11, 7, 21, 30, 0, 0, time.FixedZone("", 3600))
	got, err := json.Marshal(toDrive(drives.Drive{CleanedAt: at}, app.DriveHistory{}))
	if want := `"last_cleaned_at":"2026-11-07T20:30:00Z"`; err != nil || !strings.Contains(string(got), want) {
		t.Errorf("%s, %v, want %s", got, err, want)
	}
}

// TestDriveThatCannotBeUsed is an LTO-4 drive. Everything says the same about it.
func TestDriveThatCannotBeUsed(t *testing.T) {
	t.Parallel()
	withDrive(t, 4, func(t *testing.T, w *workshop) {
		const refusal = "This is an LTO-4 drive. tapeshelf keeps everything in LTFS, which needs LTO-5 or newer."
		var list []Drive
		w.must(json.Unmarshal(w.call("GET", drivesURL, "").Body.Bytes(), &list))
		if len(list) != 1 || list[0].State != "unusable" || list[0].Refusal != refusal || list[0].ID != simulator.Serial || list[0].Generation != "lto4" || list[0].Role != "" || list[0].AddedAt != nil || list[0].Reads != nil {
			t.Errorf("the list has %+v", list)
		}
		if d := w.drive(); d.Refusal != refusal {
			t.Errorf("the drive is %+v", d)
		}
		for _, action := range []string{"/eject", "/test", "/clean"} {
			w.wantError(404, "not_found", "POST", driveURL+action, "")
		}
	})
}

func TestCalibration(t *testing.T) {
	t.Parallel()
	withDrive(t, 9, func(t *testing.T, w *workshop) {
		w.must(w.sim.AddTape(simulator.TapeBlank, 9, false))
		w.must(w.sim.Insert(w.sim.State().Tapes[0].ID))
		time.Sleep(10 * time.Second) // ten minutes of a real drive
		d := w.drive()
		if d.CalibratingSince == nil || time.Since(*d.CalibratingSince) > 10*time.Second || d.State != "busy" || d.Loaded != nil {
			t.Errorf("a new tape is in the drive, which is %+v", d)
		}
		w.wantError(409, "drive_busy", "POST", driveURL+"/eject", "")
		w.waiting(1, "films", "archive", 1300)
		if rec := w.call("POST", completeURL, startFirst); rec.Code != 409 || !strings.Contains(rec.Body.String(), "No blank tape is ready. The drive is calibrating a new LTO-9 tape.") {
			t.Errorf("starting the first tape is answered with %d %s", rec.Code, rec.Body)
		}
		id := w.job("POST", driveURL+"/test", "").ID // it waits for the drive, and then does its work
		time.Sleep(10 * time.Second)
		if j := w.job("GET", jobURL(id, ""), ""); j.State.Finished() {
			t.Errorf("the test of the drive is %s while the tape is calibrated", j.State)
		}
		time.Sleep(10 * time.Minute)
		if j := w.job("GET", jobURL(id, ""), ""); j.State != job.Done {
			t.Errorf("the test of the drive is %s", j.State)
		}
		if d = w.drive(); d.CalibratingSince != nil || d.Loads == nil || *d.Loads == 0 {
			t.Errorf("afterwards, the drive is %+v", d)
		}

		w.want(204, "", "POST", driveURL+"/eject", "")
		w.must(w.sim.TakeOut())
		w.must(w.sim.AddTape(simulator.TapeBlank, 7, false))
		w.must(w.sim.Insert(w.sim.State().Tapes[1].ID))
		time.Sleep(6 * time.Second)
		if d = w.drive(); d.Loaded == nil || d.Loaded.Refusal != "This is an LTO-7 tape, which the LTO-9 drive cannot use. It writes LTO-8 and LTO-9 tapes." {
			t.Errorf("with an LTO-7 tape, the drive has %+v", d.Loaded)
		}
	})
}

func TestDriveInJSON(t *testing.T) {
	t.Parallel()
	added := time.Date(2026, 12, 18, 21, 0, 0, 0, time.FixedZone("", 3600))
	for _, tt := range []struct {
		drive   drives.Drive
		history app.DriveHistory
		want    string
	}{
		{ // a new one that has not answered yet
			drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU1"}, Version: 1, State: drives.StateNew, AddedAt: added}, app.DriveHistory{},
			`{"id":"HU1","vendor":"","model":"","generation":"","device":"","computer":"","firmware":"","role":"","version":1,"dismissed":false,"state":"new","loaded":null,"job":null,` +
				`"cleaning":false,"tape_alerts":null,"power_on_hours":null,"loads":null,"temperature":null,"last_cleaned_at":null,"added_at":"2026-12-18T20:00:00Z","tapes_written":0,"reads":null,"check":null,"calibrating_since":null,"switched_off_at":null,"refusal":""}`,
		},
		{
			drives.Drive{
				DriveInfo: tape.DriveInfo{Serial: "HU1", Generation: 7}, Version: 1, Role: drives.RoleAll, State: drives.StateBusy, Cleaning: true, AddedAt: added,
				Alerts: []tape.Alert{20, 40}, AlertsKnown: true, PowerOnHours: new(0), Loads: new(7), Temperature: &tape.Temperature{Celsius: 49, ReadAt: added},
			},
			app.DriveHistory{History: drives.History{TapesWritten: 3, Reads: &drives.Reads{Since: added, Uses: 4, Corrected: new(int64(12)), Failed: 1}}},
			`{"id":"HU1","vendor":"","model":"","generation":"lto7","device":"","computer":"","firmware":"","role":"all","version":1,"dismissed":false,"state":"busy","loaded":null,"job":null,` +
				`"cleaning":true,"tape_alerts":["Clean Now","TapeAlert 40"],"power_on_hours":0,"loads":7,"temperature":{"celsius":49,"limit_celsius":null,"read_at":"2026-12-18T20:00:00Z"},"last_cleaned_at":null,"added_at":"2026-12-18T20:00:00Z","tapes_written":3,` +
				`"reads":{"counted_since":"2026-12-18T20:00:00Z","uses":4,"corrected":12,"failed":1},"check":null,"calibrating_since":null,"switched_off_at":null,"refusal":""}`,
		},
		{
			drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU1"}, Version: 1, State: drives.StateIdle, AddedAt: added, Temperature: &tape.Temperature{Celsius: 41, Limit: new(60), ReadAt: added}}, app.DriveHistory{},
			`{"id":"HU1","vendor":"","model":"","generation":"","device":"","computer":"","firmware":"","role":"","version":1,"dismissed":false,"state":"idle","loaded":null,"job":null,` +
				`"cleaning":false,"tape_alerts":null,"power_on_hours":null,"loads":null,"temperature":{"celsius":41,"limit_celsius":60,"read_at":"2026-12-18T20:00:00Z"},"last_cleaned_at":null,"added_at":"2026-12-18T20:00:00Z","tapes_written":0,"reads":null,"check":null,"calibrating_since":null,"switched_off_at":null,"refusal":""}`,
		},
	} {
		if got, err := json.Marshal(toDrive(tt.drive, tt.history)); err != nil || string(got) != tt.want {
			t.Errorf("%v\n%s, want\n%s", err, got, tt.want)
		}
		if err := newClient(t, app.Versions{}).spec.checkSchema("Drive", tt.want); err != nil {
			t.Error(err)
		}
	}
}

// TestDriveTest is the script of docs/api.md: it queues a test, watches it, pauses
// it and cancels it.
func TestDriveTest(t *testing.T) {
	t.Parallel()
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

// TestAnotherDrive is about a drive that breaks, and a newer one that only reads its tapes.
func TestAnotherDrive(t *testing.T) {
	t.Parallel()
	kinds := map[string]*jobtest.Kind{"write": {OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
		for ctx.Err() == nil {
			if _, err := run.Drive().Status(ctx); err != nil {
				return job.Outcome{}, err
			}
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
		}
		return job.Outcome{}, ctx.Err()
	}}}
	withWorkshop(t, kinds, func(t *testing.T, w *workshop) {
		const adopt, replace = drivesURL + "/NEW/adopt", `{"mode":"replace"}`
		w.call("POST", "/api/v1/collections", `{"name":"PS5","kind":"archive"}`)
		w.addTape(101, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		w.must(w.library.SetBlankTapes(t.Context(), 3))
		w.wantError(404, "not_found", "POST", adopt, replace)

		shelf, err := fake.Open(t.TempDir())
		w.must(err)
		newer, err := shelf.AddDrive(fake.DriveOptions{Serial: "NEW", Generation: 7})
		w.must(err)
		w.plugged.Store(newer)
		w.pass(6 * time.Second)
		states := func() (text string) {
			t.Helper()
			var list []Drive
			w.must(json.Unmarshal(w.call("GET", drivesURL, "").Body.Bytes(), &list))
			for _, d := range list {
				text += fmt.Sprintf("%s %s %s, ", d.ID, d.State, d.Role)
			}
			return text
		}
		if got := states(); got != "SIMULATOR idle all, NEW new , " && got != "NEW new , SIMULATOR idle all, " {
			t.Errorf("a drive was connected: %s", got)
		}

		id := w.job("POST", jobsURL, writeJob).ID
		if details := w.wantError(409, "drive_busy", "POST", adopt, replace); details["job"] != float64(id) {
			t.Errorf("job %d is in the way, but the details are %v", id, details)
		}
		w.wantError(409, "drive_busy", "POST", adopt+"?dry_run=true", replace)
		w.must(w.sim.FailDrive(simulator.FaultPowerOff, 0))
		w.pass(time.Minute)
		plan := `{"replaces":["SIMULATOR"],"roles":[{"drive":"NEW","role":"all"}],"writes":[],"only_reads":["T001"],"cannot_read":[],"closes":["T001"],"count_blank_tapes":true}`
		w.want(200, plan, "POST", adopt+"?dry_run=true", replace)
		if details := w.wantError(400, "bad_request", "POST", adopt, `{"mode":"replace","x":1}`); details["field"] != "x" {
			t.Errorf("the details are %v", details)
		}
		if rec, _ := w.send("POST", adopt, `{"mode":"swap"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "replace or add") {
			t.Errorf("an unknown mode: %d %s", rec.Code, rec.Body)
		}

		for range 2 { // the second time changes nothing
			var d Drive
			if rec := w.call("POST", adopt, replace); rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.ID != "NEW" || d.Role != "all" || d.Version != 2 {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
			w.pass(time.Minute)
		}
		if j := w.job("GET", jobURL(id, ""), ""); j.State != "running" || j.Drive != "NEW" {
			t.Errorf("the job is %+v", j)
		}
		if got := w.call("GET", tapesURL+"/T001", "").Body.String(); !strings.Contains(got, `"state":"full"`) && !strings.Contains(got, `"full":true`) {
			t.Errorf("T001 is open: %s", got)
		}
		if blank, err := w.library.BlankTapes(t.Context()); err != nil || blank.Count != nil {
			t.Errorf("the blank tapes of the old drive count still: %+v, %v", blank, err)
		}

		// The old one is repaired. It gets jobs only after somebody has chosen it again.
		w.must(w.sim.FailDrive(simulator.FaultPowerOn, 0))
		w.pass(time.Minute)
		if got := states(); !strings.Contains(got, "SIMULATOR new ,") {
			t.Errorf("the old drive is back: %s", got)
		}
		w.wantError(409, "conflict", "POST", driveURL+"/test", "")
		w.job("POST", jobURL(id, "/cancel"), "")
		w.pass(time.Minute)
		w.want(200, `{"replaces":["NEW"],"roles":[{"drive":"SIMULATOR","role":"all"}],"writes":["T001"],"only_reads":[],"cannot_read":[],"closes":[],"count_blank_tapes":false}`, "POST", driveURL+"/adopt?dry_run=true", replace)

		// Or both work: the older one finishes what it can.
		w.want(200, `{"replaces":[],"roles":[{"drive":"SIMULATOR","role":"finish_volumes"}],"writes":["T001"],"only_reads":[],"cannot_read":[],"closes":[],"count_blank_tapes":false}`,
			"POST", driveURL+"/adopt?dry_run=true", `{"mode":"add"}`)
		drive := func(method, url, body string) (d Drive) {
			t.Helper()
			w.must(json.Unmarshal(w.call(method, url, body).Body.Bytes(), &d))
			return d
		}
		if d := drive("POST", driveURL+"/dismiss", ""); !d.Dismissed || d.Role != "" {
			t.Errorf("a drive that nobody wants to be asked about: %+v", d)
		}
		d := drive("POST", driveURL+"/adopt", `{"mode":"add"}`)
		if d.Role != "finish_volumes" || d.Dismissed {
			t.Errorf("the drive next to the new one: %+v", d)
		}
		if got := states(); !strings.Contains(got, "NEW idle all,") || !strings.Contains(got, "SIMULATOR idle finish_volumes,") {
			t.Errorf("both drives: %s", got)
		}
		w.wantError(409, "conflict", "POST", driveURL+"/dismiss", "")
		w.wantError(409, "conflict", "PATCH", driveURL, fmt.Sprintf(`{"version":%d,"role":"all"}`, d.Version-1))
		if details := w.wantError(400, "bad_request", "PATCH", driveURL, fmt.Sprintf(`{"version":%d,"role":"any"}`, d.Version)); details["field"] != "role" {
			t.Errorf("the details are %v", details)
		}
		if next := drive("PATCH", driveURL, fmt.Sprintf(`{"version":%d,"role":"read_only"}`, d.Version)); next.Role != "read_only" || next.Version != d.Version+1 {
			t.Errorf("the drive with another role: %+v", next)
		}

		// Can the new one read what the old one has written?
		old := w.addTape(102, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u2"})
		w.must(w.library.Change(t.Context(), func(tx *library.Tx) error {
			return tx.Written(old, tape.Usage{Capacity: 1_000_000, Free: 500_000})
		}))
		const check = drivesURL + "/NEW/check"
		w.wantError(404, "not_found", "POST", check, `{"tapes":["T009"]}`)
		if got := drive("GET", drivesURL+"/NEW", ""); got.Check != nil {
			t.Errorf("nobody has asked for a check: %+v", got.Check)
		}
		j := w.job("POST", check, "")
		w.pass(time.Minute)
		got := drive("GET", drivesURL+"/NEW", "").Check
		if got == nil || got.Job == nil || *got.Job != j.ID || got.Next != old || len(got.Checked) != 0 || !slices.Equal(got.Left, []string{old}) || got.FilesPerTape != 20 {
			t.Errorf("the job waits for %s: %+v", old, got)
		}
		if details := w.wantError(409, "conflict", "POST", check, fmt.Sprintf(`{"tapes":[%q]}`, old)); details["job"] != float64(j.ID) {
			t.Errorf("the details are %v", details)
		}
	})
}
