// Package token keeps the API tokens, with which scripts sign in.
//
// A secret is "ts_" and 26 random characters, which is 130 bits. The catalog has
// only its SHA-256, because the catalog is copied to the NAS and to every tape. A
// slow hash such as bcrypt protects passwords, which can be guessed from a list.
// Nobody can guess 130 random bits, however fast the hash is, so it would only
// slow down every request.
//
// A revoked token leaves its hash and its name. So a computer that still sends it does not look like
// one with a token that nobody knows, which a person may accept: see Accept.
package token

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

const (
	// usedEvery is how exact LastUsedAt is. A write for every request would wear
	// out the disk for a script that asks every second.
	usedEvery = time.Minute
	maxName   = 100 // characters
)

// Token is an API token without its secret.
type Token struct {
	ID         string
	Name       string // no two tokens have the same
	Scope      access.Scope
	CreatedAt  time.Time
	LastUsedAt *time.Time // up to a minute old; nil before the first use
}

// Tokens are the tokens in a store. It is safe for concurrent use.
type Tokens struct {
	log   *slog.Logger
	store *store.Store

	mu sync.Mutex
	// used has the last time that was stored for each token since the start.
	used map[string]time.Time
}

func New(log *slog.Logger, st *store.Store) *Tokens {
	return &Tokens{log: log, store: st, used: map[string]time.Time{}}
}

// List returns all tokens, the oldest first.
func (t *Tokens) List(ctx context.Context) ([]Token, error) {
	rows, err := t.store.Read().ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	tokens := make([]Token, len(rows))
	for i, row := range rows {
		tokens[i] = fromRow(row)
	}
	return tokens, nil
}

func fromRow(row gen.Token) Token {
	token := Token{ID: row.ID, Name: row.Name, Scope: access.Scope(row.Scope), CreatedAt: time.Unix(row.CreatedAt, 0)}
	if row.LastUsedAt != nil {
		used := time.Unix(*row.LastUsedAt, 0)
		token.LastUsedAt = &used
	}
	return token
}

// Create adds a token with the largest of scopes, which includes the others. The
// secret is not stored, so this is the only time that anybody sees it.
func (t *Tokens) Create(ctx context.Context, name string, scopes []string) (Token, config.Secret, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return Token{}, config.Secret{}, fault.Invalid("name", "must be one line with 1 to 100 characters.")
	}
	scope, err := largest(scopes)
	if err != nil {
		return Token{}, config.Secret{}, err
	}

	secret := access.NewSecret()
	row := newRow(name, scope, access.HashOf(secret))
	err = t.store.WriteTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListTokens(ctx)
		if err != nil {
			return err
		}
		// The history of jobs shows only the name.
		if slices.ContainsFunc(rows, func(other gen.Token) bool { return other.Name == name }) {
			return fault.New(fault.Conflict, "There is already a token with the name %s. Revoke it first or use another name.", name)
		}
		return q.AddToken(ctx, row)
	})
	if err != nil {
		return Token{}, config.Secret{}, err
	}
	return made(row), config.NewSecret(secret), nil
}

func newRow(name string, scope access.Scope, hash access.TokenHash) gen.AddTokenParams {
	// The id is not a secret. 40 bits are enough to never see the same twice.
	return gen.AddTokenParams{ID: "tok_" + strings.ToLower(rand.Text()[:8]), Name: name, Scope: string(scope), Hash: hash[:], CreatedAt: time.Now().Unix()}
}

func made(row gen.AddTokenParams) Token {
	return fromRow(gen.Token{ID: row.ID, Name: row.Name, Scope: row.Scope, CreatedAt: row.CreatedAt})
}

