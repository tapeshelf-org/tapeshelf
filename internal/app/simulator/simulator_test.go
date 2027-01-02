package simulator

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantFault(t *testing.T, what string, err error, code fault.Code) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
		t.Errorf("%s: %v, want %s", what, err, code)
	}
}

// start opens a shelf with a drive that needs no time.
func start(t *testing.T, dir string) *Simulator {
	t.Helper()
	s, err := open(dir, 5, fake.Instant, Serial)
	must(t, err)
	return s
}

// The fake must not get a fault that nobody can trigger in the browser. If this
// fails, add the method to the Simulator and to the page, or a reason here.
func TestEveryFaultCanBeTriggered(t *testing.T) {
	known := map[string]string{
		"Drive.Insert": "Insert", "Drive.TakeOut": "TakeOut", "Drive.PullOut": "FailDrive",
		"Drive.PowerOff": "FailDrive", "Drive.PowerOn": "FailDrive", "Drive.PowerOffAfter": "FailDrive",
		"Drive.PowerOffAtSync": "FailDrive", "Drive.SlowWrites": "FailDrive", "Drive.RaiseAlert": "FailDrive",
		"Drive.CorrectReads": "FailDrive", "Drive.EndLTFS": "FailDrive",
		"Drive.PoweredOn":  "State",
		"Drive.CrashApp":   "nobody needs a button for it: stop the process",
		"Drive.AwaitStart": "a test waits with it, and a person sees the state on the page",
		"Drive.LoseEnd":    "FailDrive", "Drive.HideEnd": "FailDrive", "Drive.HidesEnd": "State",
		"Drive.OnPowerOff":       "a hook for tests, not a fault",
		"Drive.Warm":             "a temperature is no fault, and changes nothing but a line",
		"Tape.SetWriteProtected": "FailTape", "Tape.FailWritesAt": "FailTape", "Tape.EndAt": "FailTape",
		"Tape.EndWithoutWarningAt": "FailTape",
		"Tape.Shrink":              "FailTape", "Tape.FailMounts": "FailTape", "Tape.LoseIndex": "FailTape",
		"Tape.MakeUnreadable": "FailTape", "Tape.Corrupt": "FailTape", "Tape.ClearFaults": "FailTape",
		"Tape.ID": "State", "Tape.State": "State",
		"Tape.FilesDir": "for a look at the files, not a fault",
		"Tape.Files":    "the same for tests", "Tape.ReadFile": "the same for tests",
	}
	application := reflect.TypeFor[tape.ChipWriter]()
	for prefix, of := range map[string]reflect.Type{"Drive.": reflect.TypeFor[*fake.Drive](), "Tape.": reflect.TypeFor[*fake.Tape]()} {
		for m := range of.Methods() {
			if _, ok := application.MethodByName(m.Name); ok && prefix == "Drive." {
				continue
			}
			if known[prefix+m.Name] == "" {
				t.Errorf("the simulator does not offer fake.%s%s", prefix, m.Name)
			}
		}
	}
}

func TestTapesOfEachKind(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	must(t, s.AddTape(TapeBlank, 5, false))
	must(t, s.AddTape(TapeVolume, 6, true))
	must(t, s.AddTape(TapeOther, 4, false))
	must(t, s.AddTape(TapeCleaning, 0, true))
	wantFault(t, "unknown kind", s.AddTape("card", 5, false), fault.BadRequest)
	wantFault(t, "LTO-3", s.AddTape(TapeBlank, 3, false), fault.BadRequest)

	// A developer looks into the folder with the files of a volume.
	if shown, err := filepath.Glob(filepath.Join(dir, "tapes", "*", "files")); err != nil || len(shown) != 1 {
		t.Errorf("the folders with files are %q, %v, want that of the volume", shown, err)
	}

	check := func(s *Simulator) {
		t.Helper()
		got := s.State().Tapes
		if len(got) != 4 {
			t.Fatalf("%d tapes, want 4", len(got))
		}
		if got[0].Content != tape.ContentBlank || got[0].Generation != 5 || got[0].WriteProtected {
			t.Errorf("blank: %+v", got[0])
		}
		if got[1].Content != tape.ContentVolume || got[1].Generation != 6 || !got[1].WriteProtected {
			t.Errorf("volume: %+v", got[1])
		}
		if got[2].Content != tape.ContentOther || got[2].Generation != 4 {
			t.Errorf("other data: %+v", got[2])
		}
		if !got[3].Cleaning || got[3].CleaningsLeft == 0 || got[3].WriteProtected {
			t.Errorf("cleaning cartridge: %+v", got[3])
		}
	}
	check(s)
	check(start(t, dir)) // after a restart
}

