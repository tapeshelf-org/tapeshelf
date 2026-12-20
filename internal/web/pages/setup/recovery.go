package setup

import (
	"context"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// recoveryID is the fragment above every step that leads to the recovery.
const recoveryID = "setup-recovery"

// RecoveryApp is what every step needs.
type RecoveryApp interface {
	RecoveryNeeded(ctx context.Context) (bool, error)
}

// AddRecovery registers the fragment that all steps have. Other pages lead to the recovery by
// themselves when somebody opens them. A step that is open only says it: somebody may be typing
// there, and a new library is a choice too.
func AddRecovery(live *sse.Live, a RecoveryApp) {
	live.Add(recoveryID, access.Read, func(ctx context.Context) (templ.Component, error) {
		needed, err := a.RecoveryNeeded(ctx)
		return Recovery(needed), err
	}, events.SetupUpdated{})
}

// shell is the frame of a step. Call it last, like sse.Page.Setup.
func shell(p *sse.Page, title string, step layout.SetupStep) layout.SetupVM {
	notice := p.Fragment(recoveryID)
	vm := p.Setup(title, step)
	vm.Notice = notice
	return vm
}
