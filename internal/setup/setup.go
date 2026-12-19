// Package setup remembers what belongs to the setup and the first day, and to nothing else:
// whether the user still wants to see the list of what is left to do, and whether a test
// message got through. It owns the table setup_state.
package setup

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// State is what is remembered.
type State struct {
	// ChecklistHidden means that the user has closed the list, for good.
	ChecklistHidden bool
	// Tested is the channel through which a test message got the last time, or "".
	Tested notify.Channel
}

// Setup keeps the State in a store. It is safe for concurrent use.
type Setup struct {
	store *store.Store
	bus   *events.Bus
}

// New returns the setup of st.
func New(st *store.Store, bus *events.Bus) *Setup { return &Setup{st, bus} }

// State returns what is remembered.
func (s *Setup) State(ctx context.Context) (State, error) {
	row, err := s.store.Read().GetSetupState(ctx)
	return State{ChecklistHidden: row.ChecklistHidden != 0, Tested: notify.Channel(row.TestedChannel)}, err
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
