package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
)

func small() diskMeter {
	return diskMeter{part: 4 << 20, limit: 30 * time.Second, block: 256 << 10, sync: 1 << 20}
}

func left(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestDiskSpeed(t *testing.T) {
	dir := t.TempDir()
	write, read, err := small().measure(t.Context(), dir)
	if err != nil || write <= 0 || read <= 0 {
		t.Errorf("%d, %d, %v", write, read, err)
	}
	if found := left(t, dir); len(found) > 0 {
		t.Errorf("left behind: %q", found)
	}
}

// The file has no name while it is written, so nothing is left of it when the process is killed.
// Only a file that is empty can keep its name, and the next test removes it.
func TestDiskSpeedAfterACrash(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "tapeshelf-speed-1.tmp")
	spool := filepath.Join(dir, "tapeshelf-write-1.tmp")
	for _, name := range []string{old, spool} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := trialFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if found := left(t, dir); len(found) != 1 || found[0] != spool {
		t.Errorf("before the first byte is written, there is %q", found)
	}
}

func TestDiskSpeedWithoutRoom(t *testing.T) {
	dir := t.TempDir()
	m := small()
	m.reserve = 1 << 60
	if _, _, err := m.measure(t.Context(), dir); !errors.Is(err, errTooLittleRoom) {
		t.Error(err)
	}
	if _, _, err := small().measure(t.Context(), filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errBusy)
	if _, _, err := small().measure(ctx, dir); !errors.Is(err, errBusy) {
		t.Error(err)
	}
	if found := left(t, dir); len(found) > 0 {
		t.Errorf("left behind: %q", found)
	}
}

// A test of the staging folder, as the page sees it: it waits for nobody twice, gives way to a
// job, and is forgotten for another disk.
func TestCheckStaging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(nil)
		var tests, jobs atomic.Int64
		result := error(nil)
		n.trial = func(ctx context.Context, folder string) (int64, int64, error) {
			tests.Add(1)
			if folder != "/staging" {
				t.Error(folder)
			}
			select {
			case <-time.After(8 * time.Second):
				return 190e6, 210e6, result
			case <-ctx.Done():
				return 0, 0, context.Cause(ctx)
			}
		}
		busy := func(context.Context) bool { return jobs.Load() > 0 }
		changes := n.Bus.Subscribe()
		defer changes.Close()
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { n.Run(ctx); close(ended) }()

		o := OwnFolder{Path: "/staging", State: Available, Disk: "device sdb"}
		want := func(state SpeedState, read int64) {
			t.Helper()
			synctest.Wait()
			if s := n.StagingSpeed(o); s.State != state || s.Read != read || read > 0 && s.Write != 190e6 {
				t.Errorf("%+v, want %s and %d", s, state, read)
			}
		}
		want(NotMeasured, 0)
		n.CheckStaging(o, busy)
		n.CheckStaging(o, busy)
		want(Measuring, 0)
		time.Sleep(8 * time.Second)
		want(Measured, 210e6)
		if tests.Load() != 1 {
			t.Errorf("%d tests", tests.Load())
		}
		for range 3 { // it waits, it runs, it is done
			if m := <-changes.C; m.Event != (events.BufferUpdated{}) {
				t.Errorf("%+v", m)
			}
		}

		// A job begins in the middle. The last result stays.
		n.CheckStaging(o, busy)
		time.Sleep(2 * time.Second)
		want(Measuring, 210e6)
		jobs.Store(1)
		time.Sleep(busyEvery)
		want(Measured, 210e6)
		if tests.Load() != 2 {
			t.Errorf("%d tests", tests.Load())
		}
		jobs.Store(0)

		for err, state := range map[error]SpeedState{errTooLittleRoom: TooLittleRoom, errors.New("input/output error"): Failed} {
			result = err
			n.CheckStaging(o, busy)
			time.Sleep(8 * time.Second)
			synctest.Wait()
			if s := n.StagingSpeed(o); s.State != state {
				t.Errorf("after “%v”: %+v", err, s)
			}
		}

		o.Disk = "device sdc"
		want(NotMeasured, 0)
		jobs.Store(1)
		n.CheckStaging(o, busy)
		want(NotMeasured, 0)

		jobs.Store(0)
		n.CheckStaging(o, busy)
		synctest.Wait()
		cancel() // the server stops in the middle of a test
		<-ended
	})
}

// The two steps share the product's total limits, including the default used by New.
func TestDiskSpeedLimits(t *testing.T) {
	t.Parallel()
	m := defaultDiskMeter
	if bytes := 2 * m.part; m.part <= 0 || bytes > 1e9 {
		t.Errorf("the measurement writes %d bytes, want at most 1 GB", bytes)
	}
	if took := 2 * m.limit; m.limit <= 0 || took > 10*time.Second {
		t.Errorf("the measurement allows %s, want at most 10 seconds", took)
	}
}
