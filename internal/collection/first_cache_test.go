package collection

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func TestFirstPlanDuringScan(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		took     time.Duration
		scanning bool
		keep     bool
	}{
		{"slow", time.Second, true, true},
		{"just above the slow threshold", 200*time.Millisecond + time.Nanosecond, true, true},
		{"quick", 200 * time.Millisecond, true, false},
		{"scan ended", time.Second, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c := &Collections{store: storetest.New(t)}
				// The scan has removed what used to need two tapes. Seed its previous
				// slow plan without making a large catalog just to slow the planner down.
				key := firstKey{row: catalog.Collection{ID: 1, Kind: string(Archive)}, scan: 1, files: 1}
				key.row.Statistics.WaitingFiles, key.row.Statistics.WaitingBytes = 2, 200
				before := firstTapes{tapes: 2, writes: 200}
				began := time.Now()
				time.Sleep(tt.took)
				c.first.made = map[int64]madeFirst{1: {key, planned{time.Now(), time.Since(began)}, before}}
				in := firstInput{key: key, scanning: tt.scanning, plan: plan.Input{Capacity: 1000}}
				in.key.row.Statistics = catalog.Statistics{}
				in.key.scan, in.key.files = 2, 2
				want := func(when string, expected firstTapes) {
					t.Helper()
					got, err := c.firstTapes(t.Context(), in)
					if err != nil || got != expected {
						t.Fatalf("%s: plan %+v, %v; want %+v", when, got, err, expected)
					}
				}
				if tt.keep {
					want("during the scan", before)
					time.Sleep(50*tt.took - time.Nanosecond)
					want("just before 50 times the planning duration", before)
					time.Sleep(time.Nanosecond)
				}
				want("must recompute", firstTapes{})
				if made := c.first.made[1]; made.key != in.key || made.at != time.Now() {
					t.Errorf("the fresh plan was not cached with the current scan: %+v", made)
				}
			})
		})
	}
}
