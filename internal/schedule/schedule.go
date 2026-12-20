// Package schedule runs something every day at the same time.
//
//	var nightly = schedule.Daily{Hour: 4}
//
//	for schedule.Wait(ctx, s.wake, func(now time.Time) time.Time { return nightly.Due(s.lastRun(), now) }) {
//		s.run(ctx)
//	}
//
// The caller remembers when it ran last, also across restarts. Everything else
// follows from that: a run that was missed while the computer was off happens as
// soon as it is on again, and only once, however many were missed.
package schedule

import (
	"context"
	"time"
)

// Daily is a time of the day in the time zone of the server, which is the variable
// TZ in a container.
//
// Choose one between 03:00 and 23:00. Between midnight and 03:00, most time zones
// have an hour that is missing on one day of the year and comes twice on another. A
// time in it still happens once on every day, but up to an hour away.
type Daily struct{ Hour, Minute int }

// Due returns when the next run has to begin, if the last one began at last. It is
// in the past if that run is late. last is zero if there was none, and then the
// first run is late at once.
func (d Daily) Due(last, now time.Time) time.Time {
	previous := d.on(now, 0)
	if previous.After(now) {
		previous = d.on(now, -1)
	}
	// A last run in the future was recorded while the clock was wrong, and waiting for
	// that time could take years. Less than a day may only be a small correction.
	if last.Before(previous) || last.After(now.Add(24*time.Hour)) {
		return previous
	}
	if next := d.on(now, 0); next.After(now) {
		return next
	}
	return d.on(now, 1)
}

// on returns the time on the day of now, or some days later.
func (d Daily) on(now time.Time, days int) time.Time {
	at := time.Date(now.Year(), now.Month(), now.Day()+days, d.Hour, d.Minute, 0, 0, now.Location())
	// For a time that the clock jumps over, Go may return one before the jump, even on
	// the day before. The one behind it is always on the right day.
	wanted := time.Date(now.Year(), now.Month(), now.Day()+days, d.Hour, d.Minute, 0, 0, time.UTC)
	got := time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)
	return at.Add(max(0, wanted.Sub(got)))
}

// Monthly is a time of the day on the same day of the month, every few months.
type Monthly struct {
	Every int // months
	At    Daily
}

// After returns when the run after the one at last is, in the time zone of last. If the month
// has no such day, it is the last day of the month. So January 31 is followed by February 28,
// and that by March 28: nobody remembers a day that was not there.
func (m Monthly) After(last time.Time) time.Time {
	month := time.Date(last.Year(), last.Month()+time.Month(m.Every), 1, 12, 0, 0, 0, last.Location())
	days := month.AddDate(0, 1, -1).Day()
	return m.At.on(month, min(last.Day(), days)-1)
}

// Next is After, but never in the past: the run that is late is at the next time of the day, and
// there is one, however many were missed.
func (m Monthly) Next(last, now time.Time) time.Time {
	if at := m.After(last.In(now.Location())); at.After(now) {
		return at
	}
	if today := m.At.on(now, 0); today.After(now) {
		return today
	}
	return m.At.on(now, 1)
}

// lookAgain is how long a change of the clock can stay unnoticed.
const lookAgain = 10 * time.Minute

// Wait waits until the time that due returns, or until something arrives on wake,
// which may be nil. It returns false when ctx ends.
//
// It asks due again every ten minutes. A timer for the whole night would be wrong
// after the clock was set, as on a computer that gets the time from the network some
// moments after it has started.
func Wait(ctx context.Context, wake <-chan struct{}, due func(now time.Time) time.Time) bool {
	for ctx.Err() == nil {
		// Without Round, the difference would ignore that the clock was set.
		now := time.Now().Round(0)
		pause := due(now).Sub(now)
		if pause <= 0 {
			return true
		}
		timer := time.NewTimer(min(pause, lookAgain))
		select {
		case <-ctx.Done():
		case <-wake:
			timer.Stop()
			return true
		case <-timer.C:
		}
		timer.Stop()
	}
	return false
}
