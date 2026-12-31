package events

import (
	"context"
	"time"
)

// KeepLooking calls look now, after each event that matters, when something comes from wake, and
// at the latest when the time has passed that look returned. It returns soon after ctx has ended.
//
// wake must have room for one, so that nothing is missed that comes while look runs.
func (b *Bus) KeepLooking(ctx context.Context, wake chan struct{}, matters func(Event) bool, look func(context.Context) time.Duration) {
	defer b.Wake(ctx, wake, matters)()
	for ctx.Err() == nil {
		// This clock does not jump when the time of the computer is set.
		timer := time.NewTimer(look(ctx))
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Wake sends on wake after each event from now on that matters, until ctx has ended. It never
// waits for wake. The function that it returns waits until it has ended.
func (b *Bus) Wake(ctx context.Context, wake chan<- struct{}, matters func(Event) bool) (wait func()) {
	sub, ended := b.Subscribe(), make(chan struct{})
	go func() {
		defer close(ended)
		defer func() { sub.Close() }()
		for {
			select {
			case <-ctx.Done():
				return
			case m, open := <-sub.C:
				if !open { // it was too slow, so it has missed something
					sub = b.Subscribe()
				} else if !matters(m.Event) {
					continue
				}
				select {
				case wake <- struct{}{}:
				default: // somebody will look already
				}
			}
		}
	}()
	return func() { <-ended }
}
