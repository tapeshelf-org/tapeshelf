package setup

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// nextTape is tape 1 of the fresh install.
func nextTape(t *testing.T) *app.NextTape {
	t.Helper()
	f, err := fixture.Open(fixture.FreshInstall).FirstTape(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return f.Next
}

func TestFirstTapePage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := fixture.Open(s)
		rd, live := newLive(a)
		rec := ask(NewFirstTape(rd, live, a, func() time.Time { return now }).Page, "GET", "/setup/first-tape")
		checkPage(t, "first-tape-page-"+string(s), rec, firstTapeID, firstLabelID, firstStartID)
	}
}

// startable reports whether the button to start can be used.
func startable(t *testing.T, vm FirstTapeVM) bool {
	t.Helper()
	var html strings.Builder
	if err := FirstStart(vm).Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	for _, b := range buttons(html.String()) {
		if strings.Contains(b, "Start writing tape 1") {
			return !strings.Contains(b, "disabled")
		}
	}
	return false
}

func TestFirstTape(t *testing.T) {
	second := func(d drives.Drive) drives.Drive {
		d.Serial, d.Model = "IBM2", "Other drive"
		return d
	}
	change := func(f func(*tape.Tape)) drives.Drive {
		in := blank()
		f(&in)
		return with(in)
	}
	busy := with(tape.Tape{Cartridge: "C8", Generation: 5, Content: tape.ContentVolume})
	busy.Job, busy.State, busy.Loaded.Tape = 57, drives.StateBusy, "T008"
	own := with(tape.Tape{Cartridge: "C7", Generation: 5, Content: tape.ContentVolume})
	own.Loaded.Tape = "T007"
	for name, tt := range map[string]struct {
		drives []drives.Drive
		want   string
		ready  bool
	}{
		"no drive":         {nil, "No drive that writes tapes", false},
		"gone":             {[]drives.Drive{drive(func(d *drives.Drive) { d.State = drives.StateGone })}, "Drive not connected", false},
		"empty":            {[]drives.Drive{drive(nil)}, "Insert a blank LTO-5 tape.", false},
		"moving":           {[]drives.Drive{drive(func(d *drives.Drive) { d.State = drives.StateBusy })}, "loads or ejects", false},
		"blank":            {[]drives.Drive{with(blank())}, "Blank tape found", true},
		"protected":        {[]drives.Drive{change(func(t *tape.Tape) { t.WriteProtected = true })}, "red tab", false},
		"unreadable":       {[]drives.Drive{change(func(t *tape.Tape) { t.Content = tape.ContentUnknown })}, "may hold data", false},
		"wrong generation": {[]drives.Drive{change(func(t *tape.Tape) { t.Generation = 6 })}, "This is an LTO-6 tape, which the LTO-5 drive cannot use. It writes LTO-5 tapes. Nothing on it is changed.", false},
		"of the library":   {[]drives.Drive{own}, "It is T007 of your library.", false},
		"used":             {[]drives.Drive{change(func(t *tape.Tape) { t.Content, t.Volume.Name = tape.ContentVolume, "Old" })}, "It has the LTFS volume “Old”. Nothing on it is changed.", false},
		"calibrating": {[]drives.Drive{drive(nil), second(drive(func(d *drives.Drive) {
			d.State, d.Generation, d.Calibrating = drives.StateBusy, 9, now.Add(-time.Hour)
		}))}, "since Dec 18, 20:00. That is normal and happens once for each new tape. It usually takes about 40 min, and can take up to 2 h.", false},
		"job":             {[]drives.Drive{busy}, "Job #57 is using the drive.", false},
		"second is blank": {[]drives.Drive{busy, second(with(blank()))}, "in HP Other drive", true},
		"second is used":  {[]drives.Drive{drive(nil), second(own)}, "It is T007 of your library.", false},
		"second is gone":  {[]drives.Drive{second(drive(func(d *drives.Drive) { d.State = drives.StateGone })), drive(nil)}, "No tape in the drive", false},
	} {
		vm := newFirstTape(app.FirstTape{Drives: tt.drives, Next: nextTape(t)}, settings.ComputerStates{}, now)
		var html strings.Builder
		if err := FirstTape(vm).Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(html.String(), tt.want) || !strings.Contains(html.String(), "T001") {
			t.Errorf("%s: want T001 and %q in\n%s", name, tt.want, html.String())
		}
		if startable(t, vm) != tt.ready || strings.Contains(html.String(), "It becomes") != tt.ready {
			t.Errorf("%s: want the button to start: %t", name, tt.ready)
		}
	}
	lto9 := nextTape(t)
	lto9.Generation, lto9.Calibrate, lto9.Barcode = 9, 40*time.Minute, "T00001L9"
	check(t, "first-tape-lto9", FirstTape(newFirstTape(app.FirstTape{Drives: []drives.Drive{drive(func(d *drives.Drive) { d.Generation = 9 })}, Next: lto9}, settings.ComputerStates{}, now)))
	check(t, "first-tape-no-drive", FirstTape(newFirstTape(app.FirstTape{Next: nextTape(t)}, settings.ComputerStates{}, now)))
	check(t, "first-tape-start", FirstStart(newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}, Next: nextTape(t)}, settings.ComputerStates{}, now)))
}

