package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

func none(string) bool { return false }

// sparse makes a file that takes no room.
func sparse(t *testing.T, path string, size int64) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, nil, 0o644))
	must(t, os.Truncate(path, size))
}

// slowly is a meter for a disk with a certain speed on the fake clock. The first
// read takes extra longer. It goes through the files without copying their bytes,
// which would take real time.
func slowly(bytesPerSecond float64, extra time.Duration, read *int64) meter {
	m := defaultMeter
	*read = 0
	m.read = func(fd int, p []byte) (int, error) {
		if *read == 0 {
			time.Sleep(extra)
		}
		var info unix.Stat_t
		at, err := unix.Seek(fd, 0, io.SeekCurrent)
		if err := errors.Join(err, unix.Fstat(fd, &info)); err != nil {
			return 0, err
		}
		n := min(info.Size-at, int64(len(p)))
		*read += n
		time.Sleep(time.Duration(float64(n) / bytesPerSecond * 1e9))
		_, err = unix.Seek(fd, n, io.SeekCurrent)
		return int(n), err
	}
	return m
}

func TestSpeedOfARealFile(t *testing.T) {
	root := tree(t, "small")
	must(t, os.WriteFile(root+"/large", make([]byte, 4<<20), 0o644))
	m := defaultMeter
	m.least = 1 << 20
	if speed, err := m.measure(t.Context(), root, none); err != nil || speed < 1e6 {
		t.Errorf("measure = %d, %v", speed, err)
	}
}

func TestSpeedTest(t *testing.T) {
	const mb = 1e6
	for _, tt := range []struct {
		name  string
		files map[string]int64
		speed float64
		spin  time.Duration
		want  float64 // 0: too little data
		most  int64   // that may be read
		least time.Duration
		time  time.Duration
	}{
		{name: "a gigabit network", files: map[string]int64{"a/b/c/film": 20e9}, speed: 108 * mb, want: 108 * mb, most: 2.2e9, least: 20 * time.Second, time: 20 * time.Second},
		{name: "a fast disk", files: map[string]int64{"film": 20e9}, speed: 2000 * mb, want: 2000 * mb, most: 4.1e9, least: time.Second, time: 3 * time.Second},
		{name: "a slow cloud", files: map[string]int64{"film": 20e9}, speed: 0.5 * mb, want: 0.5 * mb, most: 11 * mb, least: 20 * time.Second, time: 21 * time.Second},
		{name: "a disk that has to spin up", files: map[string]int64{"film": 20e9}, speed: 100 * mb, spin: 8 * time.Second, want: 100 * mb, most: 1.3e9, least: 20 * time.Second, time: 20 * time.Second},
		{name: "a few files", files: map[string]int64{"a": 60 * mb, "b": 60 * mb, "c": 60 * mb}, speed: 100 * mb, want: 100 * mb, most: 180 * mb, time: 2 * time.Second},
		{name: "empty", speed: 100 * mb},
		{name: "small files", files: map[string]int64{"a": 900e3, "b/c": 10}, speed: 100 * mb},
		{name: "too little", files: map[string]int64{"a": 20 * mb}, speed: 100 * mb, most: 20 * mb, time: time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for name, size := range tt.files {
				sparse(t, filepath.Join(root, name), size)
			}
			synctest.Test(t, func(t *testing.T) {
				var read int64
				start := time.Now()
				speed, err := slowly(tt.speed, tt.spin, &read).measure(t.Context(), root, none)
				took := time.Since(start)
				if tt.want == 0 {
					if !errors.Is(err, errTooLittleData) {
						t.Errorf("measure = %d, %v, want errTooLittleData", speed, err)
					}
				} else if err != nil || float64(speed) < tt.want*0.99 || float64(speed) > tt.want*1.01 {
					t.Errorf("measure = %d, %v, want about %.0f", speed, err, tt.want)
				}
				if read > tt.most || took < tt.least || took > tt.time+10*time.Millisecond {
					t.Errorf("%d bytes were read in %v, want %d in %v to %v at most", read, took, tt.most, tt.least, tt.time)
				}
			})
		})
	}
}

