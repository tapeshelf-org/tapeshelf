package events

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// publish publishes JobUpdated for the jobs from first to last.
func publish(b *Bus, first, last int64) {
	for job := first; job <= last; job++ {
		b.Publish(JobUpdated{job})
	}
}

// wantJobs receives the events that publish(b, first, last) sent, and returns the
// id of the last one. The events must have consecutive ids.
func wantJobs(t *testing.T, s *Subscription, first, last int64) uint64 {
	t.Helper()
	var id uint64
	for job := first; job <= last; job++ {
		var m Message
		select {
		case m = <-s.C:
		default:
			t.Fatalf("nothing received for job %d", job)
		}
		if m.Event != (JobUpdated{job}) {
			t.Fatalf("got %#v, want job %d", m.Event, job)
		}
		if id != 0 && m.ID != id+1 {
			t.Fatalf("job %d has id %d after %d", job, m.ID, id)
		}
		id = m.ID
	}
	return id
}

func wantNothing(t *testing.T, s *Subscription) {
	t.Helper()
	select {
	case m, open := <-s.C:
		t.Fatalf("got %#v (open: %v), want nothing", m, open)
	default:
	}
}

func wantEnd(t *testing.T, s *Subscription, dropped bool) {
	t.Helper()
	select {
	case m, open := <-s.C:
		if open {
			t.Fatalf("got %#v, want the end of the subscription", m)
		}
	default:
		t.Fatal("the subscription is still open")
	}
	if s.Dropped() != dropped {
		t.Errorf("Dropped() = %v, want %v", !dropped, dropped)
	}
}

func TestSubscribersGetEventsInOrder(t *testing.T) {
	b := New()
	publish(b, 1, 5) // nobody listens
	first := b.Subscribe()
	defer first.Close()
	publish(b, 6, 10)
	second := b.Subscribe()
	defer second.Close()
	publish(b, 11, 20)

	if a, b := wantJobs(t, first, 6, 20), wantJobs(t, second, 11, 20); a != b {
		t.Errorf("the same event has the ids %d and %d", a, b)
	}
	wantNothing(t, first)
	wantNothing(t, second)
}

func TestReplay(t *testing.T) {
	const published = historySize + 100
	b := New()
	start := b.last // event n has the id start+n
	publish(b, 1, published)

	if got := b.LastID(); got != start+published {
		t.Errorf("LastID = %d, want %d", got, start+published)
	}
	for _, tt := range []struct {
		name     string
		after    uint64
		complete bool
		missed   int64
	}{
		{"nothing missed", start + published, true, 0},
		{"one missed", start + published - 1, true, 1},
		{"more than a buffer missed", start + published - bufferSize - 10, true, bufferSize + 10},
		{"the whole history missed", start + published - historySize, true, historySize},
		{"one more than the history", start + published - historySize - 1, false, 0},
		{"before the first event", start - 1, false, 0},
		{"never published", start + published + 1, false, 0},
		{"no id", 0, false, 0},
		{"highest number", 1<<64 - 1, false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, complete := b.SubscribeAfter(tt.after)
			defer s.Close()
			if complete != tt.complete {
				t.Errorf("complete = %v, want %v", complete, tt.complete)
			}
			wantJobs(t, s, published-tt.missed+1, published)
			wantNothing(t, s)
		})
	}

	t.Run("goes on with new events", func(t *testing.T) {
		replayed, _ := b.SubscribeAfter(start + published - 3)
		defer replayed.Close()
		tooOld, _ := b.SubscribeAfter(start)
		defer tooOld.Close()
		publish(b, published+1, published+bufferSize)
		wantJobs(t, replayed, published-2, published+bufferSize)
		wantJobs(t, tooOld, published+1, published+bufferSize)
	})
}

func TestIDFromBeforeARestartIsTooOld(t *testing.T) {
	for range 1000 {
		before, after := New(), New()
		publish(before, 1, 3)
		publish(after, 1, 10)
		s, complete := after.SubscribeAfter(before.last)
		if complete {
			t.Fatalf("id %d of another bus was accepted at %d", before.last, after.last)
		}
		wantNothing(t, s)
		s.Close()
	}
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	// If Publish waited for the slow subscriber, the bubble would report a
	// deadlock.
	synctest.Test(t, func(t *testing.T) {
		const published = bufferSize + 50
		b := New()
		slow, fast := b.Subscribe(), b.Subscribe()
		defer fast.Close()

		publish(b, 1, bufferSize)
		if slow.Dropped() {
			t.Error("dropped although its buffer had room")
		}
		wantJobs(t, fast, 1, bufferSize)
		publish(b, bufferSize+1, published)
		wantJobs(t, fast, bufferSize+1, published)

		// It still gets what was in its buffer, and can go on from there.
		last := wantJobs(t, slow, 1, bufferSize)
		wantEnd(t, slow, true)
		slow.Close()
		again, complete := b.SubscribeAfter(last)
		defer again.Close()
		if !complete {
			t.Error("cannot continue after the last event received")
		}
		wantJobs(t, again, bufferSize+1, published)
	})
}

