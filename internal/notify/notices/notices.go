// Package notices decides when the user is told something, and through which channels. It
// owns the tables notices, notice_sends, notices_since and channel_messages.
//
// It does not know what there is to tell. An Event is one rule of the settings with the
// question what is so at this moment; app.Notices is the list of them. The Watcher asks these
// questions again and again and compares the answers, the notices, with what it has stored.
// An event of the bus is only a reason to ask at once, so it does not matter when one is lost
// or the process was not running.
//
// # A notice is told once
//
// Each notice has a key. As long as the question returns the key, it is the same notice, also
// after a restart. When it is over before its message has left, nobody gets the message: a
// tape that was changed during the night needs no message in the morning.
//
// A message is stored as "sending" before it leaves, and its result afterwards. If the process
// dies between the two, nobody knows whether the message has arrived, and it counts as sent. So
// a crash in these seconds can cost a message, and never sends one twice. A problem that is
// still open is told again in the morning, and everything is on the pages anyway.
//
// A channel that fails is tried again by itself, so the others get nothing twice. After the
// last of the pauses it is given up. Only a service that takes a message and does not say so
// in time can get it twice.
//
// # The quiet hours
//
// Only an urgent event is told in the quiet hours, and a reminder that the user has asked for.
// The end of the quiet hours is the morning, at 07:00 if there are none. That is the one
// definition of "morning": for the repetitions, for the weekly summary, and for what is told
// once a day.
package notices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Event is one thing that the user can be told about. Its rule in the settings says through
// which channels.
type Event struct {
	Name     config.NotifyEvent
	Priority notify.Priority
	// Urgent means that the first message does not wait for the end of the quiet hours.
	Urgent bool
	// EveryMorning means that the message is repeated until the notice is over.
	EveryMorning bool
	// OnceADay means that there is one message a day at most. What is found later waits for the
	// next morning.
	OnceADay bool
	// Find returns everything that is so now, also what was told already.
	Find func(context.Context, Moment) ([]Notice, error)
	// Several is the title of one message about several notices, and Page where its link leads. n
	// counts those without Notice.Apart, and apart has the Apart of the others.
	Several func(n int, apart []string) string
	Page    string
}

// Moment is what a question may need.
type Moment struct {
	Now time.Time
	// Since is when the messages have begun. What was over before it is no news.
	Since    time.Time
	Morning  schedule.Daily
	Rule     config.NotifyRule
	Settings config.Settings
	// Open are the keys of this event that were there the last time.
	Open []string
}

// Notice is one occurrence of an event.
type Notice struct {
	// Key says which one it is, such as "problem/12". A key never means something else later,
	// unless Returns is true.
	Key string
	// Returns means that the same key can be a new occurrence later, such as a job that needs
	// the same tape again. What was gone for a few minutes only is still the same.
	Returns bool
	// ReturnsAtOnce gives each return its own occurrence, even after a short
	// absence. A computer that connected and went away again needs a new message.
	ReturnsAtOnce bool
	Job           int64 // that it is about, or 0
	// Untold means that the rule does not want a message about this one. It is stored anyway,
	// so it stays untold when the rule changes.
	Untold bool
	// Unsure means that nobody can say now whether it is still so. Nothing happens to it.
	Unsure bool
	// Once means that it is not repeated, although the event is.
	Once bool
	// Grace is how long it has to be so before anybody is told.
	Grace time.Duration
	// NotBefore is when somebody may be told, at most a day away, also without quiet hours.
	// Zero is at once. A reminder that the user has asked for does not wait for it.
	NotBefore time.Time
	// SnoozedUntil is when the user wants to be reminded of it, or nil.
	SnoozedUntil *time.Time
	// Page is the path of the page about it.
	Page string
	// Apart is for a notice that the title of a message about several does not count with the
	// others, because it is about something else, such as a computer to switch on among tapes to
	// insert. It is what Event.Several gets of it.
	Apart string
	// Message writes the title and the text. It is called right before the message leaves.
	Message func(context.Context) (title, text string, err error)
}

// Text returns the Message of a notice whose text is there already.
func Text(title, text string) func(context.Context) (string, string, error) {
	return func(context.Context) (string, string, error) { return title, text, nil }
}

