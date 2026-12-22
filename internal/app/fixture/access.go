package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
)

// Me returns the member of the household who looks at the pages, as the proxy names them.
func (a *App) Me(context.Context) (access.Caller, error) {
	return access.Caller{Name: user, Via: access.ViaProxy, Scope: access.Admin}, nil
}

// Tokens returns the tokens of the scripts, and that of the computer workshop if it has the
// drive. Right after the setup, there is none.
func (a *App) Tokens(context.Context) ([]token.Token, error) {
	if a.scenario == FreshInstall {
		return nil, nil
	}
	tokens := []token.Token{
		// The script runs at night, before the backup of the catalog.
		{ID: "tok_7f3acron", Name: "nas-cron", Scope: access.Queue, CreatedAt: at(2025, time.December, 8, 19, 30), LastUsedAt: new(at(2026, time.December, 18, 2, 0))},
		{ID: "tok_home4ast", Name: "home-assistant", Scope: access.Read, CreatedAt: at(2026, time.January, 20, 20, 15), LastUsedAt: new(Now.Add(-5 * time.Minute))},
	}
	if a.scenario == AnotherComputer || a.scenario == ComputerOff {
		// The oldest one, because the first tape needed the drive. It is used only to connect.
		tokens = slices.Insert(tokens, 0, token.Token{
			ID: "tok_workshop", Name: workshopToken, Scope: access.Drive, CreatedAt: at(2025, time.December, 8, 19, 0), LastUsedAt: new(workshopSince),
		})
	}
	return tokens, nil
}

// CreateToken is refused, as every other action. So no page of demo mode ever has a
// secret.
func (a *App) CreateToken(context.Context, string, []string) (token.Token, config.Secret, error) {
	return token.Token{}, config.Secret{}, Refused()
}

// RevokeToken is refused, as every other action.
func (a *App) RevokeToken(context.Context, string) error { return Refused() }
