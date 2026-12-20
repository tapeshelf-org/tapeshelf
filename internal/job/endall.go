package job

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// EndAll cancels every unfinished job of a catalog that no engine uses, and returns their
// numbers. It is for a catalog that comes from a tape: those jobs were at work in a process
// that is gone, with a tape that may be anywhere. why goes into their logs.
//
// The kinds of the jobs are not asked, so whoever calls this gives up what the jobs have
// reserved. What they have left on the NAS is cleaned up when an engine starts.
func EndAll(ctx context.Context, st *store.Store, why string) (ended []int64, err error) {
	e := &Engine{store: st, bus: events.New()}
	err = e.change(ctx, func(c *change) error {
		ended = nil
		for _, j := range slices.Clone(c.jobs) {
			j.Cancelling = 0
			if err := c.log(j.ID, "%s", why); err != nil {
				return err
			}
			if err := c.cancel(j); err != nil {
				return err
			}
			ended = append(ended, j.ID)
		}
		return nil
	})
	return ended, err
}
