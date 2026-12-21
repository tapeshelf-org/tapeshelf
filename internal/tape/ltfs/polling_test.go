package ltfs

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

func TestIdleDriveIsAskedEveryTenSeconds(t *testing.T) {
	t.Parallel()
	for _, loaded := range []bool{false, true} {
		name := "empty"
		if loaded {
			name = "loaded"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t)
				if !loaded {
					r.scsi.insert(nil)
				}
				r.status() // Identify the tape before counting the small, idle questions.
				var questions atomic.Int32
				r.scsi.set(func() {
					r.scsi.onCommand = func(cdb []byte) {
						if cdb[0] == 0x00 { // TEST UNIT READY
							questions.Add(1)
						}
					}
				})
				registry, err := drives.Open(t.Context(), slog.New(slog.DiscardHandler), storetest.New(t), events.New(),
					func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.Drive}, nil })
				r.must(err)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { registry.Run(ctx); close(done) }()
				defer func() { cancel(); <-done }()
				jobtest.Settle()
				start := time.Now()
				want := func(n int32) {
					t.Helper()
					if got := questions.Load(); got != n {
						t.Fatalf("after %s: %d status questions, want %d", time.Since(start), got, n)
					}
				}
				want(1)
				for n := int32(1); n <= 3; n++ {
					time.Sleep(time.Until(start.Add(time.Duration(n)*10*time.Second - time.Second)))
					jobtest.Settle()
					want(n)
					time.Sleep(time.Until(start.Add(time.Duration(n) * 10 * time.Second)))
					jobtest.Settle()
					want(n + 1)
				}
				d, err := registry.Get("HU1")
				r.must(err)
				if d.State != drives.StateIdle || (d.Loaded != nil) != loaded {
					t.Errorf("the idle drive has %+v", d)
				}
			})
		})
	}
}

func TestEarlierCleaningsHaveNoDate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.cleanings = 7
		for range 3 {
			if st := r.status(); !st.CleanedAt.IsZero() {
				t.Fatalf("seven cleanings before this drive was known have a date: %v", st.CleanedAt)
			}
			if !r.cleanings.Known || r.cleanings.N != 7 {
				t.Fatalf("the drive's existing cleaning counter was not read: %+v", r.cleanings)
			}
			time.Sleep(5 * time.Minute)
		}
		r.scsi.set(func() { r.scsi.cleanings++ })
		if st := r.status(); !st.CleanedAt.Equal(time.Now()) {
			t.Errorf("a newly counted cleaning has date %v, want %v", st.CleanedAt, time.Now())
		}
	})
}
