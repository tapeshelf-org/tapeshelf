package setup_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func TestSetup(t *testing.T) {
	t.Parallel()
	st, bus := storetest.New(t), events.New()
	s, sub := setup.New(st, bus), bus.Subscribe()
	defer sub.Close()
	check := func(when string, err error, want setup.State, published int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		// The state is in the store, so a restart does not change it.
		if got, err := setup.New(st, bus).State(t.Context()); err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", when, got, err, want)
		}
		if got := len(sub.C); got != published {
			t.Errorf("%s: %d events, want %d", when, got, published)
		}
		for range len(sub.C) {
			if m := <-sub.C; m.Event != (events.SetupUpdated{}) {
				t.Errorf("%s: the event %v", when, m.Event)
			}
		}
	}
	ctx := t.Context()
	check("at first", nil, setup.State{}, 0)
	check("a message got through", s.SetTested(ctx, notify.Email), setup.State{Tested: notify.Email}, 1)
	check("another one", s.SetTested(ctx, notify.Email), setup.State{Tested: notify.Email}, 0)
	check("another channel", s.SetTested(ctx, notify.Ntfy), setup.State{Tested: notify.Ntfy}, 1)
	check("closed", s.HideChecklist(ctx), setup.State{ChecklistHidden: true, Tested: notify.Ntfy}, 1)
	check("closed again", s.HideChecklist(ctx), setup.State{ChecklistHidden: true, Tested: notify.Ntfy}, 0)
}
