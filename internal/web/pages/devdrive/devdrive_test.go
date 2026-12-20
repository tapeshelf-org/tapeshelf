package devdrive

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// sampleDrive is a drive as the application shows it.
func sampleDrive() *drives.Drive {
	info := tape.DriveInfo{Serial: simulator.Serial, Vendor: "HP", Model: "Ultrium 5-SCSI", Device: "fake:SIMULATOR", Generation: 5, Simulated: true}
	return &drives.Drive{
		DriveInfo: info, Role: drives.RoleAll, State: drives.StateNeedsCleaning, PowerOnHours: new(2046), Loads: new(1), AlertsKnown: true,
		Alerts: []tape.Alert{tape.AlertReadFailure, 7, tape.AlertCleanNow}, Job: 57,
		Loaded: &drives.Loaded{Blank: true, WriteProtected: true, Cartridge: tape.Tape{Cartridge: "FAKE0001", Generation: 5, WriteProtected: true, Content: tape.ContentBlank}},
	}
}

var sampleShelf = simulator.State{Serial: simulator.Serial, Generation: 5, PoweredOn: true, Drives: []tape.DriveInfo{{Serial: simulator.Serial, Generation: 5}}, Tapes: []fake.TapeState{
	{ID: "tape-1", Generation: 5, Capacity: 1_500_000, Content: tape.ContentBlank, WriteProtected: true, Drive: simulator.Serial},
	{ID: "tape-2", Generation: 6, Capacity: 2_500_000, Content: tape.ContentVolume, Volume: tape.VolumeInfo{Name: "BACKUP"}, Faulty: true},
	{ID: "tape-3", Generation: 4, Capacity: 800_000, Content: tape.ContentOther, WriteProtected: true},
	{ID: "tape-4", Cleaning: true, CleaningsLeft: 50},
}}

func TestPages(t *testing.T) {
	golden.Check(t, "page", Page(newPage(layout.ShellVM{Title: copy.DevDrive, JobBadge: layout.JobBadge("")}, sampleDrive(), sampleShelf, "")))
	two := sampleShelf
	two.Serial, two.Generation = "SIMULATOR-LTO7", 7
	two.Drives = append(slices.Clone(two.Drives), tape.DriveInfo{Serial: two.Serial, Generation: 7})
	golden.Check(t, "second", Page(newPage(layout.ShellVM{Title: copy.DevDrive, JobBadge: layout.JobBadge("")}, nil, two, "")))
	golden.Check(t, "empty", Page(newPage(layout.ShellVM{Title: copy.DevDrive, JobBadge: layout.JobBadge("")}, nil, simulator.State{Generation: 9}, "tape-1 is in the drive. Eject it first.")))
}

func TestTapeRows(t *testing.T) {
	for want, state := range map[TapeVM]fake.TapeState{
		{ID: "a", Kind: "LTO-5 · 1.5 MB", Content: "Blank", Where: "on the shelf", CanBeProtected: true}:                                    {ID: "a", Generation: 5, Capacity: 1_500_000, Content: tape.ContentBlank},
		{ID: "a", Kind: "LTO-5 · 1.5 MB", Content: "LTFS volume PS5 Vol. 3", Where: "ejected, still in the slot", InDrive: true}:            {ID: "a", Generation: 5, Capacity: 1_500_000, Content: tape.ContentVolume, Volume: tape.VolumeInfo{Name: "PS5 Vol. 3"}, Drive: "S", Ejected: true},
		{ID: "a", Kind: "Cleaning cartridge", Content: "1 cleaning left", Where: "in the drive", InDrive: true}:                             {ID: "a", Cleaning: true, CleaningsLeft: 1, Drive: "S"},
		{ID: "a", Kind: "LTO-4 · 1.0 MB", Content: "Data of another program", Where: "on the shelf", Protected: true, CanBeProtected: true}: {ID: "a", Generation: 4, Capacity: 1_000_000, Content: tape.ContentOther, WriteProtected: true},
	} {
		if got := newTape(state); got != want {
			t.Errorf("newTape(%+v)\n= %+v\nwant %+v", state, got, want)
		}
	}
}

func TestDriveStates(t *testing.T) {
	for state, want := range map[drives.State]struct {
		text string
		tone ui.Tone
	}{
		drives.StateIdle:          {"Idle", ui.Ok},
		drives.StateBusy:          {"Busy", ui.Info},
		drives.StateNeedsCleaning: {"Needs cleaning", ui.Warn},
		drives.StateNew:           {"New", ui.Violet},
		drives.StateGone:          {"Gone", ui.Bad},
	} {
		got := newDrive(drives.Drive{State: state})
		if got.State != want.text || got.Tone != want.tone || got.Tape != "none" || got.Job != "none" || got.Alerts != "none" {
			t.Errorf("newDrive(%s) = %+v", state, got)
		}
	}
	unreadable := sampleDrive()
	unreadable.Loaded = &drives.Loaded{Foreign: true}
	if got := newDrive(*unreadable).Tape; !strings.Contains(got, "Not readable in this drive · unknown generation") {
		t.Errorf("a tape that cannot be read shows as %q", got)
	}
}

