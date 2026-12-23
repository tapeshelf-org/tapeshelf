package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// TokenPrefix starts the secret of every API token.
const TokenPrefix = "ts_"

// ErrNobody is behind the refusal of a request that has neither a token nor a user from the proxy.
var ErrNobody = errors.New("the request does not say from whom it is")

// Gate finds out who sends a request.
type Gate struct {
	settings func(context.Context) (config.Settings, error)
	token    func(ctx context.Context, secret string) (Caller, error)
	hosts    []string
	origins  http.CrossOriginProtection
}

// NewGate returns a gate. It asks settings for every request, because the user can
// change them. token returns the caller with a secret, or a fault.Unauthorized.
// hosts is the value of TAPESHELF_HOSTS.
func NewGate(settings func(context.Context) (config.Settings, error), token func(ctx context.Context, secret string) (Caller, error), hosts string) *Gate {
	return &Gate{settings: settings, token: token, hosts: strings.Split(hosts, ",")}
}

// Middleware puts the caller into the context of every request that reaches next.
// It removes the credentials, so that nothing after it can read, believe or log
// them. Only Recheck looks at the original request again.
func (g *Gate) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Another website must not show tapeshelf in a frame, invisible under
		// something that invites a click. Such a click would come from tapeshelf.
		w.Header().Set("X-Frame-Options", "DENY")

		s, err := g.settings(r.Context())
		var caller Caller
		if err == nil {
			caller, err = g.identify(r, s.Access)
		}
		r = r.WithContext(context.WithValue(r.Context(), contextKey{}, result{caller, err, g, r}))
		r.Header = withoutCredentials(r.Header, s.Access.UserHeader.Value)
		next.ServeHTTP(w, r)
	})
}

// withoutCredentials returns a copy of h without the header Authorization, the one
// with the user, and those that some programs take for the latter because they
// write "_" for "-".
func withoutCredentials(h http.Header, userHeader string) http.Header {
	h = h.Clone()
	h.Del("Authorization")
	dashes := func(name string) string { return strings.ReplaceAll(name, "_", "-") }
	for name := range h {
		if strings.EqualFold(dashes(name), dashes(userHeader)) {
			delete(h, name)
		}
	}
	return h
}

// identify decides by the first rule that fits. The order is that of the table in
// docs/api.md.
func (g *Gate) identify(r *http.Request, settings config.AccessSettings) (Caller, error) {
	// Only the address of the connection counts. Anybody can send X-Forwarded-For.
	from := peer(r)
	proxy := settings.TrustedNetwork()
	throughProxy := proxy.Contains(from)

	// A token decides alone, also when it is wrong and when the proxy names a user.
	// Otherwise a token with a small scope would gain rights through the proxy.
	authorization := r.Header.Values("Authorization")
	if len(authorization) > 1 {
		return Caller{}, refuse("Send the header Authorization only once.", "%s sent the header Authorization %d times", from, len(authorization))
	}
	if secret, ok := bearer(authorization); ok {
		// A proxy can pass on a credential of its own, as oauth2-proxy does. That is
		// not meant for tapeshelf.
		if strings.HasPrefix(secret, TokenPrefix) || !throughProxy {
			return g.token(r.Context(), secret)
		}
	}

	switch {
	case throughProxy:
		// Without a user, the proxy lets somebody through who has not signed in.
		// That can be anybody on the internet, so TAPESHELF_PROXY_ONLY=false does
		// not help.
		header := settings.UserHeader.Value
		users := r.Header.Values(header)
		if len(users) != 1 || users[0] == "" {
			return Caller{}, refuse("The reverse proxy did not say who is signed in. The server log has the details.",
				"%w: the proxy %s must send the header %s once with a user, but sent it %d times or empty", ErrNobody, from, header, len(users))
		}
		if err := g.checkOrigin(r); err != nil {
			return Caller{}, err
		}
		// The name is stored and sent as JSON, which must be UTF-8.
		return Caller{Name: strings.ToValidUTF8(users[0], "\uFFFD"), Via: ViaProxy, Scope: Admin}, nil

	case proxy.IsValid() && settings.ProxyOnly.Value:
		return Caller{}, refuse("Sign in through the reverse proxy, or send an API token.",
			"%w: %s is not the trusted proxy, and the request has no token", ErrNobody, from)

	default:
		if err := g.checkHost(r); err != nil {
			return Caller{}, err
		}
		if err := g.checkOrigin(r); err != nil {
			return Caller{}, err
		}
		return Caller{Via: ViaOpen, Scope: Admin}, nil
	}
}

