package token

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

func newTokens(t *testing.T, st *store.Store) *Tokens {
	return New(slog.New(slog.NewTextHandler(t.Output(), nil)), st)
}

func create(t *testing.T, tokens *Tokens, name string, scopes ...string) (Token, string) {
	t.Helper()
	token, secret, err := tokens.Create(t.Context(), name, scopes)
	if err != nil {
		t.Fatal(err)
	}
	return token, secret.Reveal()
}

func hashed(secret string) string {
	hash := access.HashOf(secret)
	return string(hash[:])
}

func isUnauthorized(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.Unauthorized
}

func TestLifeOfAToken(t *testing.T) {
	st := storetest.New(t)
	tokens := newTokens(t, st)
	cron, secret := create(t, tokens, "nas-cron", "read", "manage", "queue")
	_, other := create(t, tokens, "home-assistant", "read")
	if !regexp.MustCompile(`^ts_[A-Z2-7]{26}$`).MatchString(secret) || !regexp.MustCompile(`^tok_[a-z2-7]{8}$`).MatchString(cron.ID) || secret == other {
		t.Errorf("the token %s has the secret %s, and another one %s", cron.ID, secret, other)
	}

	// A new start of the server.
	tokens = newTokens(t, st)
	want := access.Caller{Name: "nas-cron", Via: access.ViaToken, Scope: access.Manage, Token: cron.ID}
	if got, err := tokens.Caller(t.Context(), secret); err != nil || got != want {
		t.Errorf("Caller = %+v, %v, want %+v", got, err, want)
	}
	if err := tokens.StillValid(t.Context(), cron.ID); err != nil {
		t.Errorf("StillValid = %v", err)
	}
	for _, wrong := range []string{"", "ts_", cron.ID, strings.ToLower(secret), secret + " ", secret[:28], hashed(secret)} {
		if got, err := tokens.Caller(t.Context(), wrong); !isUnauthorized(err) || got != (access.Caller{}) {
			t.Errorf("Caller(%q) = %+v, %v, want a fault.Unauthorized", wrong, got, err)
		}
	}

	if err := tokens.Revoke(t.Context(), cron.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Caller(t.Context(), secret); !isUnauthorized(err) {
		t.Errorf("Caller of a revoked token = %v, want a fault.Unauthorized", err)
	}
	if err := tokens.StillValid(t.Context(), cron.ID); !isUnauthorized(err) {
		t.Errorf("StillValid of a revoked token = %v, want a fault.Unauthorized", err)
	}
	if list, err := tokens.List(t.Context()); err != nil || len(list) != 1 || list[0].Name != "home-assistant" {
		t.Errorf("List = %+v, %v, want only home-assistant", list, err)
	}
	// The name is free again.
	create(t, tokens, "nas-cron", "read")
}

// A token for a drive has no other scope.
func TestATokenForADrive(t *testing.T) {
	t.Parallel()
	tokens := newTokens(t, storetest.New(t))
	agent, secret := create(t, tokens, "garage", "drive", "drive")
	if got, err := tokens.Caller(t.Context(), secret); err != nil || agent.Scope != access.Drive || got.Scope != access.Drive {
		t.Errorf("the token is %+v, and its caller %+v, %v", agent, got, err)
	}
	for _, mixed := range [][]string{{"drive", "read"}, {"admin", "drive"}} {
		_, _, err := tokens.Create(t.Context(), "mixed", mixed)
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.BadRequest {
			t.Errorf("a token with %v: %v", mixed, err)
		}
	}
}

// A computer has a token from before the catalog was lost. Whoever accepts it knows only the hash.
func TestAcceptAToken(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	tokens := newTokens(t, st)
	secret := access.NewSecret()
	unknown := func(secret string) *Unknown {
		t.Helper()
		_, err := tokens.Caller(t.Context(), secret)
		u, ok := errors.AsType[*Unknown](err)
		if !isUnauthorized(err) || !ok {
			t.Fatalf("Caller = %v, want an Unknown", err)
		}
		hash := access.HashOf(secret)
		// The log prints the error and its cause.
		for _, text := range []string{fmt.Sprintf("%v %+v", err, err), fmt.Sprintf("%v %+v %#v", u, *u, u.Hash), fmt.Sprintf("%#v", *u)} {
			if strings.Contains(text, secret) || strings.Contains(text, fmt.Sprintf("%x", hash[:4])) || strings.Contains(text, fmt.Sprint(hash[0], " ", hash[1], " ", hash[2])) {
				t.Errorf("the error has the token or its hash: %s", text)
			}
		}
		return u
	}
	conflict := func(what string, err error) {
		t.Helper()
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
			t.Errorf("%s: %v, want a conflict", what, err)
		}
	}
	u := unknown(secret)
	if u.Hash != access.HashOf(secret) || !u.Revoked.IsZero() || u.Name != "" {
		t.Errorf("an unknown token is %+v", u)
	}
	// What has not the form of a token is only wrong.
	for _, text := range []string{"ts_old", secret + "x", strings.ToLower(secret), "ts_" + strings.Repeat("1", 26)} {
		_, err := tokens.Caller(t.Context(), text)
		if _, ok := errors.AsType[*Unknown](err); ok || !isUnauthorized(err) {
			t.Errorf("Caller(%q) = %v", text, err)
		}
	}

	create(t, tokens, "workshop, accepted", "read")
	accepted, err := tokens.Accept(t.Context(), "workshop, accepted", u.Hash)
	if err != nil || accepted.Scope != access.Drive || accepted.Name != "workshop, accepted 2" {
		t.Fatalf("Accept = %+v, %v", accepted, err)
	}
	if c, err := tokens.Caller(t.Context(), secret); err != nil || c.Scope != access.Drive || c.Token != accepted.ID || c.Name != accepted.Name {
		t.Errorf("the caller is %+v, %v", c, err)
	}
	_, err = tokens.Accept(t.Context(), "again", u.Hash)
	conflict("a token that is here", err)

	// After it was revoked, it is known as such, and stays revoked.
	if err := tokens.Revoke(t.Context(), accepted.ID); err != nil {
		t.Fatal(err)
	}
	if u := unknown(secret); time.Since(u.Revoked) > time.Minute || u.Name != accepted.Name {
		t.Errorf("a revoked token is %+v", u)
	}
	_, err = tokens.Accept(t.Context(), "again", u.Hash)
	conflict("a revoked token", err)
	if list, err := tokens.List(t.Context()); err != nil || len(list) != 1 {
		t.Errorf("List = %+v, %v", list, err)
	}
}

