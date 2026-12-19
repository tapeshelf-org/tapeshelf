package fixture

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/token"
)

// Me returns the member of the household who looks at the pages, as the proxy names them.
func (a *App) Me(context.Context) (access.Caller, error) {
	return access.Caller{Name: user, Via: access.ViaProxy, Scope: access.Admin}, nil
}

// Tokens returns the tokens of the scripts. Right after the setup, there is none.
func (a *App) Tokens(context.Context) ([]token.Token, error) {
	if a.scenario == FreshInstall {
		return nil, nil
	}
	return []token.Token{
		// The script runs at night, before the backup of the catalog.
		{ID: "tok_7f3acron", Name: "nas-cron", Scope: access.Queue, CreatedAt: at(2025, time.December, 8, 19, 30), LastUsedAt: new(at(2026, time.December, 18, 2, 0))},
		{ID: "tok_home4ast", Name: "home-assistant", Scope: access.Read, CreatedAt: at(2026, time.January, 20, 20, 15), LastUsedAt: new(Now.Add(-5 * time.Minute))},
	}, nil
}

// CreateToken is refused, as every other action. So no page of demo mode ever has a
// secret.
func (a *App) CreateToken(context.Context, string, []string) (token.Token, config.Secret, error) {
	return token.Token{}, config.Secret{}, Refused()
}

// RevokeToken is refused, as every other action.
func (a *App) RevokeToken(context.Context, string) error { return Refused() }