// refuse returns an error for a request without a valid caller. The reason goes
// only to the log, because it helps the owner and everybody who tries something.
func refuse(message, reason string, args ...any) error {
	f := fault.New(fault.Unauthorized, "%s", message)
	f.Cause = fmt.Errorf(reason, args...)
	return f
}

// peer returns the address at the other end of the connection. The zero address,
// which no network contains, stands for one that is not an IP address.
func peer(r *http.Request) netip.Addr {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	// An IPv4 address can come in IPv6 form. No network contains one with a zone.
	return from.Addr().Unmap().WithZone("")
}

func bearer(authorization []string) (secret string, ok bool) {
	if len(authorization) == 0 {
		return "", false
	}
	scheme, secret, _ := strings.Cut(authorization[0], " ")
	return strings.TrimSpace(secret), strings.EqualFold(scheme, "Bearer")
}

// checkOrigin refuses a request that another website makes the browser send. The
// browser adds the sign-in of the proxy to it, and an open instance needs none. A
// token needs no check: the browser never adds one by itself.
//
// http.CrossOriginProtection reads what the browser says about the origin. It lets
// GET pass, so GET must never change anything, and everything that does not come
// from a browser. It cannot see DNS rebinding; checkHost does.
func (g *Gate) checkOrigin(r *http.Request) error {
	if err := g.origins.Check(r); err != nil {
		return refuse("This request seems to come from another website, so it was refused. "+
			"If it came from a page of tapeshelf, the reverse proxy has to pass on the header Host.",
			"%w; Origin is %q and Host is %q", err, r.Header.Get("Origin"), r.Host)
	}
	return nil
}

// checkHost stops DNS rebinding: a website gives its own name the address of
// tapeshelf, so the browser takes tapeshelf for a part of that website and lets
// its scripts read and send everything. The name in the header Host is still that
// of the website. So without sign-in, a request must use a name that no website
// can have.
//
// With a user from the proxy this is not needed. The proxy has checked a sign-in,
// which the browser keeps for the real name only, and may send any name here.
func (g *Gate) checkHost(r *http.Request) error {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if _, err := netip.ParseAddr(host); err == nil || isPrivateName(host) || slices.Contains(g.hosts, host) {
		return nil
	}
	return refuse(fmt.Sprintf("tapeshelf does not know the name %q. Open it by its IP address, or add the name to TAPESHELF_HOSTS.", host),
		"the request was sent to the unknown name %q", host)
}

// privateNames are the endings that nobody can register on the internet: the ones
// reserved for this use, and the ones that RFC 6762, appendix G, found in use at
// home and in companies.
var privateNames = []string{
	"localhost", "local", "internal", "home.arpa",
	"lan", "home", "corp", "private", "intranet", "localdomain",
}

func isPrivateName(host string) bool {
	if !strings.Contains(host, ".") {
		return true // such as "nas", which only the own network can resolve
	}
	return slices.ContainsFunc(privateNames, func(ending string) bool { return strings.HasSuffix(host, "."+ending) })
}

// Announce writes to the log who can use tapeshelf with these settings.
func Announce(log *slog.Logger, settings config.AccessSettings) {
	if settings.TrustsNetwork() {
		log.Warn("the trusted proxy is a whole network: every address in it may name any user, also the gateway through which Docker passes on connections to a published port",
			"proxy", settings.TrustedProxy.Value, "help", "set "+settings.TrustedProxy.EnvVar+" to the address of the reverse proxy alone, such as 172.20.0.5")
	}
	switch {
	case settings.TrustedProxy.Value == "":
		log.Warn("there is no sign-in: everybody who can reach this address can do everything, also erase tapes",
			"help", "set "+settings.TrustedProxy.EnvVar+" to the address of a reverse proxy that handles sign-in")
	case !settings.ProxyOnly.Value:
		log.Warn("there is no sign-in for requests that bypass the reverse proxy: they can do everything, also erase tapes",
			"proxy", settings.TrustedProxy.Value, "help", "set "+settings.ProxyOnly.EnvVar+" to true")
	default:
		log.Info("sign-in through the reverse proxy", "proxy", settings.TrustedProxy.Value, "header", settings.UserHeader.Value)
	}
}