// Accept adds a token of which only the hash is known: somebody has recognised the computer that sends
// it. It can only connect a drive, whatever it could do where it was made. It gets the name, with a number
// behind it if another token has that already.
//
// A token that is here already, or was revoked here, is refused with a fault.Conflict.
func (t *Tokens) Accept(ctx context.Context, name string, hash access.TokenHash) (Token, error) {
	row := newRow(name, access.Drive, hash)
	err := t.store.WriteTx(ctx, func(q *gen.Queries) error {
		if _, err := q.GetRevokedToken(ctx, hash[:]); err == nil {
			return fault.New(fault.Conflict, "The token of this computer was revoked, so it cannot be accepted. Make a new one for it.")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rows, err := q.ListTokens(ctx)
		if err != nil {
			return err
		}
		taken := map[string]bool{}
		for _, other := range rows {
			if bytes.Equal(other.Hash, hash[:]) {
				return fault.New(fault.Conflict, "The token of this computer is accepted already, with the name %s.", other.Name)
			}
			taken[other.Name] = true
		}
		for n := 2; taken[row.Name]; n++ {
			row.Name = fmt.Sprintf("%s %d", name, n)
		}
		return q.AddToken(ctx, row)
	})
	if err != nil {
		return Token{}, err
	}
	return made(row), nil
}

func largest(scopes []string) (access.Scope, error) {
	var result access.Scope
	for _, s := range scopes {
		scope := access.Scope(s)
		if scope == access.Drive {
			// The computer with a drive must not be able to do anything else with it.
			if len(slices.Compact(slices.Clone(scopes))) > 1 {
				return "", fault.Invalid("scopes", "must be drive alone: a token for a drive has no other scope.")
			}
			return scope, nil
		}
		if !slices.Contains(access.Scopes, scope) {
			return "", fault.Invalid("scopes", "must be a list of read, queue, manage and admin, or drive alone.")
		}
		if scope.Includes(result) || result == "" {
			result = scope
		}
	}
	if result == "" {
		return "", fault.Invalid("scopes", "must have at least one of read, queue, manage and admin, or drive alone.")
	}
	return result, nil
}

// Revoke deletes a token, and keeps only that it was revoked. It works for no request that starts after this.
func (t *Tokens) Revoke(ctx context.Context, id string) error {
	return t.store.WriteTx(ctx, func(q *gen.Queries) error {
		row, err := q.GetToken(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(fault.NotFound, "There is no token %s.", id)
		} else if err != nil {
			return err
		}
		if err := q.AddRevokedToken(ctx, gen.AddRevokedTokenParams{Hash: row.Hash, Name: row.Name, RevokedAt: time.Now().Unix()}); err != nil {
			return err
		}
		_, err = q.DeleteToken(ctx, id)
		return err
	})
}

// Unknown is the Cause of the fault.Unauthorized of Caller for a secret that has the form of one, but
// that no token has. It has the hash and never the secret, and its text has neither.
type Unknown struct {
	Hash access.TokenHash
	// Revoked is when a token with this secret was revoked here, and Name the name that it had. Revoked is zero if
	// there never was one.
	Revoked time.Time
	Name    string
}

func (u *Unknown) Error() string {
	if u.Revoked.IsZero() {
		return "no token has this secret"
	}
	return "the token with this secret was revoked"
}

// Caller returns who has the secret, and remembers that the token was used. The
// error is a fault.Unauthorized when nobody has it, also after Revoke.
//
// The database searches for the hash. How long that takes can say something about
// the hash of a wrong secret, but nobody can find a secret for a given hash.
func (t *Tokens) Caller(ctx context.Context, secret string) (access.Caller, error) {
	hash := access.HashOf(secret)
	row, err := t.store.Read().GetTokenByHash(ctx, hash[:])
	if errors.Is(err, sql.ErrNoRows) && access.IsSecret(secret) {
		return access.Caller{}, t.unknown(ctx, hash)
	} else if err != nil {
		return access.Caller{}, unlessMissing(err)
	}
	t.noteUse(ctx, row.ID)
	return access.Caller{Name: row.Name, Via: access.ViaToken, Scope: access.Scope(row.Scope), Token: row.ID}, nil
}

// unknown says what is known of a secret that no token has.
func (t *Tokens) unknown(ctx context.Context, hash access.TokenHash) error {
	u := &Unknown{Hash: hash}
	f := fault.New(fault.Unauthorized, wrongOrRevoked)
	f.Cause = u
	switch row, err := t.store.Read().GetRevokedToken(ctx, hash[:]); {
	case err == nil:
		u.Revoked, u.Name = time.Unix(row.RevokedAt, 0), row.Name
		f.Message = "The API token was revoked on " + u.Revoked.Format(time.DateOnly) + ". Make a new one."
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	return f
}

const wrongOrRevoked = "The API token is wrong or was revoked."

// StillValid returns a fault.Unauthorized when the token with this id was revoked.
func (t *Tokens) StillValid(ctx context.Context, id string) error {
	_, err := t.store.Read().GetToken(ctx, id)
	return unlessMissing(err)
}

func unlessMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		f := fault.New(fault.Unauthorized, wrongOrRevoked)
		f.Cause = errors.New("no token has this secret")
		return f
	}
	return err
}

// noteUse stores the time, but not more than once in usedEvery. A failure must
// not stop the request.
func (t *Tokens) noteUse(ctx context.Context, id string) {
	now := time.Now()
	t.mu.Lock()
	due := now.Sub(t.used[id]) >= usedEvery
	if due {
		t.used[id] = now
	}
	t.mu.Unlock()
	if !due {
		return
	}
	ctx = context.WithoutCancel(ctx)
	seconds := now.Unix()
	err := t.store.WriteTx(ctx, func(q *gen.Queries) error {
		return q.SetTokenUsed(ctx, gen.SetTokenUsedParams{LastUsedAt: &seconds, ID: id})
	})
	if err != nil {
		t.log.WarnContext(ctx, "cannot store when an API token was used", "token", id, "err", err)
	}
}
