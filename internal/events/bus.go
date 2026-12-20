// Package events is the in-process bus that tells the event streams and other
// parts of the application what changed.
//
// An event carries only the id of the resource. A subscriber loads the current
// state, so publish an event after the change is visible to others: after the
// transaction has committed, never inside it.
//
// Events can be lost: a subscriber that is too slow is dropped, and a restart
// forgets everything. So the bus may say that it is time to look at the state,
// but nothing that must happen may depend on an event alone.
package events

import (
	"math/rand/v2"
	"sync"
	"time"
)

const (
	// historySize is the number of events kept for SubscribeAfter. A running job
	// and a scan publish about two a second, so this covers several minutes.
	historySize = 1024
	// bufferSize is the number of events that a subscriber may be behind.
	bufferSize = 256
)

// Message is an event with the id that the bus gave it.
type Message struct {
	// ID is one higher than that of the previous event. It is never 0, and it
	// fits exactly into a JavaScript number.
	ID    uint64
	Event Event
}

// Bus passes events to all subscribers in the order of their ids. It is safe for
// concurrent use.
type Bus struct {
	mu          sync.Mutex
	last        uint64    // id of the newest event
	history     []Message // the newest events, the last one has the id last
	subscribers map[*Subscription]struct{}
}

// New returns a bus without subscribers.
//
// Its ids start at a random number. So an id that a client received before a
// restart is not in the history of the new bus, even if the clock was set back.
// The chance of a mistake is below one in 10^12.
func New() *Bus {
	return &Bus{
		last:        1 + rand.Uint64N(1<<52),
		subscribers: map[*Subscription]struct{}{},
	}
}

// Publish sends e to all subscribers. It never waits for one: a subscriber whose
// buffer is full is dropped.
func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last++
	m := Message{b.last, e}
	if len(b.history) == historySize {
		b.history = b.history[1:]
	}
	b.history = append(b.history, m)
	for s := range b.subscribers {
		select {
		case s.messages <- m:
		default:
			s.dropped = true
			b.remove(s)
		}
	}
}

// LastID returns the id of the newest event. A page reads it before it loads a
// state, so that its stream can continue from there with SubscribeAfter.
func (b *Bus) LastID() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

// Subscribe returns a subscription to all events from now on. To show a state
// and keep it current, subscribe first and load the state afterwards.
func (b *Bus) Subscribe() *Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.add(nil)
}

// SubscribeAfter returns a subscription that continues after the event with the
// given id, the Last-Event-ID of a client. It delivers every later event exactly
// once, including those that are published during the call.
//
// complete is false when the bus cannot tell which events are missing, because
// the id is too old, from before a restart, or invalid, such as 0. The
// subscription then starts now, like one from Subscribe, and the client must
// load the state again.
func (b *Bus) SubscribeAfter(id uint64) (s *Subscription, complete bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id > b.last || b.last-id > uint64(len(b.history)) {
		return b.add(nil), false
	}
	missed := int(b.last - id)
	return b.add(b.history[len(b.history)-missed:]), true
}

// add registers a subscription that begins with the missed events. The caller
// holds b.mu, so no event can come between those and the new ones.
func (b *Bus) add(missed []Message) *Subscription {
	messages := make(chan Message, len(missed)+bufferSize)
	for _, m := range missed {
		messages <- m
	}
	s := &Subscription{C: messages, bus: b, messages: messages}
	b.subscribers[s] = struct{}{}
	return s
}

// remove ends a subscription, at most once. The caller holds b.mu, so nothing
// sends on the closed channel.
func (b *Bus) remove(s *Subscription) {
	if _, ok := b.subscribers[s]; ok {
		delete(b.subscribers, s)
		close(s.messages)
	}
}

// Subscription receives events until it is closed or dropped.
type Subscription struct {
	// C delivers the events in order and without gaps. It is closed after the
	// last one, when the subscription was closed or dropped.
	C <-chan Message

	bus      *Bus
	messages chan Message
	dropped  bool // guarded by bus.mu
}

// moment is for how long Rest gathers events. One change has several, and those that follow
// from each other come right after it.
const moment = 2 * time.Millisecond

// Rest waits a moment after a message and calls see with it and all that have come meanwhile.
// So somebody who looks at a large state after each event looks at it once after a change.
// Whatever happens later is in C.
//
// It returns false when C was closed, and then something is missing. see was not called with
// what is missing, but with everything before it.
func (s *Subscription) Rest(m Message, see func(Event)) (open bool) {
	see(m.Event)
	time.Sleep(moment)
	for {
		select {
		case m, open := <-s.C:
			if !open {
				return false
			}
			see(m.Event)
		default:
			return true
		}
	}
}

// Dropped reports, after C was closed, whether the subscriber was too slow and
// has missed events. It can continue with SubscribeAfter and the last id it
// received.
func (s *Subscription) Dropped() bool {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	return s.dropped
}

// Close ends the subscription. Every subscription must be closed; closing it
// again or after it was dropped does nothing.
func (s *Subscription) Close() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	s.bus.remove(s)
}
