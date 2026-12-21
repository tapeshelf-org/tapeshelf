package notices

import (
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	// sameWithin is for a Notice that Returns: gone for less than this, it is the same one. A
	// job that looks at a tape for a minute and still needs the other one is no news.
	sameWithin = 10 * time.Minute
	// notAgainWithin keeps a problem of 06:50 from being repeated at 07:00.
	notAgainWithin = time.Hour
	// keepFor is how long a notice is remembered after it is over.
	keepFor = 30 * 24 * time.Hour
)

// pauses are those before each new try of a channel that has failed. They are for one
// message: the repetition in the morning begins again.
var pauses = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// The states of a message in a channel, as they are stored.
const (
	waiting       = "waiting"
	sending       = "sending"
	sent          = "sent"
	failed        = "failed" // given up
	notConfigured = "not_configured"
)

// stored is a notice as the database has it, with what is going to change.
type stored struct {
	gen.Notice
	sends   []gen.NoticeSend
	changed bool
	notice  *Notice // what the question has returned now, or nil
}

func (s *stored) send(to notify.Channel) *gen.NoticeSend {
	for i := range s.sends {
		if s.sends[i].Channel == string(to) {
			return &s.sends[i]
		}
	}
	return nil
}

// again begins another message about the same notice.
func (s *stored) again(loud bool) {
	s.BegunAt, s.sends, s.Loud, s.changed = nil, nil, 0, true
	if loud {
		s.Loud = 1
	}
}

// plan finds out what has to be told at one moment. It changes only the copies of the rows
// that it gets, so that everything is stored at once.
type plan struct {
	now     time.Time
	quiet   bool
	morning schedule.Daily
	next    time.Time // when to look again at the latest
}

func (p *plan) lookAt(t time.Time) {
	if t.Before(p.next) {
		p.next = t
	}
}

// due reports whether the time that was stored has come. A time that is too far away comes
// from a clock that was wrong.
func (p *plan) due(at int64, within time.Duration) bool {
	t := time.Unix(at, 0)
	if !t.After(p.now) || t.Sub(p.now) > within {
		return true
	}
	p.lookAt(t)
	return false
}

// settle compares what is so now with what is stored about the event, and returns all rows,
// with the new ones.
func (p *plan) settle(e Event, channels []notify.Channel, found []Notice, rows []*stored) []*stored {
	var lastMessage time.Time
	for _, r := range rows {
		if r.BegunAt != nil && len(r.sends) > 0 && time.Unix(*r.BegunAt, 0).After(lastMessage) {
			lastMessage = time.Unix(*r.BegunAt, 0)
		}
	}
	mayBegin := !e.OnceADay || !p.morning.Due(lastMessage, p.now).After(p.now)
	for i := range found {
		n := &found[i]
		var r *stored
		if r, rows = p.rowOf(e, n, rows); r == nil || r.notice != nil {
			continue
		}
		r.notice = n
		if n.Unsure {
			continue
		}
		if p.snoozed(r) {
			continue
		}
		p.repeat(e, r)
		p.begin(r, channels, mayBegin)
		r.dropOthers(channels)
	}
	for _, r := range rows {
		if r.notice == nil && r.OverAt == nil {
			r.OverAt, r.changed = new(p.now.Unix()), true
		}
	}
	return rows
}

// rowOf returns the row of a notice. The result is nil for one about which nothing is stored
// and nobody is sure.
func (p *plan) rowOf(e Event, n *Notice, rows []*stored) (*stored, []*stored) {
	for _, r := range slices.Backward(rows) { // the newest first
		if r.Key != n.Key {
			continue
		}
		if r.OverAt == nil {
			return r, rows
		}
		if n.Unsure {
			return nil, rows
		}
		if gone := p.now.Sub(time.Unix(*r.OverAt, 0)); !n.Returns || !n.ReturnsAtOnce && gone < sameWithin {
			r.OverAt, r.changed = nil, true
			return r, rows
		}
		break
	}
	if n.Unsure {
		return nil, rows
	}
	r := &stored{changed: true, Notice: gen.Notice{Event: string(e.Name), Key: n.Key, Job: n.Job, FoundAt: p.now.Unix()}}
	if e.Urgent {
		r.Loud = 1
	}
	if n.Untold {
		r.BegunAt = new(p.now.Unix())
	}
	return r, append(rows, r)
}

