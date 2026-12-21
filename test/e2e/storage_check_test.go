package e2e

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// Exercise server.Run, rather than calling FirstStorageCheck by hand. A tiny file makes
// each automatic measurement finish with TooLittleData, without reading gigabytes in CI.
// A waiting job exposes the unmeasured state of a new process before another check can run.
func TestStorageIsCheckedOncePerServerStart(t *testing.T) {
	play(t, setup{env: []string{"TAPESHELF_SCAN_AT=off"}}, func(t *testing.T, s *scenario) {
		s.nas.write("games/one/file", []byte("too small for a speed sample"))
		games := s.collect("Games", collection.Archive, "games")
		s.scan()
		speed := func() api.MountSpeed {
			t.Helper()
			mounts := get[[]api.Mount](s, "/api/v1/storage/mounts")
			if len(mounts) != 1 || mounts[0].Path != s.nas.root {
				t.Fatalf("mounts: %+v", mounts)
			}
			return mounts[0].Speed
		}
		measuredOnce := func() time.Time {
			t.Helper()
			s.pass(3 * time.Second)
			before := speed()
			if before.State != storage.TooLittleData || before.MeasuredAt == nil {
				t.Fatalf("the startup check did not run: %+v", before)
			}
			s.pass(10 * time.Second)
			for range 2 {
				after := speed() // looking at storage never starts another measurement
				if after.State != before.State || after.MeasuredAt == nil || !after.MeasuredAt.Equal(*before.MeasuredAt) {
					t.Fatalf("another startup measurement: before %+v, after %+v", before, after)
				}
			}
			return *before.MeasuredAt
		}
		// The initial, empty NAS had no mount to measure. Start with a file in place now.
		s.restart()
		first := measuredOnce()
		s.restart()
		second := measuredOnce()
		if !second.After(first) {
			t.Errorf("the restart kept the previous result: %s, then %s", first, second)
		}

		id := s.archive(games)
		s.wait(id, "waiting") // no blank tape
		s.restart()
		s.pass(3 * time.Second)
		if got := speed(); got.State != storage.NotMeasured || got.MeasuredAt != nil || got.BytesPerSecond != nil {
			t.Errorf("the waiting job should leave storage unmeasured after restart: %+v", got)
		}
		s.tell(id, "cancel")
		s.wait(id, "cancelled")
		s.pass(10 * time.Second)
		if got := speed(); got.State != storage.NotMeasured {
			t.Errorf("the startup check was postponed until after the job: %+v", got)
		}
	})
}
