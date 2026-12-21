package app

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
)

// TestNotification sends a test message through a channel to the address in the
// settings, and to no other. It returns after 15 seconds at the latest. A message
// that did not get through is not an error: the result says why. One that did is
// recorded for the list of what is left to do after the setup.
func (a *App) TestNotification(ctx context.Context, channel notify.Channel) (notify.Result, error) {
	result, err := a.notifier.Test(ctx, channel)
	if err == nil {
		err = notices.Remember(ctx, a.store, notify.TestTitle, []notify.Result{result})
	}
	if err != nil || result.Status != notify.Sent {
		return result, err
	}
	return result, a.setup.SetTested(ctx, channel)
}

// LastMessages returns the last message that each channel was given, and what became of it.
func (a *App) LastMessages(ctx context.Context) ([]notices.Last, error) {
	return notices.LastOf(ctx, a.store)
}

// Messages is what a channel tells somebody, in the order of the settings.
type Messages struct {
	Channel notify.Channel
	Events  []config.NotifyEvent
	// Longer is how long a job has to take for config.EventJobFinished: a shorter one is not
	// told.
	Longer time.Duration
}

// Messages returns what each channel gets that is set up. Without one, nobody is told anything.
func (a *App) Messages(ctx context.Context) ([]Messages, error) {
	if a.notifier == nil { // as in a test
		return nil, nil
	}
	s, err := a.settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	return MessagesOf(s, func(c notify.Channel) bool { return a.notifier.Reaches(s.Notify, c) }), nil
}

// MessagesOf is Messages for some settings. reaches says whether a channel is set up.
func MessagesOf(s config.Settings, reaches func(notify.Channel) bool) (all []Messages) {
	for _, channel := range notify.Channels {
		if !reaches(channel) {
			continue
		}
		m := Messages{Channel: channel}
		for _, rule := range s.Notify.Rules {
			if s.Occurs(rule.Event) && slices.Contains(notices.Channels(notices.RuleOf(s.Notify, rule.Event)), channel) {
				m.Events = append(m.Events, rule.Event)
				if rule.Event == config.EventJobFinished {
					m.Longer = time.Duration(rule.MinJobSeconds) * time.Second
				}
			}
		}
		if len(m.Events) > 0 {
			all = append(all, m)
		}
	}
	return all
}