// snoozed reports whether the user does not want to hear of the notice yet. Afterwards comes
// the reminder, also in the quiet hours, because the user has chosen the time.
func (p *plan) snoozed(r *stored) bool {
	if until := r.notice.SnoozedUntil; until != nil && until.After(p.now) {
		if at := until.Unix(); r.SnoozedUntil == nil || *r.SnoozedUntil != at {
			r.SnoozedUntil, r.changed = &at, true
		}
	}
	switch {
	case r.SnoozedUntil == nil:
		return false
	case !p.due(*r.SnoozedUntil, 8*24*time.Hour): // a job takes a week at most
		return true
	}
	r.SnoozedUntil = nil
	r.again(true)
	return false
}

// repeat begins the message again if a morning has come since the last one.
func (p *plan) repeat(e Event, r *stored) {
	if !e.EveryMorning || r.notice.Once || r.notice.Untold || r.BegunAt == nil {
		return
	}
	last := time.Unix(*r.BegunAt, 0)
	if morning := p.morning.Due(last, p.now); !morning.After(p.now) && (morning.Sub(last) >= notAgainWithin || morning.Before(last)) {
		r.again(false)
	}
}

// begin makes the message due for the channels that the rule has at this moment, unless it has
// to wait.
func (p *plan) begin(r *stored, channels []notify.Channel, mayBegin bool) {
	if r.BegunAt != nil || !mayBegin || p.quiet && r.Loud == 0 {
		return
	}
	if at := r.notice.NotBefore; r.Loud == 0 && !at.IsZero() && !p.due(at.Unix(), 24*time.Hour) {
		return
	}
	if grace := r.notice.Grace; grace > 0 && !p.due(r.FoundAt+int64(grace/time.Second), grace) {
		return
	}
	r.BegunAt, r.changed = new(p.now.Unix()), true
	for _, to := range channels {
		r.sends = append(r.sends, gen.NoticeSend{Channel: string(to), State: waiting, At: p.now.Unix()})
	}
}

// dropOthers forgets the tries for channels that the rule does not have any more.
func (s *stored) dropOthers(channels []notify.Channel) {
	before := len(s.sends)
	s.sends = slices.DeleteFunc(s.sends, func(one gen.NoticeSend) bool {
		return one.State == waiting && !slices.Contains(channels, notify.Channel(one.Channel))
	})
	s.changed = s.changed || len(s.sends) != before
}

// delivery is one message to the channels that get the same notices.
type delivery struct {
	event    Event
	notices  []*stored
	channels []notify.Channel
}

// pick returns what can be sent now, or nil. Several notices of an event are one message.
func (p *plan) pick(e Event, rows []*stored) *delivery {
	var d *delivery
	for _, to := range notify.Channels {
		var ready []*stored
		for _, r := range rows {
			if r.OverAt != nil || r.notice == nil || r.notice.Unsure || r.SnoozedUntil != nil || p.quiet && r.Loud == 0 {
				continue
			}
			if s := r.send(to); s != nil && s.State == waiting && p.due(s.At, pauses[len(pauses)-1]) {
				ready = append(ready, r)
			}
		}
		switch {
		case len(ready) == 0:
		case d == nil:
			d = &delivery{e, ready, []notify.Channel{to}}
		case slices.Equal(d.notices, ready):
			d.channels = append(d.channels, to)
		}
		// Another channel with other notices gets its turn when this message has left.
	}
	return d
}

// leave stores that the message is on its way, before it is.
func (d *delivery) leave(m notify.Message, own []notify.Message, now time.Time) {
	for i, r := range d.notices {
		r.Title, r.Text, r.Link, r.changed = own[i].Title, own[i].Text, m.Link, true
		for _, to := range d.channels {
			s := r.send(to)
			s.State, s.At = sending, now.Unix()
		}
	}
}

// arrive stores what has become of it. results is nil if nothing was sent.
func (d *delivery) arrive(results []notify.Result, now time.Time) {
	for _, r := range d.notices {
		r.changed = true
		for i, to := range d.channels {
			s, status := r.send(to), notify.Failed
			if results != nil {
				status = results[i].Status
			}
			s.At = now.Unix()
			switch status {
			case notify.Sent, notify.PartlySent: // trying again would send twice to the services that have it
				s.State = sent
				if r.SentAt == nil || *r.SentAt < *r.BegunAt {
					r.SentAt = new(now.Unix())
				}
			case notify.NotConfigured:
				s.State = notConfigured
			default:
				s.State = failed
				if int(s.Tries) < len(pauses) {
					s.State, s.At = waiting, now.Add(pauses[s.Tries]).Unix()
				}
				s.Tries++
			}
		}
	}
}