// The catalog is copied to every tape, so it must not have a secret in any form
// that can be turned back.
func TestTheSecretIsNotInTheCatalog(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tokens := newTokens(t, st)
	_, secret := create(t, tokens, "nas-cron", "admin")
	if _, err := tokens.Caller(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(content, []byte("nas-cron")) || !bytes.Contains(content, []byte(hashed(secret))) {
		t.Fatal("the token is not in the catalog, so this test proves nothing")
	}
	if bytes.Contains(content, []byte(secret[len(access.TokenPrefix):])) {
		t.Error("the catalog has the secret in clear")
	}
}

func TestLastUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := storetest.New(t)
		tokens := newTokens(t, st)
		_, secret := create(t, tokens, "nas-cron", "read")
		start := time.Now()
		lastUse := func() *time.Time {
			list, err := tokens.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return list[0].LastUsedAt
		}
		if got := lastUse(); got != nil {
			t.Errorf("a new token was used at %v", got)
		}
		// A request every second for 90 seconds.
		for range 90 {
			if _, err := tokens.Caller(t.Context(), secret); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
		}
		if got := lastUse(); got == nil || !got.Equal(start.Add(time.Minute)) {
			t.Errorf("last use = %v, want one minute after %v", got, start)
		}
	})
}

// The race detector watches this.
func TestSimultaneousUse(t *testing.T) {
	st := storetest.New(t)
	tokens := newTokens(t, st)
	token, secret := create(t, tokens, "nas-cron", "read")
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := tokens.Caller(t.Context(), secret); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	tokens.mu.Lock()
	defer tokens.mu.Unlock()
	if len(tokens.used) != 1 || tokens.used[token.ID].IsZero() {
		t.Errorf("used = %v, want the time of the token", tokens.used)
	}
}

func TestTheSecretIsHardToPrint(t *testing.T) {
	_, secret, err := newTokens(t, storetest.New(t)).Create(t.Context(), "a", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if text := fmt.Sprintf("%v %+v %#v %s", secret, secret, secret, secret); strings.Contains(text, secret.Reveal()) {
		t.Errorf("fmt prints the secret: %s", text)
	}
}