// What belongs to another mount, is behind a link or is not a file is not read.
func TestSpeedTestReadsOnlyItsOwnFiles(t *testing.T) {
	root := t.TempDir()
	sparse(t, root+"/outside/film", 1e9)
	sparse(t, root+"/storage/other/mount/film", 1e9)
	must(t, os.Symlink(root+"/outside/film", root+"/storage/film"))
	must(t, os.Symlink(root+"/outside", root+"/storage/folder"))
	must(t, syscall.Mkfifo(root+"/storage/pipe", 0o600))
	synctest.Test(t, func(t *testing.T) {
		var read int64
		m := slowly(1e8, 0, &read)
		if speed, err := m.measure(t.Context(), root+"/storage", func(p string) bool { return p == "other/mount" }); !errors.Is(err, errTooLittleData) || read != 0 {
			t.Errorf("measure = %d, %v after %d bytes", speed, err, read)
		}
		// A pipe that takes the place of a file must not be waited for.
		s := sample{meter: m, deadline: time.Now().Add(time.Hour), block: make([]byte, 10)}
		if err := s.add(t.Context(), root+"/storage", candidate{"pipe", 1e9}); err != nil || read != 0 {
			t.Errorf("add of a pipe = %v after %d bytes", err, read)
		}
	})
}

func TestSpeedTestEnds(t *testing.T) {
	root := t.TempDir()
	sparse(t, root+"/film", 20e9)
	synctest.Test(t, func(t *testing.T) {
		var read int64
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(3*time.Second, cancel)
		start := time.Now()
		if _, err := slowly(1e8, 0, &read).measure(ctx, root, none); !errors.Is(err, context.Canceled) || time.Since(start) > 4*time.Second {
			t.Errorf("after a cancel: %v, %v", err, time.Since(start))
		}
		if _, err := slowly(1, 0, &read).measure(t.Context(), root, none); !errors.Is(err, guard.ErrNoAnswer) {
			t.Errorf("with one block in the whole time: %v", err)
		}
		broken := defaultMeter
		broken.read = func(int, []byte) (int, error) { return 0, unix.EIO }
		if _, err := broken.measure(t.Context(), root, none); !errors.Is(err, unix.EIO) {
			t.Errorf("with a read error: %v", err)
		}
		if _, err := defaultMeter.measure(t.Context(), root+"/none", none); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("without a folder: %v", err)
		}
	})
}

func TestSearchIsLimited(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d", "e", "f/a", "g/a", "h/a"} {
		sparse(t, filepath.Join(root, name), 2e6)
	}
	later := time.Now().Add(time.Hour)
	for _, tt := range []struct {
		folders, files int
		most           int64
		deadline       time.Time
		want           int
	}{
		{100, 100, 1e9, later, 8}, {1, 100, 1e9, later, 5}, {3, 100, 1e9, later, 7}, {100, 100, 2e6, later, 5}, {100, 100, 1e9, time.Now(), 0},
	} {
		m := defaultMeter
		m.folders, m.files, m.most = tt.folders, tt.files, tt.most
		if found, err := m.find(t.Context(), root, none, tt.deadline); err != nil || len(found) != tt.want {
			t.Errorf("%+v: found %d, %v", tt, len(found), err)
		}
	}
}

// The content, the names and the times of the files stay as they are.
func TestSpeedTestChangesNothing(t *testing.T) {
	root := t.TempDir()
	must(t, os.WriteFile(root+"/film", make([]byte, 3<<20), 0o444))
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	must(t, os.Chtimes(root+"/film", old, old))
	state := func() unix.Stat_t {
		var s unix.Stat_t
		must(t, unix.Stat(root+"/film", &s))
		return s
	}
	before := state()
	m := defaultMeter
	m.least = 1
	if _, err := m.measure(t.Context(), root, none); err != nil {
		t.Fatal(err)
	}
	after := state()
	if !sameFile(before, after) {
		t.Errorf("the file was %+v and is %+v", before, after)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Errorf("the folder has %v, %v", entries, err)
	}
}
