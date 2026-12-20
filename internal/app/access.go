package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/token"
)

// Methods that record who did something get the name from access.From(ctx).

// Me returns who sent the request to which ctx belongs.
func (a *App) Me(ctx context.Context) (access.Caller, error) { return access.From(ctx) }

// StillAllowed is for a response that stays open, such as an event stream. A
// request is checked only when it starts, so the stream calls this with every
// heartbeat and ends when it returns an error, such as after the token was
// revoked, or after a change of the settings that closes an open instance.
func (a *App) StillAllowed(ctx context.Context) error {
	caller, err := access.From(ctx)
	if err != nil {
		return err
	}
	if caller.Token == "" {
		return access.Recheck(ctx)
	}
	return a.tokens.StillValid(ctx, caller.Token)
}

// Tokens returns all API tokens, the oldest first.
func (a *App) Tokens(ctx context.Context) ([]token.Token, error) { return a.tokens.List(ctx) }

// CreateToken adds an API token with the largest of scopes. The secret cannot be
// read again.
func (a *App) CreateToken(ctx context.Context, name string, scopes []string) (token.Token, config.Secret, error) {
	made, secret, err := a.tokens.Create(ctx, name, scopes)
	if err == nil {
		a.publish(events.TokensChanged{})
	}
	return made, secret, err
}

// RevokeToken makes a token useless at once, or returns a fault.NotFound.
func (a *App) RevokeToken(ctx context.Context, id string) error {
	err := a.tokens.Revoke(ctx, id)
	if err == nil {
		a.publish(events.TokensChanged{})
	}
	return err
}

// CallerWithToken is for access.Gate. See token.Tokens.Caller.
func (a *App) CallerWithToken(ctx context.Context, secret string) (access.Caller, error) {
	return a.tokens.Caller(ctx, secret)
}
