package lab

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// used returns the size of everything below a directory.
func used(t *testing.T, dir string) int64 {
	t.Helper()
	s := &space{dir: dir}
	if err := s.count(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return s.used
}

func TestSpace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		free, looks := 10*gb, 0
		ctx, stop := context.WithCancelCause(t.Context())
		s := &space{dir: "/trial", limit: 2 * gb, reserve: 5 * gb, hint: " (hint)", stop: stop,
			free: func(string) (int64, error) { looks++; return free, nil }}
		for range 1000 {
			if err := s.take(1e6); err != nil {
				t.Fatal(err)
			}
		}
		if looks > 20 {
			t.Errorf("1000 writes looked at the disk %d times", looks)
		}
		if left, err := s.left(); left != 1*gb || err != nil {
			t.Errorf("left = %d, %v, want 1 GB", left, err)
		}

		// Another program fills the disk. No more than checkBytes get past that.
		free = 5 * gb
		taken := int64(0)
		var err error
		for err == nil {
			if err = s.take(1e6); err == nil {
				taken += 1e6
			}
		}
		if !errors.Is(err, errSpace) || !strings.Contains(err.Error(), "5GB must stay free") || taken > checkBytes {
			t.Errorf("take = %v after %d bytes", err, taken)
		}
		if !errors.Is(context.Cause(ctx), errSpace) {
			t.Errorf("the command goes on: %v", context.Cause(ctx))
		}
		// A slow writer looks every second.
		free = 100 * gb
		if err := s.take(1); err != nil {
			t.Fatal(err)
		}
		free = 0
		time.Sleep(checkTime)
		if err := s.take(1); !errors.Is(err, errSpace) {
			t.Errorf("take = %v on a full disk", err)
		}

		// The limit holds to the byte.
		free = 100 * gb
		s.used = 0
		if err := s.take(2 * gb); err != nil {
			t.Error(err)
		}
		if err := s.take(1); !errors.Is(err, errSpace) || !strings.Contains(err.Error(), "/trial may hold 2GB, and this is reached (hint)") {
			t.Errorf("take = %v at the limit", err)
		}

		var tape *space
		if err := errors.Join(tape.take(1e15), tape.count()); err != nil {
			t.Errorf("a tape has no limit here: %v", err)
		}
	})
}

// writers are the commands that write files, so that each would go beyond 10 MB.
var writers = [][]string{
	{"roundtrip", "--total", "30MB", "--file-size", "3MB"},
	{"throughput", "--rates", "20,20", "--buffers", "4MB", "--case-size", "8MB"},
	{"throughput", "--raw", "--rates", "20", "--buffers", "4MB", "--case-size", "30MB"},
	{"powercut", "write", "--file-size", "3MB"},
	{"sgio", "--rate", "20", "--buffer", "4MB", "--file-size", "2MB", "--phase", "2s"},
}

func TestDirectoriesHaveALimit(t *testing.T) {
	const limit = 10e6
	for _, command := range writers {
		for _, option := range []string{"--dir", "--ltfs-dir"} {
			if option == "--ltfs-dir" && slices.Contains(command, "--raw") {
				continue
			}
			f := newFakeLab(t)
			trial := filepath.Join(t.TempDir(), "trial")
			// Some commands see beforehand that it does not fit, and the others stop.
			_, err := f.do(slices.Concat(command, []string{option, trial, "--limit", "10MB"})...)
			name := strings.Join(command, " ") + " " + option
			if size := used(t, trial); size > limit {
				t.Errorf("%s wrote %s", name, formatSize(size))
			}
			if command[0] == "roundtrip" || command[0] == "sgio" {
				if !errors.Is(err, errSpace) || !strings.Contains(err.Error(), "may hold 10MB") {
					t.Errorf("%s = %v", name, err)
				}
			} else if err != nil && !errors.Is(err, errSpace) {
				t.Errorf("%s = %v", name, err)
			}
			if f.drive.held {
				t.Errorf("%s left the tape mounted", name)
			}

			// What is there already counts too.
			if command[0] == "roundtrip" {
				tape := filepath.Join(trial, "tape")
				if err := errors.Join(os.RemoveAll(tape), os.Mkdir(tape, 0o755), os.WriteFile(filepath.Join(tape, "old"), make([]byte, 8e6), 0o644)); err != nil {
					t.Fatal(err)
				}
				if _, err := f.do(slices.Concat(command, []string{option, trial, "--limit", "10MB", "--append"})...); !errors.Is(err, errSpace) {
					t.Errorf("%s --append = %v", name, err)
				}
				if size := used(t, trial); size > limit {
					t.Errorf("%s --append wrote %s", name, formatSize(size))
				}
			}
		}
	}
}

