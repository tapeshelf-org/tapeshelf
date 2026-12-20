package preview

import (
	"context"
	"os"
	"runtime"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// Slots is how many programs may make pictures at the same time, whether of photos or of
// entries. Whoever has waited the longest is next. nil means that there is no limit.
type Slots chan struct{}

// mostAtOnce is for a computer with many processors. Each program can need about 300 MB for a
// large picture, and the memory belongs to others too.
const mostAtOnce = 8

// AtOnce returns how many slots there should be for the setting TAPESHELF_PREVIEW_WORKERS. If
// the user has set it, it is for everything together. Otherwise there is one for each processor:
// a photo has to be read from the NAS first, so not more than the default of those are made at
// once, but what the exporters have sent is on the disk with the catalog and small.
func AtOnce(workers config.Setting[int]) int {
	if workers.Source != config.FromDefault {
		return workers.Value
	}
	return max(workers.Value, min(runtime.GOMAXPROCS(0), mostAtOnce))
}

// run is the function run for a program that makes a picture. The time limit begins when it
// has its slot.
func (t Tools) run(ctx context.Context, limit time.Duration, most int64, file *os.File, env []string, name string, args ...string) ([]byte, error) {
	if t.Slots != nil {
		select {
		case t.Slots <- struct{}{}:
			defer func() { <-t.Slots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return run(ctx, limit, most, file, env, name, args...)
}
