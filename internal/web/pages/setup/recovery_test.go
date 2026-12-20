package setup

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// needs is an application whose catalog can come back from the tapes, or not.
type needs bool

func (n needs) RecoveryNeeded(context.Context) (bool, error) { return bool(n), nil }

// Each step leads to the recovery while a tape of a lost library is there, and only then.
// The golden files of the pages show that every step has the fragment.
func TestTheSetupLeadsToTheRecovery(t *testing.T) {
	check(t, "recovery-needed", Recovery(true))
	a := fixture.Open(fixture.FreshInstall)
	for _, needed := range []bool{true, false} {
		rd := render.New(slog.New(slog.DiscardHandler))
		live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
		AddRecovery(live, needs(needed))
		html := ask(NewStorage(rd, live, a).Page, "GET", routes.SetupStorage()).Body.String()
		if leads := strings.Contains(html, `href="`+routes.Recovery()+`"`); leads != needed {
			t.Errorf("the page leads to the recovery: %t, want %t", leads, needed)
		}
	}
}
