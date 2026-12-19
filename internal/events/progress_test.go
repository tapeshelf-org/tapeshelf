package events

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// watch records the events that arrive. Call synctest.Wait before reading it.
type watch struct {
	times []time.Time
	names []string
	state []int64 // the state that a subscriber loads after the event
}

func startWatch(t *testing.T, b *Bus, state *atomic.Int64) *watch {
	w := &watch{}
	s := b.Subscribe()
	t.Cleanup(s.Close)
	go func() {
		for m := range s.C {
			w.times = append(w.times, time.Now())
			w.names = append(w.names, m.Event.Name())
			w.state = append(w.state, state.Load())
		}
	}()
	return w
}

// wantSecondApart fails if two progress events are less than a second apart.
func (w *watch) wantSecondApart(t *testing.T) {
	t.Helper()
	synctest.Wait()
	var last time.Time
	for i, at := range w.times {
		if w.names[i] != "job.progress" {
			continue
		}
		if gap := at.Sub(last); gap < time.Second {
			t.Errorf("event %d came %v after the previous one", i, gap)
		}
		last = at
	}
}

func TestProgressAtMostOnceASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		var state atomic.Int64
		w := startWatch(t, b, &state)
		p := NewProgress(b, JobProgress{57})

		for range 1000 { // 10 seconds
			state.Add(1)
			p.Report()
			time.Sleep(10 * time.Millisecond)
		}
		w.wantSecondApart(t)
		if n := len(w.times); n < 9 || n > 10 {
			t.Errorf("got %d events in 10 seconds", n)
		}

		// The last report arrives although nothing follows it, and then it is
		// quiet.
		time.Sleep(time.Second)
		synctest.Wait()
		n := len(w.times)
		if got := w.state[n-1]; got != 1000 {
			t.Errorf("the last event shows state %d, want 1000", got)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(w.times) != n {
			t.Error("got an event without a report")
		}

		// After a pause a report needs no delay.
		p.Report()
		synctest.Wait()
		if len(w.times) != n+1 {
			t.Error("a report after a quiet minute was delayed")
		}
		w.wantSecondApart(t)
	})
}

func TestProgressDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		var state atomic.Int64
		w := startWatch(t, b, &state)
		p := NewProgress(b, JobProgress{57})
		time.Sleep(time.Second)
		p.Report()
		time.Sleep(time.Second / 2)
		p.Report() // waits for half a second
		state.Store(100)
		p.Done(JobUpdated{57})
		p.Report()
		synctest.Wait()
		if n := len(w.names); n != 2 || w.names[1] != "job.updated" || w.state[1] != 100 {
			t.Fatalf("got %v with the states %v, want the final event at once", w.names, w.state)
		}

		// The job continues at once. The limit still holds.
		p = NewProgress(b, JobProgress{57})
		p.Report()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(w.names) != 3 {
			t.Errorf("got %v, want one more progress event", w.names)
		}
		w.wantSecondApart(t)
	})
}

// Many goroutines report while one ends the progress. The final event is the
// last one.
func TestProgressConcurrently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		var state atomic.Int64
		w := startWatch(t, b, &state)
		p := NewProgress(b, JobProgress{57})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 500 {
					state.Add(1)
					p.Report()
					time.Sleep(10 * time.Millisecond)
				}
			})
		}
		// At this moment the timer of a waiting event fires, too.
		time.Sleep(3 * time.Second)
		p.Done(JobUpdated{57})
		wg.Wait()
		time.Sleep(time.Minute)
		synctest.Wait()
		w.wantSecondApart(t)
		if n := len(w.names); n < 3 || n > 4 || w.names[n-1] != "job.updated" {
			t.Errorf("got %v, want progress and then the final event", w.names)
		}
	})
}
