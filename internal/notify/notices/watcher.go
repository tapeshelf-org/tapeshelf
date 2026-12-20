package notices

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	// together is how long it waits after an event. Several things that happen at once are
	// one message, and what is over at once is none.
	together = 2 * time.Second
	// lookAgain is how long it waits without an event. It finds what begins with the time
	// alone, and a change of the settings.
	lookAgain = 10 * time.Minute
	// retryAfter is when it looks again after an error of the database.
	retryAfter = time.Minute
	// mostInOne is how many notices one message describes.
	mostInOne = 10
)

// Watcher tells the user what there is to tell. Run does the work, in a goroutine of its own,
// so a service that does not answer holds up nothing else.
type Watcher struct {
	Log      *slog.Logger
	Store    *store.Store
	Bus      *events.Bus
	Sender   notify.Sender
	Settings func(context.Context) (config.Settings, error)
	// Ready reports whether the setup has ended. Nobody is told anything before.
	Ready func(context.Context) (bool, error)
	// Events are in the order of their importance.
	Events []Event
}

// Run looks now, whenever something has changed, and when something becomes due. It returns
// soon after ctx has ended.
func (w *Watcher) Run(ctx context.Context) {
	wake, listening := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(listening)
		w.listen(ctx, wake)
	}()
	defer func() { <-listening }()
	next := time.Now()
	for schedule.Wait(ctx, wake, func(time.Time) time.Time { return next }) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(together):
		}
		select { // what has come meanwhile is looked at now
		case <-wake:
		default:
		}
		next = w.work(ctx)
	}
}

