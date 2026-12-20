package drives

import (
	"context"
	"errors"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Join returns a Source with the drives of all sources, such as those of this computer and those
// of the computers with drives (docs/drive-agent.md). A drive with the serial number of one that an
// earlier source has listed is left out. A source that cannot say anything repeats its last answer,
// so the drives of the others stay; only when none can, the error is that of all. nil stands for a
// source without drives.
func Join(sources ...Source) Source {
	var mu sync.Mutex
	last := make([][]tape.Drive, len(sources))
	return func(ctx context.Context) ([]tape.Drive, error) {
		var all []tape.Drive
		var failed []error
		asked := 0
		seen := map[string]bool{}
		for i, source := range sources {
			if source == nil {
				continue
			}
			asked++
			found, err := source(ctx)
			mu.Lock()
			if err != nil {
				failed = append(failed, err)
				found = last[i]
			} else {
				last[i] = found
			}
			mu.Unlock()
			for _, d := range found {
				if serial := d.Info().Serial; !seen[serial] {
					seen[serial] = true
					all = append(all, d)
				}
			}
		}
		if asked > 0 && len(failed) == asked {
			return nil, errors.Join(failed...)
		}
		return all, nil
	}
}
