package events

import (
	"sync"
	"time"
)

const progressInterval = time.Second

// Progress publishes the progress events of one job or scan, at most once a
// second. Use one from the start to the end of the work. It is safe for
// concurrent use.
type Progress struct {
	bus   *Bus
	event Event

	mu      sync.Mutex
	last    time.Time // of the last event, or the creation
	waiting bool      // a timer will publish the next event
	done    bool
}

// NewProgress returns a Progress that publishes event, such as JobProgress{57}.
// The first event comes a second later at the earliest. So the limit also holds
// when a job stops and continues at once with a new Progress. The event that
// announces the start already makes subscribers load the state.
func NewProgress(bus *Bus, event Event) *Progress {
	return &Progress{bus: bus, event: event, last: time.Now()}
}

// Report says that there is new progress, which must already be visible to
// subscribers. Call it as often as you like. The event follows at once or, when
// the previous one is less than a second old, as soon as that second is over.
// So subscribers always learn about the last report.
func (p *Progress) Report() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done || p.waiting {
		return
	}
	if wait := progressInterval - time.Since(p.last); wait > 0 {
		p.waiting = true
		time.AfterFunc(wait, p.publishWaiting)
		return
	}
	p.publish()
}

// Done ends the progress and publishes final at once, such as JobUpdated{57}. It
// takes the place of a progress event that still waits, because it makes
// subscribers load the same state. No progress event follows it.
func (p *Progress) Done(final Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done = true
	p.bus.Publish(final)
}

func (p *Progress) publishWaiting() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waiting = false
	if !p.done {
		p.publish()
	}
}

// publish needs p.mu. It takes the time after publishing, so that a delay in
// between cannot bring two events closer together.
func (p *Progress) publish() {
	p.bus.Publish(p.event)
	p.last = time.Now()
}
