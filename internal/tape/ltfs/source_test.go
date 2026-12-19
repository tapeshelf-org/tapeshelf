package ltfs

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestOneDrive(t *testing.T) {
	r := newRig(t)
	info := r.info
	var answer error
	asked := 0
	var created, finished []string
	stateDir := t.TempDir()
	for _, name := range []string{"HU1", "HU0"} {
		if err := os.Mkdir(filepath.Join(stateDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := oneDrive{device: info.Device, stateDir: stateDir, log: slog.New(slog.DiscardHandler),
		identify: func(device string) (tape.DriveInfo, error) {
			if device != "/dev/sg1" {
				t.Errorf("identify(%q)", device)
			}
			asked++
			return info, answer
		},
		create: func(c DriveConfig) (*Drive, error) {
			created = append(created, c.StateDir)
			return assemble(c, r.ltfs, r.scsi.device), nil
		},
		finishLeftover: func(_ context.Context, dir string) error {
			finished = append(finished, filepath.Base(dir))
			if len(finished) == 1 {
				return tape.ErrBusy
			}
			return ErrIndexNotWritten
		},
	}
	find := func() tape.Drive {
		t.Helper()
		found, err := s.find(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(found) == 0 {
			return nil
		}
		return found[0]
	}

	// The old LTFS has to end first, whichever drive it belonged to.
	if _, err := s.find(t.Context()); !errors.Is(err, tape.ErrBusy) || asked != 0 {
		t.Errorf("find = %v after asking the drive %d times", err, asked)
	}
	answer = tape.ErrDriveGone
	if d := find(); d != nil {
		t.Errorf("found %v without a drive", d)
	}
	if want := []string{"HU0", "HU0", "HU1"}; !slices.Equal(finished, want) {
		t.Errorf("finished %q, want %q", finished, want)
	}
	answer = tape.ErrBusy
	if _, err := s.find(t.Context()); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("find = %v", err)
	}
	answer = nil
	first := find()
	asked = 0
	if d := find(); d != first || asked != 0 {
		t.Errorf("the second find returned %v and asked the drive %d times", d, asked)
	}

	// Switched off, and on again.
	status := func(want error) {
		t.Helper()
		if _, err := first.Status(t.Context()); !errors.Is(err, want) {
			t.Errorf("Status = %v, want %v", err, want)
		}
	}
	r.scsi.set(func() { r.scsi.gone = true })
	status(tape.ErrDriveGone)
	answer = tape.ErrDriveGone
	if d := find(); d != first || asked != 1 {
		t.Errorf("find = %v after asking %d times, want the drive to stay", d, asked)
	}
	answer = nil
	r.scsi.set(func() { r.scsi.gone = false })
	if d := find(); d != first {
		t.Error("the same drive is another one after it was switched on")
	}
	status(nil)
	asked = 0
	if d := find(); d != first || asked != 0 {
		t.Error("the drive is identified again although it has answered")
	}

	// Another drive under the same name.
	r.scsi.set(func() { r.scsi.gone = true })
	status(tape.ErrDriveGone)
	info.Serial = "HU2"
	second := find()
	if second == first || second.Info().Serial != "HU2" || first.Info().Serial != "HU1" {
		t.Errorf("found %+v", second.Info())
	}
	if want := []string{filepath.Join(stateDir, "HU1"), filepath.Join(stateDir, "HU2")}; !slices.Equal(created, want) {
		t.Errorf("created drives in %q, want %q", created, want)
	}

	for _, serial := range []string{"", "..", "a/b", "a,b"} {
		s.drive, info.Serial = nil, serial
		if _, err := s.find(t.Context()); err == nil {
			t.Errorf("a drive with the serial number %q is accepted", serial)
		}
	}
}

// TestNoSuchDevice is the normal state before the drive is connected.
func TestNoSuchDevice(t *testing.T) {
	dir := t.TempDir()
	find := OneDrive(filepath.Join(dir, "sg1"), filepath.Join(dir, "state"), slog.New(slog.DiscardHandler))
	found, err := find(t.Context())
	if len(found) != 0 || runtime.GOOS == "linux" && err != nil {
		t.Errorf("find = %v, %v", found, err)
	}
}