func TestInsertAndTakeOut(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	must(t, s.AddTape(TapeBlank, 5, false))
	must(t, s.AddTape(TapeBlank, 5, false))
	must(t, s.TakeOut()) // nothing is in the drive
	must(t, s.Insert("tape-1"))
	wantFault(t, "insert a second tape", s.Insert("tape-2"), fault.Conflict)
	wantFault(t, "take out a tape that is not ejected", s.TakeOut(), fault.Conflict)
	wantFault(t, "move the tab of a tape in the drive", s.FailTape("tape-1", FaultProtect, "", 0), fault.Conflict)
	wantFault(t, "insert an unknown tape", s.Insert("tape-9"), fault.NotFound)

	// The tape is still in the drive after a restart.
	s = start(t, dir)
	if got := s.State().Tapes[0]; got.Drive != Serial || got.Ejected {
		t.Errorf("after a restart: %+v", got)
	}
	must(t, s.drive.Load(t.Context()))
	must(t, s.drive.Eject())
	if got := s.State().Tapes[0]; !got.Ejected {
		t.Errorf("after Eject: %+v", got)
	}
	must(t, s.Insert("tape-2")) // takes the other one out
	must(t, s.FailDrive(FaultPullOut, 0))
	for _, got := range s.State().Tapes {
		if got.Drive != "" {
			t.Errorf("not on the shelf: %+v", got)
		}
	}
}

// Each drive comes back with its tape after a restart.
func TestMoreDrives(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	serial, err := s.AddDrive(7)
	must(t, err)
	_, err = s.AddDrive(7)
	wantFault(t, "a third one of the same kind", err, fault.Conflict)
	for _, g := range []int{0, 4, 11} {
		_, err = s.AddDrive(g)
		wantFault(t, "a drive that tapeshelf cannot use", err, fault.BadRequest)
	}
	at := func(serial string) *Simulator {
		t.Helper()
		one, err := s.At(serial)
		must(t, err)
		return one
	}
	must(t, s.AddTape(TapeBlank, 7, false))
	must(t, s.AddTape(TapeBlank, 5, false))
	must(t, at(serial).Insert("tape-1"))
	must(t, at("").Insert("tape-2"))
	wantFault(t, "a tape in two drives", s.Insert("tape-1"), fault.Conflict)
	_, err = s.At("SIMULATOR-LTO9")
	wantFault(t, "an unknown drive", err, fault.NotFound)

	s = start(t, dir)
	found, err := s.Find(t.Context())
	if err != nil || len(found) != 2 || found[0].Info().Serial != Serial || found[1].Info().Serial != serial || found[1].Info().Generation != 7 {
		t.Errorf("after a restart: %v, %v", found, err)
	}
	if got := at(serial).State(); got.Generation != 7 || len(got.Drives) != 2 || got.Tapes[0].Drive != serial || got.Tapes[1].Drive != Serial {
		t.Errorf("after a restart: %+v", got)
	}
}

