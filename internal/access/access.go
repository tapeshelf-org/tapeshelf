// Package access decides who may do what. It is the only door to a program that
// can erase tapes.
//
// A Gate looks at every request first. It finds out who sent it and puts the
// Caller, or the reason why there is none, into the context. It never answers
// itself: every route declares a Scope, and web and api call Check with it before
// their handler runs. So each of them answers in its own form, and a route that
// is open, such as /healthz, stays open.
//
// "Access" in docs/api.md has the table of all decisions. The test of the whole
// application in cmd/tapeshelf/access_test.go covers every row of it.
package access

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// Scope is what a token may do, or what a route requires. Each one of Scopes includes
// the ones before it. Drive stands beside them.
type Scope string

const (
	Read   Scope = "read"   // everything that changes nothing, except the list of tokens
	Queue  Scope = "queue"  // jobs, eject, answering problems
	Manage Scope = "manage" // collections, tapes, places, trips, labels, the plan
	Admin  Scope = "admin"  // settings, tokens, recovery, setup, drive roles

	// Drive is for the computer with a tape drive, see docs/drive-agent.md. It includes no other
	// scope, and no other scope includes it, so a token with it can do nothing else, and nobody
	// else can connect a drive. A token with it has no other scope.
	Drive Scope = "drive"

	// None is for a route that is open to everybody. No caller has it.
	None Scope = "none"
)

// Scopes are the row of scopes that people and scripts have, the smallest first.
var Scopes = []Scope{Read, Queue, Manage, Admin}

// Exists says whether s is one of Scopes or Drive.
func (s Scope) Exists() bool { return s == Drive || slices.Contains(Scopes, s) }

// Includes says whether someone with the scope s may do what needs the other one.
// It is false for a scope that does not exist, such as an empty one.
func (s Scope) Includes(other Scope) bool {
	if s == Drive || other == Drive {
		return s == other
	}
	needed := slices.Index(Scopes, other)
	return needed >= 0 && slices.Index(Scopes, s) >= needed
}

// List returns s and every scope that it includes, the smallest first.
func (s Scope) List() []Scope {
	if s == Drive {
		return []Scope{Drive}
	}
	return slices.Clone(Scopes[:slices.Index(Scopes, s)+1])
}

// Via says how a caller was recognised.
type Via string

const (
	ViaProxy Via = "proxy" // the reverse proxy named the user
	ViaToken Via = "token"
	// ViaOpen is for everybody who can reach an instance without sign-in.
	ViaOpen Via = "open"
)

// Caller is who sent a request.
type Caller struct {
	// Name is for people, such as in the history of jobs: the user, or the name of
	// the token. It is empty with ViaOpen.
	Name  string
	Via   Via
	Scope Scope
	// Token is the id of the token, and empty without one.
	Token string
}

// Key identifies the caller among all others. Names do not: a token can have the
// name of a user.
func (c Caller) Key() string {
	if c.Via == ViaToken {
		return string(c.Via) + ":" + c.Token
	}
	return string(c.Via) + ":" + c.Name
}

type contextKey struct{}

type result struct {
	caller Caller
	err    error
	// The gate that has decided, and the request as it arrived. Both are nil without
	// a gate, as in tests.
	gate    *Gate
	request *http.Request
}

// With returns a context for requests of caller.
func With(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, contextKey{}, result{caller: caller})
}

// WithoutCaller returns ctx without its caller, as it is for work that nobody has
// asked for. What is loaded with it cannot depend on who asks.
func WithoutCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, nil)
}

// From returns who sent the request to which ctx belongs. The error says why that
// is not known; the Caller is then empty. Work that nobody asked for, such as a
// scheduled job, has no caller either.
func From(ctx context.Context) (Caller, error) {
	r, ok := ctx.Value(contextKey{}).(result)
	if !ok {
		return Caller{}, fault.New(fault.Unauthorized, "Nobody has checked who sent this request.")
	}
	return r.caller, r.err
}

// Recheck judges the request of ctx once more, with the settings as they are now.
// It is for a response that stays open. It does not look at a token again, because
// tokens do not depend on settings.
func Recheck(ctx context.Context) error {
	r, _ := ctx.Value(contextKey{}).(result)
	if r.gate == nil {
		return r.err
	}
	s, err := r.gate.settings(ctx)
	if err != nil {
		return err
	}
	return RecheckWith(ctx, s.Access)
}

// RecheckWith is Recheck with settings that are not in effect yet. It says whether
// a change would lock out whoever makes it.
func RecheckWith(ctx context.Context, settings config.AccessSettings) error {
	_, err := CallerWith(ctx, settings)
	return err
}

// CallerWith returns who would have sent the request of ctx if settings had been in
// effect when it arrived. After a change of the sign-in, the caller in ctx is the one from
// before.
func CallerWith(ctx context.Context, settings config.AccessSettings) (Caller, error) {
	r, _ := ctx.Value(contextKey{}).(result)
	if r.gate == nil || r.err != nil || r.caller.Via == ViaToken {
		return r.caller, r.err
	}
	return r.gate.identify(r.request, settings)
}

// Check returns an error when the caller of ctx may not use a route with the given
// scope. It refuses everybody if the route declares none.
func Check(ctx context.Context, needed Scope) error {
	if needed == None {
		return nil
	}
	caller, err := From(ctx)
	if err != nil {
		return err
	}
	if !needed.Exists() {
		return fmt.Errorf("the route declares the scope %q, which does not exist", needed)
	}
	if !caller.Scope.Includes(needed) {
		f := fault.New(fault.ForbiddenScope, "This needs an API token with the scope %s.", needed)
		f.Details = map[string]any{"scope": needed}
		return f
	}
	return nil
}

// Address returns the address under which the caller of ctx has opened tapeshelf,
// such as "http://nas:8420", for links that other devices follow. It is empty when
// that is not certain. Everybody can write any name into the header Host, so this
// accepts only names that no website can have, as Gate does without a sign-in.
//
// A proxy can send a name that works only between it and tapeshelf, and it does
// not say whether it is opened with https, so there is no address behind one.
func Address(ctx context.Context) string {
	r, _ := ctx.Value(contextKey{}).(result)
	if r.gate == nil || r.err != nil || r.gate.checkHost(r.request) != nil {
		return ""
	}
	s, err := r.gate.settings(ctx)
	if err != nil || s.Access.TrustedNetwork().Contains(peer(r.request)) {
		return ""
	}
	u, err := url.Parse("http://" + strings.ToLower(r.request.Host))
	if err != nil || u.Host == "" {
		return ""
	}
	name := u.Hostname()
	if address, err := netip.ParseAddr(name); err == nil {
		if !address.IsPrivate() || address.Zone() != "" {
			return "" // a computer on the internet, or only this one
		}
	} else if !hostName.MatchString(name) || name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return ""
	}
	return u.String()
}

var hostName = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)