func TestDirectoriesLeaveTheDiskFree(t *testing.T) {
	for _, command := range writers {
		f := newFakeLab(t)
		trial := filepath.Join(t.TempDir(), "trial")
		disk := freeBesideDirectory + int64(10e6)
		f.freeSpace = func(string) (int64, error) {
			s := &space{dir: trial}
			_ = s.count() // the directory does not exist at first
			return disk - s.used, nil
		}
		_, err := f.do(slices.Concat(command, []string{"--dir", trial})...)
		if size := used(t, trial); size > 10e6 {
			t.Errorf("%q left only %s", command, formatSize(disk-size))
		}
		if err != nil && !errors.Is(err, errSpace) && !strings.Contains(err.Error(), "no case is left") {
			t.Errorf("%q = %v", command, err)
		}

		// A disk that is nearly full gets nothing.
		f.freeSpace = func(string) (int64, error) { return 900e6, nil }
		trial = filepath.Join(t.TempDir(), "trial")
		if dir, err := f.do(slices.Concat(command, []string{"--dir", trial})...); !errors.Is(err, errSpace) || dir != "" || used(t, trial) != 0 {
			t.Errorf("%q on a full disk = %v, report %q", command, err, dir)
		}
	}
}

// Another program fills the disk of the NAS while a tape is written. The command
// ends in order, and the report says why.
func TestFullDiskDuringAMeasurement(t *testing.T) {
	for _, command := range [][]string{
		{"throughput", "--rates", "10", "--buffers", "4MB", "--case-size", "100MB"},
		{"powercut", "write", "--rate", "5", "--file-size", "2MB"},
		{"sgio", "--rate", "2", "--buffer", "4MB", "--file-size", "1MB"},
	} {
		f := newFakeLab(t)
		f.connect()
		var begin time.Time
		f.freeSpace = func(string) (int64, error) {
			if begin.IsZero() {
				begin = time.Now()
			}
			if time.Since(begin) > 4*time.Second {
				return 999e6, nil
			}
			return 2 * gb, nil
		}
		dir, err := f.do(slices.Concat(command, erase)...)
		if !errors.Is(err, errSpace) {
			t.Errorf("%s = %v", command[0], err)
		}
		if f.drive.held {
			t.Errorf("%s left the tape mounted", command[0])
		}
		r := readReport(t, dir, &map[string]any{})
		if r.Status != failed || !strings.Contains(r.Error, "1GB must stay free") || r.Finished == nil || r.Finished.Sub(r.Started) > 10*time.Second {
			t.Errorf("%s: status %s, error %q, from %s to %s", command[0], r.Status, r.Error, r.Started, r.Finished)
		}
	}
}

// A program that repeats a message for ever, or a table without an end, must not
// fill the disk.
func TestReportsHaveALimit(t *testing.T) {
	for _, kind := range []string{"messages", "table", "journal", "recordings"} {
		f := newFakeLab(t)
		ctx, r, err := f.newReport(t.Context(), "test", "", nil, func() string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		const limit = 20_000
		r.space.limit = limit
		if err := r.messages.shared.secretsKnown(); err != nil {
			t.Fatal(err)
		}
		table, err := r.table("table.csv", "text")
		if err != nil {
			t.Fatal(err)
		}
		file, err := r.create(logName)
		if err != nil {
			t.Fatal(err)
		}
		j := &journal{f: file, space: r.space, begin: time.Now()}
		recorded := t.TempDir()
		if err := os.WriteFile(filepath.Join(recorded, "1.json"), []byte(`{"cdb": ""}`+strings.Repeat(" ", 100)), 0o644); err != nil {
			t.Fatal(err)
		}
		var last error
		for i := range 1000 {
			switch kind {
			case "messages":
				slog.New(r.messages).Info(strings.Repeat("x", 100))
			case "table":
				last = table.add(strings.Repeat("x", 100))
			case "journal":
				last = j.add(record{Event: evProgress, File: strings.Repeat("x", 100)})
			case "recordings":
				_, last = r.saveRecordings(recorded, filepath.Join(r.dir, "scsi-"+strings.Repeat("i", i+1)[:min(i+1, 200)]))
			}
			if ctx.Err() != nil || last != nil {
				break
			}
		}
		if kind != "messages" && !errors.Is(last, errSpace) {
			t.Errorf("%s: %v", kind, last)
		}
		if err := errors.Join(table.close(), file.Close()); err != nil {
			t.Error(err)
		}
		if err := r.finish(ctx, nil); !errors.Is(err, errSpace) {
			t.Errorf("%s: finish = %v", kind, err)
		}
		if size := used(t, r.dir); size > limit+10_000 {
			t.Errorf("%s: the report has %d bytes", kind, size)
		}
		if got := readReport(t, r.dir, nil); got.Status != failed || !strings.Contains(got.Error, "may hold") {
			t.Errorf("%s: %+v", kind, got)
		}
	}
}
