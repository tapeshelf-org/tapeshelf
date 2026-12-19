package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/token"
)

// Token is an API token in JSON, without its secret.
type Token struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Scopes     []access.Scope `json:"scopes"`
	CreatedAt  time.Time      `json:"created_at"`
	LastUsedAt *time.Time     `json:"last_used_at"`
}

// NewToken is the answer to the request that creates a token.
type NewToken struct {
	Token
	Secret string `json:"secret"`
}

func toToken(t token.Token) Token {
	result := Token{ID: t.ID, Name: t.Name, Scopes: t.Scope.List(), CreatedAt: t.CreatedAt.UTC()}
	if t.LastUsedAt != nil {
		used := t.LastUsedAt.UTC()
		result.LastUsedAt = &used
	}
	return result
}

func (a *API) listTokens(r *http.Request) (*response, error) {
	tokens, err := a.app.Tokens(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(tokens, toToken))
}

func (a *API) createToken(r *http.Request) (*response, error) {
	var body struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	created, secret, err := a.app.CreateToken(r.Context(), body.Name, body.Scopes)
	if err != nil {
		return nil, err
	}
	return createdOnce(NewToken{toToken(created), secret.Reveal()})
}

func (a *API) revokeToken(r *http.Request) (*response, error) {
	if err := a.app.RevokeToken(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}