func TestDriveFaults(t *testing.T) {
	s := start(t, t.TempDir())
	must(t, s.FailDrive(FaultPowerOff, 0))
	if s.State().PoweredOn {
		t.Error("the drive is on")
	}
	wantFault(t, "to end LTFS of a drive that is off", s.FailDrive(FaultEndLTFS, 0), fault.Conflict)
	must(t, s.FailDrive(FaultPowerOn, 0))
	if !s.State().PoweredOn {
		t.Error("the drive is off")
	}
	must(t, s.FailDrive(FaultAlert, 21))
	status, err := s.drive.Status(t.Context())
	if err != nil || !status.NeedsCleaning() {
		t.Errorf("Status = %+v, %v", status, err)
	}
	must(t, s.FailDrive(FaultSlow, 2))
	must(t, s.FailDrive(FaultPowerOffAfter, 1000))
	for _, f := range []DriveFault{FaultPowerOffAfter, FaultPowerOffNoEnd, FaultPowerOffBeforeIndex, FaultPowerOffAfterIndex, FaultSlow, FaultAlert} {
		wantFault(t, string(f)+" without a number", s.FailDrive(f, 0), fault.BadRequest)
	}
	wantFault(t, "alert 65", s.FailDrive(FaultAlert, 65), fault.BadRequest)
	wantFault(t, "unknown fault", s.FailDrive("fire", 1), fault.BadRequest)

	// LTFS ends, and the drive stays on with its tape.
	func() {
		s := start(t, t.TempDir())
		must(t, s.AddTape(TapeVolume, 5, false))
		must(t, s.Insert("tape-1"))
		must(t, s.drive.Load(t.Context()))
		v, err := s.drive.Mount(t.Context(), tape.ReadWrite)
		must(t, err)
		must(t, v.SetLabel("changed"))
		must(t, s.FailDrive(FaultEndLTFS, 0))
		if err := v.Sync(); !errors.Is(err, tape.ErrProgramEnded) {
			t.Errorf("Sync = %v, want %v", err, tape.ErrProgramEnded)
		}
		v.Unmount()
		if got := s.State(); !got.PoweredOn || got.Tapes[0].Drive != Serial {
			t.Errorf("after the end of LTFS: %+v", got)
		}
	}()

	// The power goes off in a sync, as ordered.
	for _, f := range []DriveFault{FaultPowerOffBeforeIndex, FaultPowerOffAfterIndex} {
		s := start(t, t.TempDir())
		must(t, s.AddTape(TapeVolume, 5, false))
		must(t, s.Insert("tape-1"))
		must(t, s.drive.Load(t.Context()))
		v, err := s.drive.Mount(t.Context(), tape.ReadWrite)
		must(t, err)
		must(t, s.FailDrive(f, 1))
		must(t, v.SetLabel("changed"))
		w, err := v.Create(t.Context(), "file", time.Time{})
		must(t, err)
		must(t, w.Close())
		if err := v.Sync(); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("%s: Sync = %v, want %v", f, err, tape.ErrDriveGone)
		}
		v.Unmount()
	}
}

// The power goes off during a write, and the tape has no end of data. The drive says so, unless it cannot.
func TestTheTapeLosesItsEnd(t *testing.T) {
	dir := t.TempDir()
	s := start(t, dir)
	must(t, s.AddTape(TapeVolume, 5, false))
	must(t, s.Insert("tape-1"))
	must(t, s.drive.Load(t.Context()))
	v, err := s.drive.Mount(t.Context(), tape.ReadWrite)
	must(t, err)
	must(t, s.FailDrive(FaultPowerOffNoEnd, 10))
	w, err := v.Create(t.Context(), "file", time.Time{})
	must(t, err)
	if _, err := w.Write(make([]byte, 100)); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Write = %v, want %v", err, tape.ErrDriveGone)
	}
	w.Abort()
	v.Unmount()
	must(t, s.FailDrive(FaultPowerOn, 0))
	says := func(s *Simulator, want tape.End) {
		t.Helper()
		must(t, s.drive.Load(t.Context()))
		status, err := s.drive.Status(t.Context())
		if err != nil || status.Tape.End != want || s.State().EndHidden != (want == tape.EndUnknown) {
			t.Errorf("the drive says %+v, %v, and the page %t; want the end %s", status.Tape, err, s.State().EndHidden, want)
		}
	}
	says(s, tape.EndMissing)
	must(t, s.FailDrive(FaultEndHidden, 0))
	says(s, tape.EndUnknown)
	s = start(t, dir) // after a restart
	says(s, tape.EndUnknown)
	must(t, s.FailDrive(FaultEndShown, 0))
	says(s, tape.EndMissing)
}

