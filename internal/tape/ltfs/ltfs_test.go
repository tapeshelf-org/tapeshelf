package ltfs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func TestNewChecksTheConfiguration(t *testing.T) {
	good := Config{Name: "/dev/sg1", StateDir: "/config/drive 1", Log: slog.New(slog.DiscardHandler)}
	if _, err := New(good); err != nil {
		t.Errorf("New(%+v) = %v", good, err)
	}
	for name, change := range map[string]func(*Config){
		"no name":                       func(c *Config) { c.Name = "" },
		"name that looks like a switch": func(c *Config) { c.Name = "-f" },
		"name with a second option":     func(c *Config) { c.Name = "/dev/sg1,eject" },
		"backend with a second option":  func(c *Config) { c.Backend = "file,eject" },
		"relative state directory":      func(c *Config) { c.StateDir = "state" },
		"state directory with a comma":  func(c *Config) { c.StateDir = "/config/a,b" },
		"no logger":                     func(c *Config) { c.Log = nil },
	} {
		c := good
		change(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: New accepted %+v", name, c)
		}
	}
}

func TestFormat(t *testing.T) {
	d, k := install(t, script{Output: "format"})
	uuid, err := d.Format(t.Context(), FormatOptions{Name: volume, Serial: "T00001", Existing: Blank})
	if err != nil {
		t.Fatal(err)
	}
	if want := recorded(t, "format", "15013I"); uuid == "" || !strings.Contains(want, uuid) {
		t.Errorf("UUID = %q, want the one in %q", uuid, want)
	}
	k.wantArgs("--device=/dev/sg1", "--tape-serial=T00001", "--volume-name="+volume)

	d.backend = "file"
	if _, err := d.Format(t.Context(), FormatOptions{Serial: "T00001", Existing: EraseEverything}); err != nil {
		t.Fatal(err)
	}
	k.wantArgs("--backend=file", "--device=/dev/sg1", "--tape-serial=T00001", "--volume-name=", "--force")
	if _, err := d.Format(t.Context(), FormatOptions{Serial: "T00001", Existing: Blank, BlockSize: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	k.wantArgs("--backend=file", "--device=/dev/sg1", "--tape-serial=T00001", "--volume-name=", "--blocksize=1048576")
}

func TestWipe(t *testing.T) {
	// 1 is what mkltfs returns for a success.
	d, k := install(t, script{Output: "wipe", Exit: 1})
	if err := d.Wipe(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.wantArgs("--device=/dev/sg1", "--wipe")

	// The same status without the message.
	d, _ = install(t, script{Output: "format-nodevice", Exit: 1})
	if err := d.Wipe(t.Context()); err == nil {
		t.Error("Wipe without a drive succeeded")
	}
}

func TestFormatRefusesBadOptions(t *testing.T) {
	d, k := install(t, script{Output: "format"})
	for name, opts := range map[string]FormatOptions{
		"nothing said about the tape": {Name: volume, Serial: "T00001"},
		"unknown statement":           {Serial: "T00001", Existing: 3},
		"whole barcode":               {Serial: "T00001L5", Existing: Blank},
		"no serial":                   {Existing: Blank},
		"line break in the name":      {Name: "a\nLTFS15024I Medium formatted successfully.", Serial: "T00001", Existing: Blank},
		"invalid UTF-8":               {Name: "\xff", Serial: "T00001", Existing: Blank},
	} {
		if _, err := d.Format(t.Context(), opts); err == nil {
			t.Errorf("%s: Format accepted %+v", name, opts)
		}
	}
	if k.pid() != 0 {
		t.Error("mkltfs ran")
	}
}

// TestFailures has the recorded failures of every program. The exit status does
// not tell them apart.
func TestFailures(t *testing.T) {
	format := func(d *Device, _ string) error {
		_, err := d.Format(t.Context(), FormatOptions{Name: volume, Serial: "T00001", Existing: Blank})
		return err
	}
	wipe := func(d *Device, _ string) error { return d.Wipe(t.Context()) }
	check := func(d *Device, _ string) error {
		_, err := d.Check(t.Context())
		return err
	}
	repair := func(d *Device, _ string) error {
		_, err := d.Repair(t.Context(), RestoreIndex)
		return err
	}
	mount := func(d *Device, dir string) error {
		_, err := d.Mount(t.Context(), MountOptions{Dir: dir})
		return err
	}
	tests := []struct {
		output  string
		exit    int
		run     func(d *Device, dir string) error
		want    error
		message string
	}{
		{"format-notblank", 16, format, tape.ErrNotBlank, "15047E"},
		{"format-protected", 16, format, tape.ErrWriteProtected, "11095E"},
		{"format-damaged", 16, format, tape.ErrMedia, "12049E"},
		{"format-notape", 8, format, tape.ErrNoTape, "12016E"},
		{"format-nodevice", 8, format, tape.ErrDriveGone, "15009E"},
		{"format-inuse", 8, format, tape.ErrInUse, "15009E"},
		{"format-inuse", 8, wipe, tape.ErrInUse, "15009E"},
		{"wipe-protected", 8, wipe, tape.ErrWriteProtected, "11095E"},
		{"check-blank", 8, check, tape.ErrNoVolume, "17168E"},
		{"check-nodevice", 8, check, tape.ErrDriveGone, "16011E"},
		{"check-needsrepair", 4, check, tape.ErrNeedsRepair, "11220E"},
		{"check-needsrepair", 4, repair, tape.ErrNeedsRepair, "11220E"},
		{"mount-blank", 1, mount, tape.ErrNoVolume, "17168E"},
		{"mount-damaged", 1, mount, tape.ErrMedia, "12049E"},
		{"mount-nodevice", 1, mount, tape.ErrDriveGone, "10004E"},
		{"mount-needsrepair", 1, mount, tape.ErrNeedsRepair, "11220E"},
	}
	for _, tt := range tests {
		t.Run(tt.output, func(t *testing.T) {
			d, k := install(t, script{Output: tt.output, Exit: tt.exit})
			err := tt.run(d, k.dir)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if tt.want == tape.ErrInUse && (errors.Is(err, tape.ErrDriveGone) || !strings.Contains(err.Error(), "another program uses the tape drive")) {
				t.Errorf("error = %v, which does not say that the drive is there", err)
			}
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("error = %#v, want an *Error", err)
			}
			if e.Status != tt.exit || !has(e.Messages, tt.message) {
				t.Errorf("status %d, messages %v; want %d and %s", e.Status, e.Messages, tt.exit, tt.message)
			}
		})
	}
}

// These causes cannot be recorded without a drive. The lines are invented after
// the text of the messages in the source of LTFS.
func TestClassify(t *testing.T) {
	tests := []struct {
		line string
		want error
	}{
		{"LTFS15009E Cannot open device '/dev/sg1' (-21710).", tape.ErrBusy},
		{"LTFS12029E Failed to test unit ready (-21720).", tape.ErrDriveGone},
		{"LTFS11298E Cannot load the tape: unsupported medium.", tape.ErrGeneration},
		{"LTFS17146E EOD of DP(1) is missing. A deep recovery operation is required.", tape.ErrNoEnd},
		{"LTFS17142E EOD of both partitions is missing.", tape.ErrNoEnd},
		{"LTFS11005E Cannot mount the volume (-1034).", tape.ErrNoEnd},
		{"LTFS11005E Cannot mount the volume (-1035).", tape.ErrNoEnd},
		{"LTFS12045E Cannot write block: backend call failed (-20400). Dropping to read-only mode.", tape.ErrMedia},
		{"LTFS11077E Cannot write: failed to write blocks to the medium (-1124).", tape.ErrNoSpace},
		// Not an error message, and a file name that looks like a code.
		{"LTFS30205I READ (0x08) returns medium error (-20300).", nil},
		{"LTFS14022E Cannot flush file data of 'photo (20300).jpg'.", nil},
		{"LTFS10001E Memory allocation failed (x).", nil},
	}
	for _, tt := range tests {
		if got := classify([]Message{parseMessage(tt.line)}); !errors.Is(got, tt.want) {
			t.Errorf("classify(%q) = %v, want %v", tt.line, got, tt.want)
		}
	}
}

// Each program says in its own words that it could not open the device. Only the number of the
// system tells why.
func TestDeviceThatCannotBeOpened(t *testing.T) {
	t.Parallel()
	for number, want := range map[string]error{"16": tape.ErrInUse, "2": tape.ErrDriveGone, "6": tape.ErrDriveGone, "19": tape.ErrDriveGone, "116": tape.ErrDriveGone} {
		for _, says := range []string{"LTFS15009E Cannot open device '/dev/sg1' (-21711).", "LTFS16011E Cannot open device '/dev/sg1' (-21711).", "LTFS10004E Cannot open device '/dev/sg1' (-21711)."} {
			got := classify([]Message{
				parseMessage("LTFS30209I Opening a device through sg-ibmtape driver (/dev/sg1)."),
				parseMessage("LTFS30210I Cannot open device: failed to open /dev/sg1 (" + number + ")."),
				parseMessage("LTFS12012E Cannot open device: failed backend open call."),
				parseMessage(says),
			})
			if !errors.Is(got, want) || errors.Is(got, tape.ErrDriveGone) != (want == tape.ErrDriveGone) {
				t.Errorf("%s with the number %s: %v, want %v", says, number, got, want)
			}
		}
	}
}

func TestUnknownFailure(t *testing.T) {
	d, _ := install(t, script{Text: "ltfsck: error while loading shared libraries\n", Exit: 127})
	_, err := d.Check(t.Context())
	var e *Error
	if !errors.As(err, &e) || e.Err != nil || e.Status != 127 || !strings.Contains(err.Error(), "shared libraries") {
		t.Errorf("error = %v, want exit status 127 and the output", err)
	}
	// Success needs the message as well as the exit status.
	d, _ = install(t, script{Text: "done\n"})
	if _, err := d.Format(t.Context(), FormatOptions{Serial: "T00001", Existing: Blank}); !errors.As(err, &e) {
		t.Errorf("Format without a message of success = %v", err)
	}
	if _, err := d.Repair(t.Context(), RestoreIndex); !errors.As(err, &e) {
		t.Errorf("Repair without a message of success = %v", err)
	}
	if _, err := d.Check(t.Context()); err == nil {
		t.Error("Check without a list of indexes succeeded")
	}
}

func TestProgramsAreNotInstalled(t *testing.T) {
	d, k := install(t, script{})
	t.Setenv("PATH", t.TempDir())
	_, format := d.Format(t.Context(), FormatOptions{Serial: "T00001", Existing: Blank})
	_, check := d.Check(t.Context())
	_, mount := d.Mount(t.Context(), MountOptions{Dir: k.dir})
	for _, err := range []error{format, check, mount} {
		if !errors.Is(err, ErrNotInstalled) {
			t.Errorf("error = %v, want ErrNotInstalled", err)
		}
	}
}

func TestCheck(t *testing.T) {
	d, k := install(t, script{Output: "check"})
	got, err := d.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	k.wantArgs("--list-rollback-points", "/dev/sg1")
	if got.Serial != "T00001" || !strings.Contains(recorded(t, "check", "16025I"), got.UUID) || got.UUID == "" {
		t.Errorf("Check = %+v", got)
	}
	var positions []tape.Position
	for _, i := range got.Indexes {
		positions = append(positions, i.Position)
		if i.Generation != 1 || i.Time.Format(time.DateOnly) != "2026-12-19" {
			t.Errorf("index = %+v", i)
		}
	}
	if want := []tape.Position{{Partition: "a", Block: 5}, {Partition: "b", Block: 5}}; !slices.Equal(positions, want) {
		t.Errorf("positions = %v, want %v", positions, want)
	}

	// The caller learns which tape needs the repair.
	k.play(script{Output: "check-needsrepair", Exit: 4})
	if got, err := d.Check(t.Context()); got.Serial != "T00001" || !errors.Is(err, tape.ErrNeedsRepair) {
		t.Errorf("Check = %+v, %v; want T00001 and ErrNeedsRepair", got, err)
	}
}

func TestRepair(t *testing.T) {
	d, k := install(t, script{Output: "repair", Exit: 1})
	if repaired, err := d.Repair(t.Context(), RestoreIndex); !repaired || err != nil {
		t.Errorf("Repair = %t, %v", repaired, err)
	}
	k.wantArgs("/dev/sg1")

	k.play(script{Output: "repair-nothing", Exit: 1})
	if repaired, err := d.Repair(t.Context(), KeepLostBlocks); repaired || err != nil {
		t.Errorf("Repair of a good volume = %t, %v", repaired, err)
	}
	k.wantArgs("--full-recovery", "/dev/sg1")
	if _, err := d.Repair(t.Context(), FindEnd); err != nil {
		t.Error(err)
	}
	k.wantArgs("--deep-recovery", "/dev/sg1")

	k.play(script{})
	if _, err := d.Repair(t.Context(), 0); err == nil || k.pid() != 0 {
		t.Errorf("Repair without a mode = %v", err)
	}
}

func TestInterruption(t *testing.T) {
	format := func(ctx context.Context, d *Device) error {
		_, err := d.Format(ctx, FormatOptions{Serial: "T00001", Existing: Blank})
		return err
	}
	repair := func(ctx context.Context, d *Device) error {
		_, err := d.Repair(ctx, RestoreIndex)
		return err
	}
	tests := []struct {
		name   string
		script script
		run    func(context.Context, *Device) error
		want   bool // an error
	}{
		{"mkltfs", script{Output: "format-cancelled", Exit: 32, Until: "15011I"}, format, true},
		{"ltfsck", script{Output: "repair-cancelled", Exit: 4, Until: "16014I"}, repair, true},
		{"mkltfs too late", script{Output: "format", Until: "15013I"}, format, false},
		{"ltfsck too late", script{Output: "repair", Exit: 1, Until: "17259I"}, repair, false},
		{"mount", script{Output: "mount-cancelled", Exit: 1, Until: "11005I"}, func(ctx context.Context, d *Device) error {
			_, err := d.Mount(ctx, MountOptions{Dir: filepath.Join(d.stateDir, "mnt")})
			return err
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, k := install(t, tt.script)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() { k.waitForPid(); cancel() }()
			err := tt.run(ctx, d)
			if tt.want != errors.Is(err, context.Canceled) || !tt.want && err != nil {
				t.Errorf("error = %v, want an interruption: %t", err, tt.want)
			}
			if err := syscall.Kill(k.pid(), 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("the program still runs: %v", err)
			}
		})
	}

	t.Run("before the start", func(t *testing.T) {
		d, k := install(t, script{Output: "format"})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := format(ctx, d); !errors.Is(err, context.Canceled) || k.pid() != 0 {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		d, _ := install(t, script{Output: "format-cancelled", Exit: 32, Until: "15011I"})
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if err := format(ctx, d); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want a deadline error", err)
		}
	})
}

// Something else ends a program that runs to its end otherwise. That is no failure of the tape, unless
// the program has named one before.
func TestProgramThatSomethingElseEnds(t *testing.T) {
	format := func(ctx context.Context, d *Device) error {
		_, err := d.Format(ctx, FormatOptions{Serial: "T00001", Existing: Blank})
		return err
	}
	check := func(ctx context.Context, d *Device) error {
		_, err := d.Check(ctx)
		return err
	}
	repair := func(ctx context.Context, d *Device) error { // a mount can begin with one
		_, err := d.Repair(ctx, RestoreIndex)
		return err
	}
	wipe := func(ctx context.Context, d *Device) error { return d.Wipe(ctx) }
	for _, tt := range []struct {
		name   string
		script script
		signal syscall.Signal
		run    func(context.Context, *Device) error
		want   error
	}{
		{"format asked to end", script{Output: "format-cancelled", Exit: 32, Until: "15011I"}, syscall.SIGTERM, format, tape.ErrProgramEnded},
		{"format killed", script{Output: "format", Until: "15011I"}, syscall.SIGKILL, format, tape.ErrProgramEnded},
		{"format killed after it found damage", script{Output: "format-damaged", Exit: 16, Until: "12049E"}, syscall.SIGKILL, format, tape.ErrMedia},
		{"wipe killed", script{Output: "wipe", Exit: 1, Until: "17071I"}, syscall.SIGKILL, wipe, tape.ErrProgramEnded},
		{"check killed", script{Output: "check", Until: "11005I"}, syscall.SIGKILL, check, tape.ErrProgramEnded},
		{"repair asked to end", script{Output: "repair-cancelled", Exit: 4, Until: "16014I"}, syscall.SIGTERM, repair, tape.ErrProgramEnded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, k := install(t, tt.script)
			sent := make(chan struct{})
			go func() { defer close(sent); k.waitForPid(); k.signal(tt.signal) }()
			err := tt.run(t.Context(), d)
			<-sent
			if !errors.Is(err, tt.want) || errors.Is(err, tape.ErrDriveGone) != (tt.want == tape.ErrProgramEnded) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if strings.Contains(err.Error(), tape.ErrDriveGone.Error()) {
				t.Errorf("%q says that the drive is gone", err)
			}
		})
	}
}

// A program that does not react to SIGTERM is killed only while it cannot have
// written to the tape.
func TestProgramThatIgnoresSIGTERM(t *testing.T) {
	d, k := install(t, script{Output: "format-notape", Deaf: true})
	d.patience = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { k.waitForPid(); cancel() }()
	if _, err := d.Format(ctx, FormatOptions{Serial: "T00001", Existing: Blank}); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}

	k.play(script{Output: "format-protected", Deaf: true}) // has come to 15010I
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	go func() { k.waitForPid(); cancel() }()
	done := make(chan error)
	go func() {
		_, err := d.Format(ctx, FormatOptions{Serial: "T00001", Existing: Blank})
		done <- err
	}()
	k.waitForLog("may be writing to the tape")
	select {
	case err := <-done:
		t.Fatalf("Format gave up: %v", err)
	default:
	}
	k.kill()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v", err)
	}
}