// A misspelt class or an element without a style does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	var html strings.Builder
	if err := Page(newPage(layout.ShellVM{Title: copy.DevDrive, JobBadge: layout.JobBadge("")}, sampleDrive(), sampleShelf, "A problem.")).Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(html.String(), -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}

// panel is the page with everything behind it, on the fake clock.
type panel struct {
	*testing.T
	*Handler
	registry *drives.Registry
	events   *events.Subscription
}

func withPanel(t *testing.T, test func(p *panel)) {
	synctest.Test(t, func(t *testing.T) {
		sim, err := simulator.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		registry, err := drives.Open(t.Context(), log, st, bus, sim.Find)
		if err != nil {
			t.Fatal(err)
		}
		a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
		a.UseSetup(setuptest.Done(t, st, bus))
		rd := render.New(log)
		live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
		p := &panel{t, New(rd, live, a, sim), registry, bus.Subscribe()}
		go registry.Run(t.Context())
		synctest.Wait()
		test(p)
	})
}

// post submits a form and waits long enough for the application to notice.
func (p *panel) post(handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	p.Helper()
	r := httptest.NewRequest(http.MethodPost, "/dev/drive", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler(rec, r)
	settle(5 * time.Second)
	return rec
}

// settle waits on the fake clock.
func settle(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// ok submits a form that must succeed.
func (p *panel) ok(handler http.HandlerFunc, fields ...string) {
	p.Helper()
	if rec := p.post(handler, form(fields...)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dev/drive" {
		p.Fatalf("%v: status %d to %q, want 303 to the page\n%s", fields, rec.Code, rec.Header().Get("Location"), rec.Body)
	}
}

// refused submits a form that must fail, and returns the page.
func (p *panel) refused(status int, message string, handler http.HandlerFunc, fields ...string) {
	p.Helper()
	rec := p.post(handler, form(fields...))
	body := rec.Body.String()
	if rec.Code != status || !strings.Contains(body, `role="alert">`+message) || !strings.Contains(body, "</html>") {
		p.Errorf("%v: status %d, want %d and the whole page with %q\n%s", fields, rec.Code, status, message, body)
	}
}

func form(fields ...string) url.Values {
	v := url.Values{}
	for pair := range slices.Chunk(fields, 2) {
		v.Set(pair[0], pair[1])
	}
	return v
}

func (p *panel) drive() drives.Drive {
	p.Helper()
	d, err := p.registry.Get(simulator.Serial)
	if err != nil {
		p.Fatal(err)
	}
	return d
}

func (p *panel) html() string {
	p.Helper()
	rec := httptest.NewRecorder()
	p.Page(rec, httptest.NewRequest(http.MethodGet, "/dev/drive", nil))
	if rec.Code != http.StatusOK {
		p.Fatalf("GET: status %d", rec.Code)
	}
	return rec.Body.String()
}

func TestInsertAndEject(t *testing.T) {
	withPanel(t, func(p *panel) {
		if d := p.drive(); d.State != drives.StateIdle || d.Loaded != nil {
			p.Fatalf("after start-up: %+v", d)
		}
		p.ok(p.AddTape, "kind", "blank", "generation", "5")
		for len(p.events.C) > 0 {
			<-p.events.C
		}

		p.ok(p.Insert, "tape", "tape-1")
		select {
		case m := <-p.events.C:
			if m.Event != (events.DriveUpdated{Drive: simulator.Serial}) {
				p.Errorf("event = %v", m.Event)
			}
		default:
			p.Error("no event after inserting a tape")
		}
		// What a subscriber of the event then loads has the tape.
		if d := p.drive(); d.Loaded == nil || !d.Loaded.Blank {
			p.Errorf("after Insert: %+v", d)
		}
		if html := p.html(); !strings.Contains(html, "Blank · LTO-5 · FAKE") {
			p.Errorf("the page does not show the tape:\n%s", html)
		}

		p.ok(p.AddTape, "kind", "other", "generation", "6", "protected", "1")
		p.refused(http.StatusConflict, "tape-1 is in the drive. Eject it first.", p.Insert, "tape", "tape-2")
		p.refused(http.StatusConflict, "tape-1 is not ejected.", p.TakeOut)
		p.ok(p.Eject)
		if d := p.drive(); d.State != drives.StateIdle || d.Loaded != nil {
			p.Errorf("after Eject: %+v", d)
		}
		p.ok(p.TakeOut)
		p.ok(p.Insert, "tape", "tape-2")
		if d := p.drive(); d.Loaded == nil || !d.Loaded.Foreign || !d.Loaded.WriteProtected {
			p.Errorf("with the other tape: %+v", d)
		}
	})
}

// A second drive is found like a real one, and everything on the page can be done at it.
func TestAnotherDrive(t *testing.T) {
	withPanel(t, func(p *panel) {
		const second = "SIMULATOR-LTO7"
		if rec := p.post(p.AddDrive, form("generation", "7")); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dev/drive?drive="+second {
			t.Fatalf("%d to %s: %s", rec.Code, rec.Header().Get("Location"), rec.Body)
		}
		find := func() drives.Drive {
			d, err := p.registry.Get(second)
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		if d := find(); d.State != drives.StateNew || d.Generation != 7 {
			t.Errorf("tapeshelf found %+v", d)
		}
		p.refused(http.StatusConflict, "There is another LTO-7 drive already.", p.AddDrive, "generation", "7")
		p.refused(http.StatusBadRequest, "generation must be from 5 to 10.", p.AddDrive, "generation", "4")

		p.ok(p.AddTape, "kind", "blank", "generation", "7")
		p.ok(p.AddTape, "kind", "blank", "generation", "5")
		there := func(handler http.HandlerFunc, fields ...string) {
			t.Helper()
			if rec := p.post(handler, form(append(fields, "drive", second)...)); rec.Code != http.StatusSeeOther || !strings.HasSuffix(rec.Header().Get("Location"), second) {
				t.Errorf("%v: %d to %s: %s", fields, rec.Code, rec.Header().Get("Location"), rec.Body)
			}
		}
		there(p.Insert, "tape", "tape-1")
		p.refused(http.StatusConflict, "tape-1 is in another drive.", p.Insert, "tape", "tape-1")
		p.ok(p.Insert, "tape", "tape-2") // the first drive has room for its own
		if d := find(); d.Loaded == nil || p.drive().Loaded == nil || d.Loaded.Cartridge.Generation != 7 {
			t.Errorf("the tapes are %+v and %+v", d.Loaded, p.drive().Loaded)
		}
		if html := p.html(); !strings.Contains(html, "in the drive "+second) || !strings.Contains(html, "LTO-7 · "+second) {
			t.Errorf("the page of the first drive: %s", html)
		}
		there(p.Eject)
		there(p.TakeOut)
		there(p.FailDrive, "fault", "power_off")
		if d := find(); d.State != drives.StateGone || p.drive().State != drives.StateIdle {
			t.Errorf("after it was switched off: %s, and the first one is %s", d.State, p.drive().State)
		}
		p.refused(http.StatusNotFound, "There is no such drive.", p.TakeOut, "drive", "SIMULATOR-LTO9")
	})
}

func TestEjectIsRefusedDuringAJob(t *testing.T) {
	withPanel(t, func(p *panel) {
		p.ok(p.AddTape, "kind", "blank", "generation", "5")
		p.ok(p.Insert, "tape", "tape-1")
		err := p.registry.Use(p.Context(), simulator.Serial, 57, func(tape.Drive) error {
			p.refused(http.StatusConflict, "Job 57 is using the drive.", p.Eject)
			return nil
		})
		if err != nil {
			p.Fatal(err)
		}
		if d := p.drive(); d.Loaded == nil {
			p.Error("the tape is gone")
		}
	})
}

func TestFaults(t *testing.T) {
	withPanel(t, func(p *panel) {
		p.ok(p.AddTape, "kind", "blank", "generation", "5")
		p.ok(p.Insert, "tape", "tape-1")

		p.ok(p.FailDrive, "fault", "power_off")
		if d := p.drive(); d.State != drives.StateGone {
			p.Errorf("without power: %+v", d)
		}
		p.refused(http.StatusConflict, "The tape drive does not answer.", p.Eject)
		p.ok(p.FailDrive, "fault", "power_on")
		p.ok(p.FailDrive, "fault", "pull_out")
		if d := p.drive(); d.State != drives.StateIdle || d.Loaded != nil {
			p.Errorf("after the tape was pulled out: %+v", d)
		}
		for _, f := range driveFaults {
			number := f.Number
			if len(f.Options) > 0 {
				number = f.Options[0].Value
			}
			p.ok(p.FailDrive, "fault", f.Fault, "number", number)
		}
		if d := p.drive(); d.State != drives.StateNeedsCleaning {
			p.Errorf("after the alert: %+v", d)
		}
		for _, f := range tapeFaults {
			p.ok(p.FailTape, "tape", "tape-1", "fault", f.Value, "path", "a/b", "number", "1000")
		}
		p.ok(p.FailTape, "tape", "tape-1", "fault", "protect")

		p.refused(http.StatusBadRequest, "number must be a whole number.", p.FailDrive, "fault", "slow", "number", "fast")
		p.refused(http.StatusBadRequest, "fault must be one of the faults in the list.", p.FailDrive, "fault", "fire")
		p.refused(http.StatusNotFound, "There is no such tape on the shelf.", p.FailTape, "tape", "../../etc", "fault", "none")
		p.refused(http.StatusBadRequest, "kind must be one of the kinds in the list.", p.AddTape, "generation", "5")
	})
}

func TestEveryKindAndGenerationCanBeAdded(t *testing.T) {
	withPanel(t, func(p *panel) {
		for _, kind := range tapeKinds {
			for _, g := range generations(5) {
				p.ok(p.AddTape, "kind", kind.Value, "generation", g.Value)
			}
		}
		if n := len(p.simulator.State().Tapes); n != len(tapeKinds)*len(generations(5)) {
			p.Errorf("%d tapes", n)
		}
	})
}