// defaultMorning is the morning of somebody without quiet hours.
var defaultMorning = schedule.Daily{Hour: 7}

// times returns the quiet hours. ok is false if there are none.
func times(s config.NotificationSettings) (from, to schedule.Daily, ok bool) {
	a, err1 := time.Parse("15:04", s.QuietFrom.Value)
	b, err2 := time.Parse("15:04", s.QuietTo.Value)
	if err1 != nil || err2 != nil || a.Equal(b) { // the settings have checked both
		return from, to, false
	}
	return schedule.Daily{Hour: a.Hour(), Minute: a.Minute()}, schedule.Daily{Hour: b.Hour(), Minute: b.Minute()}, true
}

// Morning returns when the quiet hours end.
func Morning(s config.NotificationSettings) schedule.Daily {
	if _, to, ok := times(s); ok {
		return to
	}
	return defaultMorning
}

// Quiet reports whether now is in the quiet hours. It goes by the clock on the wall, so it is
// right on the days on which that changes.
func Quiet(s config.NotificationSettings, now time.Time) bool {
	from, to, ok := times(s)
	if !ok {
		return false
	}
	minutes := func(d schedule.Daily) int { return 60*d.Hour + d.Minute }
	at, begin, end := 60*now.Hour()+now.Minute(), minutes(from), minutes(to)
	if begin < end {
		return begin <= at && at < end
	}
	return at >= begin || at < end
}

// Channels returns where a rule sends its messages. The settings have no column for the extra
// services, so they get everything that goes to the phone or by email.
func Channels(r config.NotifyRule) (to []notify.Channel) {
	if r.Phone {
		to = append(to, notify.Ntfy)
	}
	if r.Email {
		to = append(to, notify.Email)
	}
	if len(to) > 0 {
		to = append(to, notify.Extra)
	}
	return to
}

// RuleOf returns the rule of an event. It has no channels if the event is switched off.
func RuleOf(s config.NotificationSettings, event config.NotifyEvent) config.NotifyRule {
	i := slices.IndexFunc(s.Rules, func(r config.NotifyRule) bool { return r.Event == event })
	if i < 0 || event == config.EventWeeklySummary && !s.WeeklySummary.Value {
		return config.NotifyRule{Event: event}
	}
	return s.Rules[i]
}

// Told is a message that at least one channel has taken.
type Told struct {
	At time.Time
	notify.Message
}

// AboutJob returns the last message about what a job needs now, or nil.
func AboutJob(ctx context.Context, q *gen.Queries, job int64) (*Told, error) {
	row, err := q.GetNoticeAboutJob(ctx, job)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read what was told about job %d: %w", job, err)
	}
	return &Told{At: time.Unix(*row.SentAt, 0), Message: notify.Message{Title: row.Title, Text: row.Text, Link: row.Link}}, nil
}

// Last is the last message that a channel was given, and what became of it.
type Last struct {
	notify.Result
	At    time.Time
	Title string
	// Retries means that the channel did not take a message, and gets it again by itself.
	Retries bool
}

// Remember stores what became of a message, also of a test. It forgets a channel that is not set
// up, because nothing was tried.
func Remember(ctx context.Context, st *store.Store, title string, results []notify.Result) error {
	now := time.Now().Unix()
	err := st.WriteTx(ctx, func(q *gen.Queries) error {
		for _, r := range results {
			if r.Status == notify.NotConfigured {
				continue
			}
			if err := q.SetChannelMessage(ctx, gen.SetChannelMessageParams{Channel: string(r.Channel), At: now, Title: title, Status: string(r.Status), Detail: r.Detail}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("store the last message of a channel: %w", err)
	}
	return nil
}

// LastOf returns the last message of each channel that ever got one.
func LastOf(ctx context.Context, st *store.Store) ([]Last, error) {
	var all []Last
	err := st.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListChannelMessages(ctx)
		for _, r := range rows {
			all = append(all, Last{
				Result: notify.Result{Channel: notify.Channel(r.Channel), Status: notify.Status(r.Status), Detail: r.Detail},
				At:     time.Unix(r.At, 0), Title: r.Title, Retries: r.Retries,
			})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the last message of each channel: %w", err)
	}
	return all, nil
}