func TestMessagesAreLogged(t *testing.T) {
	long := strings.Repeat("x", maxLine+10)
	d, k := install(t, script{Text: "LTFS15000I Starting\r\n5c LTFS11095E Cannot format \"Żółw\"\nLTFS13014W \xff\nLTFS39805W The timeout table is not configured: SCSI OP code 0x4d. Use the default timeout.\n\nfuse: odd\n" + long + "\nno line end", Exit: 16})
	_, err := d.Format(t.Context(), FormatOptions{Serial: "T00001", Existing: Blank})
	if !errors.Is(err, tape.ErrWriteProtected) {
		t.Errorf("error = %v", err)
	}
	type entry struct {
		Level, Msg, Program, Device string
		ID                          string `json:"ltfs_message"`
	}
	var got []entry
	timeouts := false // it comes all the time, and means nothing
	for line := range strings.Lines(k.log.String()) {
		var e entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		timeouts = timeouts || e.ID == noTimeouts && e.Level == "DEBUG"
		if e.Program == "mkltfs" && e.Level != "DEBUG" && len(e.Msg) < 100 {
			got = append(got, e)
		}
	}
	want := []entry{
		{"INFO", "Starting", "mkltfs", "/dev/sg1", "15000I"},
		{"ERROR", `Cannot format "Żółw"`, "mkltfs", "/dev/sg1", "11095E"},
		{"WARN", "\uFFFD", "mkltfs", "/dev/sg1", "13014W"},
		{"WARN", "fuse: odd", "mkltfs", "/dev/sg1", ""},
		{"WARN", "no line end", "mkltfs", "/dev/sg1", ""},
	}
	if !slices.Equal(got, want) {
		t.Errorf("log\n got %+v\nwant %+v", got, want)
	}
	if !timeouts {
		t.Error("the message about the timeout table is not in the log for debugging")
	}
}

// recorded returns the message with this ID from a recording.
func recorded(t *testing.T, name, id string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(content)) {
		if m := parseMessage(strings.TrimSpace(line)); m.ID == id {
			return m.Text
		}
	}
	t.Fatalf("%s has no message %s", name, id)
	return ""
}
