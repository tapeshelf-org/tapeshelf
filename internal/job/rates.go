package job

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Pass is the work of one kind of job with the data of a tape, such as the step write of a
// copy. How fast it is depends on both: a copy does not have to wait for the NAS.
type Pass struct{ Kind, Step string }

const (
	// A step that was shorter says more about how the drive starts than about its speed.
	ratedStep = time.Minute
	// The speed is the middle one of so many steps, so a single slow night does not count.
	ratedSteps = 5
	// ratesRead is how many steps are looked at for all passes together.
	ratesRead = 100
)

// Rates returns how fast a drive was lately, in bytes per second. A pass that nobody has
// measured is missing.
func (e *Engine) Rates(ctx context.Context, drive string) (map[Pass]int64, error) {
	rows, err := e.store.Read().ListStepRates(ctx, gen.ListStepRatesParams{Drive: drive, MinSeconds: int64(ratedStep.Seconds()), Limit: ratesRead})
	if err != nil {
		return nil, fmt.Errorf("read how fast the drive %s was: %w", drive, err)
	}
	last := map[Pass][]int64{}
	for _, r := range rows {
		if p := (Pass{r.Kind, r.Name}); len(last[p]) < ratedSteps {
			last[p] = append(last[p], r.Rate)
		}
	}
	rates := map[Pass]int64{}
	for p, all := range last {
		slices.Sort(all)
		rates[p] = all[len(all)/2]
	}
	return rates, nil
}
