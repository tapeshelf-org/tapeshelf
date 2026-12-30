package lab

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

var writingCommands = [][]string{
	{"roundtrip"}, {"throughput"}, {"throughput", "--raw"}, {"powercut", "write"}, {"sgio"},
}

// untouched fails if anything on the tape changed.
func (f *fakeLab) untouched(what string) {
	f.t.Helper()
	if len(f.blocks) != 1 || string(f.blocks[0]) != "old data" || f.drive.written != nil || f.drive.memory[scsi.AttrUserLabel].Value[0] != oldName[0] {
		f.t.Errorf("%s changed the tape", what)
	}
}

func TestNothingIsErasedWithoutTheSerialNumber(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.blocks = [][]byte{[]byte("old data")}
	for _, command := range writingCommands {
		name := strings.Join(command, " ")
		for _, tt := range []struct {
			option []string
			want   string
		}{
			{nil, "--erase " + cartridgeSerial},
			{[]string{"--erase", "HA9999TEST"}, "not HA9999TEST"},
			{[]string{"--erase", driveSerial}, "Nothing was changed"},
			{[]string{"--append"}, "--append"},
			{[]string{"--append", "--erase", cartridgeSerial}, "--append"},
		} {
			f.out.Reset()
			dir, err := f.do(append(slices.Clone(command), tt.option...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s %q = %v, want an error with %q", name, tt.option, err, tt.want)
			}
			f.untouched(name)
			if dir == "" {
				continue // refused before it looked at the tape
			}
			noSecrets(t, dir)
			for _, want := range []string{cartridgeSerial, oldName, "data of an unknown kind"} {
				if !strings.Contains(f.out.String(), want) {
					t.Errorf("%s does not show %q:\n%s", name, want, f.out)
				}
			}
		}
	}
}

func TestOnlyTapeDrives(t *testing.T) {
	f := newFakeLab(t)
	for _, command := range append(writingCommands, []string{"probe"}) {
		if _, err := f.do(command...); err == nil || !strings.Contains(err.Error(), "no tape drive found") {
			t.Errorf("%q without a drive = %v", command, err)
		}
	}
	f.connect()
	for _, command := range append(writingCommands, []string{"probe"}) {
		for _, device := range []string{"/dev/sg0", "/dev/sda", "/dev/nst0", "sg1"} {
			if _, err := f.do(append(slices.Clone(command), "--drive", device)...); err == nil || !strings.Contains(err.Error(), "is not a tape drive") {
				t.Errorf("%q --drive %s = %v", command, device, err)
			}
		}
	}
	if f.opened != nil {
		t.Errorf("the commands opened %q", f.opened)
	}
}

func TestUsableTapes(t *testing.T) {
	good := tapeIdentity{Cartridge: scsi.Cartridge{Kind: scsi.KindData, Generation: scsi.LTO5, Serial: "A1234567", VolumeName: volumeName}}
	if err := errors.Join(allowErase(good, "A1234567"), allowAppend(good)); err != nil {
		t.Errorf("a good tape: %v", err)
	}
	for name, change := range map[string]func(*tapeIdentity){
		"write-protected": func(id *tapeIdentity) { id.Medium.WriteProtected = true },
		"WORM":            func(id *tapeIdentity) { id.Cartridge.Kind = scsi.KindWORM },
		"cleaning":        func(id *tapeIdentity) { id.Cartridge.Kind = scsi.KindCleaning },
		"LTO-4":           func(id *tapeIdentity) { id.Cartridge.Generation = scsi.LTO4 },
		"no serial":       func(id *tapeIdentity) { id.Cartridge.Serial = "" },
	} {
		id := good
		change(&id)
		if allowErase(id, id.Cartridge.Serial) == nil || allowAppend(id) == nil {
			t.Errorf("%s: the tape may be written", name)
		}
	}
	other := good
	other.Cartridge.VolumeName = "Photos Vol. 1"
	if allowAppend(other) == nil {
		t.Error("--append is allowed on the tape of somebody else")
	}
}

func TestOwnDir(t *testing.T) {
	root := t.TempDir()
	full, file, link := filepath.Join(root, "full"), filepath.Join(root, "file"), filepath.Join(root, "link")
	if err := errors.Join(os.Mkdir(full, 0o755), os.WriteFile(filepath.Join(full, "thesis.txt"), []byte("x"), 0o644),
		os.WriteFile(file, nil, 0o644), os.Mkdir(filepath.Join(root, "empty"), 0o755), os.Symlink(filepath.Join(root, "empty"), link)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{full, file, link, "/dev/null", filepath.Join(root, "missing/dir")} {
		if err := ownDir(path); err == nil {
			t.Errorf("ownDir(%s) = nil", path)
		}
	}
	if entries, err := os.ReadDir(full); err != nil || len(entries) != 1 {
		t.Errorf("the refused directory has %v, %v", entries, err)
	}
	for _, path := range []string{filepath.Join(root, "empty"), filepath.Join(root, "new"), filepath.Join(root, "new")} {
		if err := ownDir(path); err != nil {
			t.Errorf("ownDir(%s) = %v", path, err)
		}
	}
}

func TestDescribeBeginning(t *testing.T) {
	tar := make([]byte, 10240)
	copy(tar[257:], "ustar")
	for _, tt := range []struct {
		block []byte
		want  string
	}{
		{[]byte("VOL1LAB001L             LTFS"), "LTFS volume"},
		{[]byte("VOL1ARCH01"), "backup program"},
		{tar, "tar archive"},
		{[]byte("secret words"), "unknown kind, in a block of 12 bytes"},
		{nil, "file mark"},
		{make([]byte, beginningLength), "64 KiB or more"},
	} {
		if got := describeBeginning(tt.block); !strings.Contains(got, tt.want) {
			t.Errorf("describeBeginning(%.10q) = %q, want %q in it", tt.block, got, tt.want)
		}
	}
}

// A tape is blank only if the drive says so for every partition.
func TestBeginningOfATape(t *testing.T) {
	type failures = map[byte][][3]byte
	const ready, locate, read = 0x00, 0x92, 0x08
	aborted, unreadable, locating, inserted := [3]byte{0xB, 0x47, 0}, [3]byte{3, 0x11, 0}, [3]byte{0, 0, 0x19}, [3]byte{6, 0x28, 0}
	data := [][]byte{[]byte("holiday.tar")}
	for _, tt := range []struct {
		name          string
		first, second [][]byte
		failures      failures
		want          string
	}{
		{"blank", nil, nil, nil, blankTape},
		{"data", data, nil, nil, "data of an unknown kind"},
		{"file mark", [][]byte{nil, data[0]}, nil, nil, "a file mark"},
		{"data on the second partition", nil, data, nil, "there is data in partition 1"},
		{"the tape was just inserted", nil, nil, failures{ready: {inserted}}, blankTape},
		{"the tape still moves", nil, nil, failures{ready: {locating, locating, locating}}, blankTape},
		{"it moves again", nil, nil, failures{locate: {locating}}, blankTape},
		{"data, and the tape moves again", data, nil, failures{locate: {locating}}, "data of an unknown kind"},
		{"it does not stop", nil, nil, failures{locate: {locating, locating}}, "not read"},
		{"a failure that passes", nil, nil, failures{read: {aborted}}, blankTape},
		{"a failure that stays", nil, nil, failures{read: {aborted, aborted}}, "not read"},
		{"unreadable", nil, nil, failures{read: {unreadable, unreadable}}, "not read"},
		{"unreadable once", nil, nil, failures{read: {unreadable}}, "not read"},
	} {
		f := newFakeLab(t)
		f.connect()
		f.blocks, f.second = tt.first, tt.second
		f.drive.failures = tt.failures
		dir := f.must("probe")
		var results []*probed
		readReport(t, dir, &results)
		if len(results) != 1 || !strings.Contains(results[0].Beginning, tt.want) {
			t.Errorf("%s: %+v, want %q", tt.name, results, tt.want)
			continue
		}
		if got := results[0].Beginning; tt.want != blankTape && strings.Contains(got, "blank") {
			t.Errorf("%s: %q", tt.name, got)
		}
		if !strings.Contains(f.out.String(), results[0].Beginning) {
			t.Errorf("%s: the terminal does not say it:\n%s", tt.name, f.out)
		}
	}
}

func TestRedactor(t *testing.T) {
	var r redactor
	r.add("", "A", "HU0000TEST", `Jan "1"`, "HU0000")
	for in, want := range map[string]string{
		"drive HU0000TEST ":     "drive XXXXXXXXXX ",
		`"name": "Jan \"1\"",`:  `"name": "XXXXXXXXX",`,
		"A harmless line":       "A harmless line",
		"HU0000 and HU0000TEST": "XXXXXX and XXXXXXXXXX",
	} {
		if got := string(r.clean([]byte(in))); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
	r.add("target")
	if got := string(r.cleanJSON([]byte("  \"target\": \"a target\",\n"))); got != "  \"target\": \"a XXXXXX\",\n" {
		t.Errorf("cleanJSON changed a name: %q", got)
	}
}

// A tape was inserted a moment ago, and the drive agent of this computer looks at it.
func TestAnotherProgramUsesTheDrive(t *testing.T) {
	const says = "Another program uses the drive"
	for _, command := range writingCommands {
		name := strings.Join(command, " ")
		f := newFakeLab(t)
		f.connect()
		f.blocks = [][]byte{[]byte("old data")}
		f.busy = 1000
		if _, err := f.do(slices.Concat(command, erase)...); !scsi.InUse(err) || errors.Is(err, scsi.ErrNoDevice) {
			t.Errorf("%s = %v, want that the drive is in use", name, err)
		}
		f.untouched(name)
		if n := strings.Count(f.out.String(), says); n != 1 {
			t.Errorf("%s says %d times that it waits:\n%s", name, n, f.out)
		}
	}

	f := newFakeLab(t)
	f.connect()
	f.busy = 5
	formats := 0
	f.inFormat = func() error {
		if formats++; formats < 3 {
			return tape.ErrInUse
		}
		return nil
	}
	f.must(append(slices.Clone(smallThroughput), erase...)...)
	if formats != 3 || !strings.Contains(f.out.String(), says) {
		t.Errorf("%d attempts to format:\n%s", formats, f.out)
	}
}

// While the command waits for the drive, somebody inserts another tape.
func TestAnotherTapeWhileTheDriveIsInUse(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.blocks = [][]byte{[]byte("old data")}
	formats := 0
	f.inFormat = func() error {
		formats++
		f.drive.remember(scsi.AttrMediumSerial, "HA9999TEST", 32)
		return tape.ErrInUse
	}
	_, err := f.do(append(slices.Clone(smallThroughput), erase...)...)
	if err == nil || !strings.Contains(err.Error(), "HA9999TEST") || formats != 1 {
		t.Errorf("%d attempts to format, and the error %v", formats, err)
	}
	f.untouched("throughput")
}
