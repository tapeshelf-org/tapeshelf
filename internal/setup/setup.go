// Package setup remembers what belongs to the setup and the first day, and to nothing else:
// whether the setup has ended, whether the user still wants to see the list of what is left to
// do, and whether a test message got through. It owns the table setup_state.
//
// The steps before the end are not stored, because they follow from what the user has done;
// see StepOf.
package setup

import (
	"context"
	"log/slog"
	"reflect"
	"sync/atomic"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// State is what is remembered.
type State struct {
	// Done means that the setup has ended. That is for good.
	Done bool
	// ChecklistHidden means that the user has closed the list, for good.
	ChecklistHidden bool
	// Tested is the channel through which a test message got the last time, or "".
	Tested notify.Channel
}

// Setup keeps the State in a store. It is safe for concurrent use.
type Setup struct {
	store *store.Store
	bus   *events.Bus
	done  atomic.Bool // what Done knows already
}

// New returns the setup of st.
func New(st *store.Store, bus *events.Bus) *Setup { return &Setup{store: st, bus: bus} }

// State returns what is remembered.
func (s *Setup) State(ctx context.Context) (State, error) {
	row, err := s.store.Read().GetSetupState(ctx)
	return State{Done: row.EndedAt != nil, ChecklistHidden: row.ChecklistHidden != 0, Tested: notify.Channel(row.TestedChannel)}, err
}

// Done reports whether the setup has ended. It is asked with every request, so it looks into
// the store only until that is so.
func (s *Setup) Done(ctx context.Context) (bool, error) {
	if s.done.Load() {
		return true, nil
	}
	done, err := DoneIn(ctx, s.store.Read())
	if done {
		s.done.Store(true)
	}
	return done, err
}

// DoneIn is Done in the transaction of the caller.
func DoneIn(ctx context.Context, q *gen.Queries) (bool, error) {
	row, err := q.GetSetupState(ctx)
	return row.EndedAt != nil, err
}

// End ends the setup. Doing it again changes nothing.
func (s *Setup) End(ctx context.Context) error {
	var committed func()
	err := s.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		committed, err = s.EndIn(ctx, q)
		return err
	})
	if err == nil {
		committed()
	}
	return err
}

// EndIn is End in the transaction of the caller, who calls committed when that is stored. So
// the setup ends together with something else, or not at all.
func (s *Setup) EndIn(ctx context.Context, q *gen.Queries) (committed func(), err error) {
	changed, err := q.EndSetup(ctx, new(time.Now().Unix()))
	return func() {
		s.done.Store(true)
		if changed > 0 {
			s.bus.Publish(events.SetupUpdated{})
		}
	}, err
}

// EndWith is End in the transaction that adds a job. still goes into job.Spec: it ends the setup
// if check allows the job. The caller calls committed when the job is there.
func (s *Setup) EndWith(check func(context.Context, *gen.Queries) error) (still func(context.Context, *gen.Queries) error, committed func()) {
	ended := func() {}
	still = func(ctx context.Context, q *gen.Queries) (err error) {
		if err := check(ctx, q); err != nil {
			return err
		}
		ended, err = s.EndIn(ctx, q)
		return err
	}
	return still, func() { ended() }
}

// HideChecklist closes the list for good. Doing it again changes nothing.
func (s *Setup) HideChecklist(ctx context.Context) error {
	return s.set(ctx, func(q *gen.Queries) (int64, error) { return q.HideChecklist(ctx) })
}

// SetTested records that a test message got through a channel.
func (s *Setup) SetTested(ctx context.Context, channel notify.Channel) error {
	return s.set(ctx, func(q *gen.Queries) (int64, error) { return q.SetTestedChannel(ctx, string(channel)) })
}

// set publishes that there is something new if a row has changed.
func (s *Setup) set(ctx context.Context, change func(*gen.Queries) (int64, error)) error {
	var changed int64
	err := s.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		changed, err = change(q)
		return err
	})
	if err == nil && changed > 0 {
		s.bus.Publish(events.SetupUpdated{})
	}
	return err
}

// Watch publishes SetupUpdated whenever state returns something else than before, until ctx
// ends. Most of what the pages of the setup show belongs to other packages, which do not know
// that it matters here.
func (s *Setup) Watch(ctx context.Context, log *slog.Logger, state func(context.Context) (any, error)) {
	sub := s.bus.Subscribe()
	defer func() { sub.Close() }()
	var last any
	look := func(publish bool) {
		now, err := state(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.ErrorContext(ctx, "cannot find out how far the setup is", "err", err)
			}
			return
		}
		if publish && !reflect.DeepEqual(last, now) {
			s.bus.Publish(events.SetupUpdated{})
		}
		last = now
	}
	look(false)
	for {
		select {
		case <-ctx.Done():
			return
		case m, open := <-sub.C:
			changed, known := false, false
			if open {
				open = sub.Rest(m, func(e events.Event) {
					switch e.(type) {
					case events.JobProgress, events.ScanProgress, events.PreviewsProgress:
						// They come every second, and change nothing here.
					case events.SetupUpdated:
						known = true // everybody knows already
					default:
						changed = true
					}
				})
			}
			if !open { // it was too slow, so nobody knows what it has missed
				sub = s.bus.Subscribe()
				changed = true
			}
			if changed || known {
				look(changed)
			}
		}
	}
}
