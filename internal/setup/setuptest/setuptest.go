// Package setuptest is for the tests of everything that only works when the setup has ended.
package setuptest

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// Done returns the setup of st, and ends it as the user does.
func Done(t testing.TB, st *store.Store, bus *events.Bus) *setup.Setup {
	t.Helper()
	s := setup.New(st, bus)
	if err := s.End(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}
