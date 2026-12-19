package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// TestNotification sends a test message through a channel to the address in the
// settings, and to no other. It returns after 15 seconds at the latest. A message
// that did not get through is not an error: the result says why.
func (a *App) TestNotification(ctx context.Context, channel notify.Channel) (notify.Result, error) {
	return a.notifier.Test(ctx, channel)
}
