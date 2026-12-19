package setup

import (
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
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
		rec := ask(NewFirstTape(rd, live, a).Page, "GET", "/setup/first-tape")
		checkPage(t, "first-tape-page-"+string(s), rec, firstTapeID, firstLabelID, firstStartID)
	}
}

// startable reports whether the button to start leads somewhere.
func startable(t *testing.T, vm FirstTapeVM) bool {
	t.Helper()
	var html strings.Builder
	if err := FirstStart(vm).Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(html.String(), `href="/"`)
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
		"wrong generation": {[]drives.Drive{change(func(t *tape.Tape) { t.Generation = 6 })}, "It is an LTO-6 tape, and this drive writes LTO-5.", false},
		"of the library":   {[]drives.Drive{own}, "It is T007 of your library.", false},
		"used":             {[]drives.Drive{change(func(t *tape.Tape) { t.Content, t.Volume.Name = tape.ContentVolume, "Old" })}, "It has the LTFS volume “Old”. Nothing on it is changed.", false},
		"job":              {[]drives.Drive{busy}, "Job #57 is using the drive.", false},
		"second is blank":  {[]drives.Drive{busy, second(with(blank()))}, "in HP Other drive", true},
		"second is used":   {[]drives.Drive{drive(nil), second(own)}, "It is T007 of your library.", false},
		"second is gone":   {[]drives.Drive{second(drive(func(d *drives.Drive) { d.State = drives.StateGone })), drive(nil)}, "No tape in the drive", false},
	} {
		vm := newFirstTape(app.FirstTape{Drives: tt.drives, Next: nextTape(t)})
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
	check(t, "first-tape-no-drive", FirstTape(newFirstTape(app.FirstTape{Next: nextTape(t)})))
	check(t, "first-tape-start", FirstStart(newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}, Next: nextTape(t)})))
}

// Without a plan, not even a blank tape can be started.
func TestNothingPlanned(t *testing.T) {
	for name, later := range map[string]int{"none": 0, "later": 2} {
		vm := newFirstTape(app.FirstTape{Drives: []drives.Drive{with(blank())}, Later: later})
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