// What a job cannot write cannot be started, and the page says what to do instead.
func TestFirstTapeThatCannotBeWritten(t *testing.T) {
	for blocked, want := range map[app.Blocked]string{
		app.BlockedTooLarge: "cannot be written",
	} {
		n := nextTape(t)
		n.Blocked = blocked
		vm := newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}, Next: n}, settings.ComputerStates{}, now)
		if startable(t, vm) || !strings.Contains(vm.Next.Blocked, want) || vm.Hint != "" {
			t.Errorf("%s: %+v", blocked, vm)
		}
		check(t, "first-tape-blocked-"+string(blocked), FirstTape(vm))
	}
}

// Without a drive nobody knows how long it takes, or which barcode the tape gets.
func TestFirstTapeWithoutTimes(t *testing.T) {
	n := nextTape(t)
	n.Barcode, n.Format, n.Write, n.Read, n.Finish = "", 0, 0, 0, 0
	vm := newNextTape(*n, false)
	if vm.Takes != "" || vm.Label != "snapshot" || slices.ContainsFunc(vm.Steps, func(s ui.StepProps) bool { return s.Aside != "" }) {
		t.Errorf("%+v", vm)
	}
}

// Whoever comes back after the end sees what has become of the first tape, and no button that
// would start another one.
func TestFirstTapeAfterTheSetup(t *testing.T) {
	drive, next := []drives.Drive{with(blank())}, nextTape(t)
	writes := &job.Job{ID: 3, Kind: "write", Tapes: []string{"T001"}}
	for name, tt := range map[string]struct {
		state       app.FirstTape
		skip, start bool
	}{
		"during":    {app.FirstTape{Drives: drive, Next: next}, true, true},
		"skipped":   {app.FirstTape{Drives: drive, Next: next, Done: true}, false, true},
		"under-way": {app.FirstTape{Drives: drive, Next: next, Done: true, Job: writes}, false, false},
		"writing":   {app.FirstTape{Drives: drive, Next: next, Done: true, Job: writes, Begun: true}, false, false},
		"begun":     {app.FirstTape{Drives: drive, Next: next, Done: true, Begun: true}, false, false},
		// A catalog was recovered, and the setup goes on.
		"recovered": {app.FirstTape{Drives: drive, Next: next, Begun: true}, true, false},
	} {
		vm := newFirstTape(tt.state, settings.ComputerStates{}, now)
		if skip := vm.Skip.URL != ""; skip != tt.skip || startable(t, vm) != tt.start || vm.Over == tt.start {
			t.Errorf("%s: skip %t, %+v", name, skip, vm)
		}
		if name != "during" && name != "writing" {
			check(t, "first-tape-"+name, FirstTape(vm))
			check(t, "first-tape-"+name+"-buttons", FirstStart(vm))
		}
	}
}

