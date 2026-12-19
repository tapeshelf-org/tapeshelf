package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// TestNotification sends a test message through a channel to the address in the
// settings, and to no other. It returns after 15 seconds at the latest. A message
// that did not get through is not an error: the result says why. One that did is
// recorded for the list of what is left to do after the setup.
func (a *App) TestNotification(ctx context.Context, channel notify.Channel) (notify.Result, error) {
	result, err := a.notifier.Test(ctx, channel)
	if err != nil || result.Status != notify.Sent {
		return result, err
	}
	return result, a.setup.SetTested(ctx, channel)
}