func TestTapeFaults(t *testing.T) {
	s := start(t, t.TempDir())
	must(t, s.AddTape(TapeVolume, 5, false))
	faulty := func() bool { return s.State().Tapes[0].Faulty }
	for _, f := range []TapeFault{FaultBadSpot, FaultShort, FaultShortFinal, FaultSmaller, FaultNoMount, FaultNoIndex, FaultUnreadable, FaultCorrupt} {
		must(t, s.FailTape("tape-1", f, "games/a.pkg", 100))
		if !faulty() {
			t.Errorf("%s: the tape is not damaged", f)
		}
		must(t, s.FailTape("tape-1", FaultNone, "", 0))
		if faulty() {
			t.Errorf("%s is still there after the repair", f)
		}
	}
	must(t, s.FailTape("tape-1", FaultProtect, "", 0))
	if !s.State().Tapes[0].WriteProtected {
		t.Error("the tape is not write-protected")
	}
	must(t, s.FailTape("tape-1", FaultUnprotect, "", 0))

	wantFault(t, "no offset", s.FailTape("tape-1", FaultBadSpot, "", 0), fault.BadRequest)
	wantFault(t, "no size", s.FailTape("tape-1", FaultSmaller, "", 0), fault.BadRequest)
	wantFault(t, "no path", s.FailTape("tape-1", FaultCorrupt, "", 1), fault.BadRequest)
	wantFault(t, "negative offset", s.FailTape("tape-1", FaultCorrupt, "a", -1), fault.BadRequest)
	wantFault(t, "unknown fault", s.FailTape("tape-1", "mould", "", 1), fault.BadRequest)
	wantFault(t, "unknown tape", s.FailTape("tape-2", FaultNone, "", 0), fault.NotFound)
}

// Whatever comes from the browser, nothing outside the directory changes, and
// nothing in it that is not a simulated tape.
func TestNothingElseIsTouched(t *testing.T) {
	outside := t.TempDir()
	dir := filepath.Join(outside, "dev-drive")
	write := func(path string) {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must(t, os.WriteFile(path, []byte("precious"), 0o644))
	}
	precious := []string{
		filepath.Join(outside, "data", "000001"), // looks like the data of a tape
		filepath.Join(outside, "tape.json"),
		filepath.Join(dir, "tapes", "tape-1", "data", "000001"), // not a tape
		filepath.Join(dir, "notes.txt"),
	}
	for _, path := range precious {
		write(path)
	}

	s := start(t, dir)
	must(t, s.AddTape(TapeVolume, 5, false))
	if id := s.State().Tapes[0].ID; id != "tape-2" {
		t.Errorf("the new tape is %s, want tape-2, because tape-1 is something else", id)
	}
	for _, id := range []string{"", ".", "..", "../..", "../tapes/tape-2", "tape-1", "/etc", "tape-2/data"} {
		wantFault(t, "Insert "+id, s.Insert(id), fault.NotFound)
		for _, f := range []TapeFault{FaultBadSpot, FaultCorrupt, FaultNone, FaultProtect} {
			wantFault(t, string(f)+" of "+id, s.FailTape(id, f, "a", 1), fault.NotFound)
		}
	}
	for _, path := range []string{"../../../data/000001", "/etc/passwd", ".."} {
		wantFault(t, "damage "+path, s.FailTape("tape-2", FaultCorrupt, path, 0), fault.BadRequest)
	}
	must(t, s.Insert("tape-2"))
	must(t, s.drive.Load(t.Context()))
	status, err := s.drive.Status(t.Context())
	must(t, err)
	must(t, s.drive.Erase(t.Context(), status.Tape.Cartridge))

	for _, path := range precious {
		if content, err := os.ReadFile(path); err != nil || string(content) != "precious" {
			t.Errorf("%s = %q, %v", path, content, err)
		}
	}
	entries, err := os.ReadDir(outside)
	must(t, err)
	if len(entries) != 3 {
		t.Errorf("outside the directory there are now %v", names(entries))
	}
}

func names(entries []fs.DirEntry) []string {
	var list []string
	for _, e := range entries {
		list = append(list, e.Name())
	}
	return list
}

// TestGenerations has every drive with a new tape of its own, and one that is too old.
func TestGenerations(t *testing.T) {
	dir := t.TempDir()
	for _, g := range tape.Generations {
		s, err := open(dir, g, fake.Instant, Serial)
		must(t, err)
		if got := s.State().Generation; got != g {
			t.Errorf("the drive is %s, want %s", got, g)
		}
		must(t, s.AddTape(TapeBlank, int(g), false))
		tapes := s.State().Tapes
		must(t, s.Insert(tapes[len(tapes)-1].ID))
		st, err := s.drive.Status(t.Context())
		must(t, err)
		if st.Tape == nil || tape.Unfit(st.Tape, s.drive.Info()) != "" {
			t.Errorf("%s: %+v", g, st)
		}
		must(t, s.drive.Eject())
		must(t, s.TakeOut())
	}
	s := start(t, dir)
	wantFault(t, "AddTape", s.AddTape(TapeBlank, 3, false), fault.BadRequest)
	wantFault(t, "AddTape", s.AddTape(TapeBlank, 11, false), fault.BadRequest)
}