// The files of a new collection are not known before a scan, which is no reason to say that
// there is no collection.
func TestFirstTapeBeforeTheScan(t *testing.T) {
	size := int64(5)
	unscanned := collection.Collection{ID: "films", Name: "Films", Folders: []collection.Folder{{Path: "/storage/films"}}}
	empty := collection.Collection{ID: "games", Name: "Games", Folders: []collection.Folder{{Path: "/storage/games", Size: &size}}}
	for name, tt := range map[string]struct {
		all   []collection.Collection
		state scan.State
		want  string
		scan  bool // there is the button
	}{
		"none":      {nil, scan.Idle, copy.FirstTapeNoneYet, false},
		"unscanned": {[]collection.Collection{empty, unscanned}, scan.Idle, copy.FirstTapeNotScanned, true},
		"scanning":  {[]collection.Collection{unscanned}, scan.Walking, copy.FirstTapeNotScanned, false},
		"empty":     {[]collection.Collection{empty}, scan.Idle, copy.FirstTapeNoFiles, false},
	} {
		vm := newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}}, settings.ComputerStates{}, now)
		vm.unscanned(tt.all, scan.Status{State: tt.state})
		if vm.Empty.Text != tt.want || (vm.Unscanned.Scan != nil) != tt.scan || startable(t, vm) {
			t.Errorf("%s: %+v", name, vm)
		}
		if name == "unscanned" {
			check(t, "first-tape-not-scanned", FirstTape(vm))
		}
	}
}

// completing notes how the setup was ended.
type completing struct {
	*fixture.App
	err   error
	calls []string
}

func (c *completing) CompleteSetup(_ context.Context, start bool, collection string) (*job.Job, error) {
	c.calls = append(c.calls, fmt.Sprint(start, " ", collection))
	return nil, c.err
}

func TestCompleteTheSetup(t *testing.T) {
	a := &completing{App: fixture.Open(fixture.FreshInstall)}
	rd, live := newLive(a.App)
	h := NewFirstTape(rd, live, a, func() time.Time { return now })
	send := func(form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/setup/complete", strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(h.Complete)).ServeHTTP(rec, r)
		return rec
	}
	for _, form := range []string{"", "collection=projects-docs"} {
		if rec := send(form); rec.Code != 200 || rec.Header().Get("HX-Redirect") != "/" || rec.Body.Len() != 0 {
			t.Errorf("%q: %d %v %s", form, rec.Code, rec.Header(), rec.Body)
		}
	}
	if want := []string{"false ", "true projects-docs"}; !slices.Equal(a.calls, want) {
		t.Errorf("the calls are %q, want %q", a.calls, want)
	}
	a.err = fault.New(fault.Conflict, "No blank tape is ready.")
	if rec := send("collection=projects-docs"); rec.Code != 409 || rec.Header().Get("HX-Redirect") != "" || !strings.Contains(rec.Body.String(), "No blank tape is ready.") || !strings.Contains(rec.Body.String(), "setup-first-start-error") {
		t.Errorf("a refusal: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
}

// Without a plan, not even a blank tape can be started.
func TestNothingPlanned(t *testing.T) {
	for name, later := range map[string]int{"none": 0, "later": 2} {
		vm := newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}, Later: later}, settings.ComputerStates{}, now)
		check(t, "first-tape-plan-"+name, FirstTape(vm))
		if startable(t, vm) {
			t.Errorf("%s: nothing is planned, but it can be started", name)
		}
	}
	check(t, "first-tape-plan-no-label", FirstLabel(FirstTapeVM{}))
}

// A collection of several tapes says so.
func TestFirstOfSeveralTapes(t *testing.T) {
	n := nextTape(t)
	n.Bytes, n.Total = 1_460*gb, 3_200*gb
	vm := newNextTape(*n, true)
	if !strings.Contains(vm.Details[1], "The collection has 3.20 TB") && !strings.Contains(vm.Details[1], "The collection has 3.2 TB") {
		t.Errorf("%q", vm.Details[1])
	}
}