func TestClose(t *testing.T) {
	b := New()
	s := b.Subscribe()
	publish(b, 1, 1)
	s.Close()
	s.Close()
	publish(b, 2, 2)
	wantJobs(t, s, 1, 1)
	wantEnd(t, s, false)
	if len(b.subscribers) != 0 {
		t.Error("the bus still has the subscription")
	}
}

// Clients reconnect again and again while events are published, and must get
// every event exactly once.
func TestReconnectWhilePublishing(t *testing.T) {
	// A client that loses an event would wait for ever, which a bubble reports as
	// a deadlock.
	synctest.Test(t, func(t *testing.T) {
		const publishers, perPublisher, clients = 4, 500, 4
		const published = publishers * perPublisher
		b := New()
		start := b.last

		// A publisher gets a token for each event, and clients return tokens for what
		// they have read. So no client falls behind the history, however slow the
		// machine is.
		tokens := make([]chan struct{}, clients)
		for i := range tokens {
			tokens[i] = make(chan struct{}, historySize/2)
		}
		var wg sync.WaitGroup
		for p := range int64(publishers) {
			wg.Go(func() {
				for n := range int64(perPublisher) {
					for _, c := range tokens {
						c <- struct{}{}
					}
					b.Publish(JobUpdated{p*perPublisher + n})
				}
			})
		}
		for c := range clients {
			wg.Go(func() {
				last := start
				next := [publishers]int64{} // the next event of each publisher
				for last < start+published {
					s, complete := b.SubscribeAfter(last)
					if !complete {
						t.Errorf("id %d is too old", last)
					}
					// Reconnect after a varying number of events.
					for range 1 + last%7 {
						if last == start+published {
							break
						}
						m, open := <-s.C
						if !open {
							break // too slow
						}
						if m.ID != last+1 {
							t.Errorf("got id %d after %d", m.ID, last)
						}
						last = m.ID
						job := m.Event.(JobUpdated).Job
						if p := job / perPublisher; job%perPublisher != next[p] {
							t.Errorf("publisher %d: got event %d, want %d", p, job%perPublisher, next[p])
						} else {
							next[p]++
						}
						<-tokens[c]
					}
					s.Close()
				}
			})
		}
		wg.Wait()
	})
}

// Subscriptions end in every way at once: closed by two goroutines and dropped
// by a publisher.
func TestCloseWhilePublishing(t *testing.T) {
	b := New()
	var wg sync.WaitGroup
	for range 200 {
		s := b.Subscribe()
		wg.Go(func() { publish(b, 1, bufferSize+1) })
		wg.Go(s.Close)
		wg.Go(s.Close)
		wg.Go(func() {
			var last uint64
			for m := range s.C {
				if last != 0 && m.ID != last+1 {
					t.Errorf("got id %d after %d", m.ID, last)
				}
				last = m.ID
			}
			s.Dropped()
		})
	}
	wg.Wait()
	if len(b.subscribers) != 0 {
		t.Errorf("%d subscriptions are left", len(b.subscribers))
	}
}

func TestRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		s := b.Subscribe()
		defer s.Close()
		var seen []int64
		rest := func() bool {
			seen = nil
			return s.Rest(<-s.C, func(e Event) { seen = append(seen, e.(JobUpdated).Job) })
		}
		publish(b, 1, 2)
		go func() {
			time.Sleep(moment / 2)
			publish(b, 3, 3)
			time.Sleep(moment)
			publish(b, 4, 4)
		}()
		if open := rest(); !open || !slices.Equal(seen, []int64{1, 2, 3}) {
			t.Errorf("open %v, with %v", open, seen)
		}
		if open := rest(); !open || !slices.Equal(seen, []int64{4}) {
			t.Errorf("open %v, with %v", open, seen)
		}
		wantNothing(t, s)

		// It says that something is missing, after everything before that.
		publish(b, 1, bufferSize+5)
		if open := rest(); open || len(seen) != bufferSize || !s.Dropped() {
			t.Errorf("open %v, with %d events, dropped %v", open, len(seen), s.Dropped())
		}
	})
}