// listen says on wake that something may have changed.
func (w *Watcher) listen(ctx context.Context, wake chan<- struct{}) {
	sub := w.Bus.Subscribe()
	defer func() { sub.Close() }()
	for {
		select {
		case <-ctx.Done():
			return
		case m, open := <-sub.C:
			if !open { // it was too slow, so it has missed something
				sub = w.Bus.Subscribe()
			} else {
				switch m.Event.(type) {
				case events.JobProgress, events.ScanProgress, events.PreviewsProgress:
					continue
				}
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
}

// work sends everything that is due now, and returns when to look again. It looks again after
// each message, because sending can take a while.
func (w *Watcher) work(ctx context.Context) time.Time {
	for {
		d, m, next, err := w.look(ctx)
		if ctx.Err() != nil {
			return next
		}
		if err != nil {
			w.Log.ErrorContext(ctx, "cannot find out what the user has to be told", "err", err)
			next = time.Now().Add(retryAfter)
		}
		if d == nil {
			return next
		}
		results, err := w.Sender.Send(ctx, m, d.channels...)
		if err != nil {
			w.Log.ErrorContext(ctx, "a notification was not sent", "err", err)
			results = nil
		}
		d.arrive(results, time.Now())
		// Also if the server stops now. The store is open until Run returns.
		if err := w.save(context.WithoutCancel(ctx), d.notices); err != nil {
			// The rows say "sending", so nobody gets it twice.
			w.Log.ErrorContext(ctx, "cannot store what has become of a notification", "err", err)
			return time.Now().Add(retryAfter)
		}
		if err := Remember(context.WithoutCancel(ctx), w.Store, m.Title, results); err != nil {
			w.Log.ErrorContext(ctx, "the page about notifications does not know the last one", "err", err)
		}
	}
}

// look asks all questions, stores the answers, and returns a message that has to leave now, if
// there is one. An error in one question does not hold up the others.
func (w *Watcher) look(ctx context.Context) (*delivery, notify.Message, time.Time, error) {
	none := notify.Message{}
	now := time.Now()
	p := &plan{now: now, next: now.Add(lookAgain)}
	if ready, err := w.Ready(ctx); err != nil || !ready {
		return nil, none, p.next, err
	}
	current, err := w.Settings(ctx)
	if err != nil {
		return nil, none, p.next, err
	}
	since, rows, err := w.load(ctx, now)
	if err != nil {
		return nil, none, p.next, err
	}
	p.quiet, p.morning = Quiet(current.Notify, now), Morning(current.Notify)
	p.lookAt(p.morning.Due(now, now))

	var first *delivery
	var all []*stored
	var failures []error
	for _, e := range w.Events {
		known := rows[string(e.Name)]
		rule := RuleOf(current.Notify, e.Name)
		m := Moment{Now: now, Since: since, Morning: p.morning, Rule: rule, Settings: current}
		for _, r := range known {
			if r.OverAt == nil {
				m.Open = append(m.Open, r.Key)
			}
		}
		found, err := e.Find(ctx, m)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", e.Name, err))
			continue
		}
		known = p.settle(e, Channels(rule), found, known)
		all = append(all, known...)
		if first == nil {
			first = p.pick(e, known)
		}
	}
	var message notify.Message
	if first != nil {
		var own []notify.Message
		if message, own, err = first.write(ctx, current.Web.BaseURL.Value); err == nil {
			first.leave(message, own, now)
		} else {
			failures, first = append(failures, fmt.Errorf("write a message about %s: %w", first.event.Name, err)), nil
		}
	}
	if err := w.save(ctx, all); err != nil {
		return nil, none, p.next, errors.Join(append(failures, err)...)
	}
	return first, message, p.next, errors.Join(failures...)
}

// load returns when the messages have begun, and the rows by event, the newest last.
func (w *Watcher) load(ctx context.Context, now time.Time) (since time.Time, rows map[string][]*stored, err error) {
	var at int64
	rows = map[string][]*stored{}
	err = w.Store.ReadTx(ctx, func(q *gen.Queries) error {
		if at, err = q.GetNoticesSince(ctx); err != nil {
			return err
		}
		notices, err := q.ListNotices(ctx)
		if err != nil {
			return err
		}
		sends, err := q.ListNoticeSends(ctx)
		if err != nil {
			return err
		}
		byID := map[int64]*stored{}
		for _, n := range notices {
			s := &stored{Notice: n}
			byID[n.ID], rows[n.Event] = s, append(rows[n.Event], s)
		}
		for _, s := range sends {
			byID[s.Notice].sends = append(byID[s.Notice].sends, s)
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) { // the first time
		at = now.Unix()
		err = w.Store.WriteTx(ctx, func(q *gen.Queries) error { return q.SetNoticesSince(ctx, at) })
	}
	return time.Unix(at, 0), rows, err
}

// save stores the rows that have changed. Most of the time there are none.
func (w *Watcher) save(ctx context.Context, rows []*stored) error {
	var changed []*stored
	for _, r := range rows {
		if r.changed {
			changed = append(changed, r)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	err := w.Store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, r := range changed {
			if r.ID == 0 {
				id, err := q.AddNotice(ctx, gen.AddNoticeParams{Event: r.Event, Key: r.Key, Job: r.Job, FoundAt: r.FoundAt})
				if err != nil {
					return err
				}
				r.ID = id
			}
			err := q.SetNotice(ctx, gen.SetNoticeParams{
				OverAt: r.OverAt, BegunAt: r.BegunAt, Loud: r.Loud, SnoozedUntil: r.SnoozedUntil,
				Title: r.Title, Text: r.Text, Link: r.Link, SentAt: r.SentAt, ID: r.ID,
			})
			if err != nil {
				return err
			}
			if err := q.DeleteNoticeSends(ctx, r.ID); err != nil {
				return err
			}
			for _, s := range r.sends {
				if err := q.AddNoticeSend(ctx, gen.AddNoticeSendParams{Notice: r.ID, Channel: s.Channel, State: s.State, Tries: s.Tries, At: s.At}); err != nil {
					return err
				}
			}
		}
		old := time.Now().Add(-keepFor).Unix()
		return q.DeleteOldNotices(ctx, &old)
	})
	if err != nil {
		return fmt.Errorf("store what the user is told: %w", err)
	}
	for _, r := range changed {
		r.changed = false
	}
	return nil
}

// write returns the message, and what it says about each notice.
func (d *delivery) write(ctx context.Context, baseURL string) (m notify.Message, own []notify.Message, err error) {
	page := d.event.Page
	for _, r := range d.notices {
		title, text, err := r.notice.Message(ctx)
		if err != nil {
			return m, nil, err
		}
		own = append(own, notify.Message{Title: title, Text: text})
	}
	if len(own) == 1 {
		m, page = own[0], d.notices[0].notice.Page
	} else {
		var parts, apart []string
		for _, r := range d.notices {
			if r.notice.Apart != "" {
				apart = append(apart, r.notice.Apart)
			}
		}
		for i, one := range own {
			if i == mostInOne {
				parts = append(parts, fmt.Sprintf("And %d more.", len(own)-i))
				break
			}
			parts = append(parts, strings.TrimSpace(one.Title+"\n"+one.Text))
		}
		m.Title, m.Text = d.event.Several(len(own)-len(apart), apart), strings.Join(parts, "\n\n")
	}
	m.Priority = d.event.Priority
	// Nobody can open a path alone in a mail.
	if baseURL != "" {
		m.Link = baseURL + page
	}
	return m, own, nil
}
