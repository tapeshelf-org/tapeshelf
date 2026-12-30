package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

func TestScopesAreNested(t *testing.T) {
	for i, has := range Scopes {
		for j, needed := range Scopes {
			if got := has.Includes(needed); got != (i >= j) {
				t.Errorf("%s includes %s: %v", has, needed, got)
			}
		}
		if got := has.List(); !slices.Equal(got, Scopes[:i+1]) {
			t.Errorf("the scopes of %s are %v", has, got)
		}
	}
	for _, unknown := range []Scope{"", "root", None} {
		if Admin.Includes(unknown) || unknown.Includes(Read) || unknown.Includes(unknown) || len(unknown.List()) != 0 {
			t.Errorf("the scope %q gives or gets rights", unknown)
		}
	}
}

// Drive includes nothing, and nothing includes it.
func TestDriveStandsBeside(t *testing.T) {
	for _, other := range Scopes {
		if Drive.Includes(other) || other.Includes(Drive) {
			t.Errorf("%s and %s include each other", Drive, other)
		}
	}
	if !Drive.Includes(Drive) || !slices.Equal(Drive.List(), []Scope{Drive}) || !Drive.Exists() {
		t.Errorf("%s is %v", Drive, Drive.List())
	}
	as := func(scope Scope) context.Context { return With(t.Context(), Caller{Scope: scope}) }
	if codeOf(Check(as(Admin), Drive)) != fault.ForbiddenScope || codeOf(Check(as(Drive), Read)) != fault.ForbiddenScope {
		t.Error("the scope drive is mixed with the others")
	}
	if err := Check(as(Drive), Drive); err != nil {
		t.Error(err)
	}
}

func codeOf(err error) fault.Code {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f.Code
	}
	if err != nil {
		return fault.Internal
	}
	return ""
}

func TestCheck(t *testing.T) {
	nobody := t.Context()
	as := func(scope Scope) context.Context { return With(t.Context(), Caller{Scope: scope}) }
	for _, tt := range []struct {
		name   string
		ctx    context.Context
		needed Scope
		want   fault.Code
	}{
		{"enough", as(Manage), Queue, ""},
		{"too small", as(Queue), Manage, fault.ForbiddenScope},
		{"stored scope that does not exist", as("root"), Read, fault.ForbiddenScope},
		{"open route", nobody, None, ""},
		{"nobody", nobody, Read, fault.Unauthorized},
		{"nobody on a route without a scope", nobody, "", fault.Unauthorized},
		{"route without a scope", as(Admin), "", fault.Internal},
		{"route with a scope that does not exist", as(Admin), "root", fault.Internal},
	} {
		if got := codeOf(Check(tt.ctx, tt.needed)); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestKeysOfCallersDiffer(t *testing.T) {
	callers := []Caller{
		{Via: ViaOpen}, {Via: ViaProxy, Name: "a"}, {Via: ViaProxy, Name: "b"},
		{Via: ViaToken, Name: "a", Token: "b"}, {Via: ViaToken, Name: "a", Token: "c"},
	}
	seen := map[string]bool{}
	for _, c := range callers {
		if seen[c.Key()] {
			t.Errorf("%+v has the key %q of another caller", c, c.Key())
		}
		seen[c.Key()] = true
	}
}

// secret is the only token that the gate under test knows.
const secret = "ts_good"

func gate(t *testing.T, environ ...string) *Gate {
	t.Helper()
	cfg, err := config.Load(append(environ, "TAPESHELF_DATA_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	token := func(_ context.Context, given string) (Caller, error) {
		if given != secret {
			return Caller{}, fault.New(fault.Unauthorized, "wrong")
		}
		return Caller{Name: "cron", Via: ViaToken, Scope: Read, Token: "tok_1"}, nil
	}
	return NewGate(func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) }, token, cfg.Hosts.Value)
}

// pass sends a request through the gate and returns what is behind it.
func pass(g *Gate, r *http.Request) (caller Caller, after *http.Request, err error) {
	g.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		after = r
		caller, err = From(r.Context())
	})).ServeHTTP(httptest.NewRecorder(), r)
	return caller, after, err
}

func request(from string, headers ...string) *http.Request {
	r := httptest.NewRequest("GET", "http://nas/", nil)
	r.RemoteAddr = from
	for i := 0; i < len(headers); i += 2 {
		// Not Add, which would change the spelling.
		r.Header[headers[i]] = append(r.Header[headers[i]], headers[i+1])
	}
	return r
}

func TestAddressOfTheProxy(t *testing.T) {
	for _, tt := range []struct {
		proxy, from string
		trusted     bool
	}{
		{"172.20.0.5", "172.20.0.5:4000", true},
		{"172.20.0.5", "172.20.0.5:80", true},
		{"172.20.0.5", "172.20.0.6:4000", false},
		{"172.20.0.5", "[::ffff:172.20.0.5]:4000", true},
		{"::ffff:172.20.0.5", "172.20.0.5:4000", true},
		{"::ffff:172.20.0.0/112", "172.20.3.4:4000", true},
		{"::ffff:172.20.0.0/112", "172.21.3.4:4000", false},
		// A network is trusted as a whole, as it always was; Announce and Settings › Access
		// warn about it.
		{"172.20.0.0/16", "172.20.255.1:4000", true},
		{"172.20.0.0/16", "[::ffff:172.20.1.1]:4000", true},
		{"172.20.0.7/16", "172.20.1.1:4000", true},
		{"172.20.0.0/16", "172.21.0.1:4000", false},
		{"fd00::/8", "[fd12::1]:4000", true},
		{"fd00::/8", "[fe80::1]:4000", false},
		{"fd00::/8", "172.20.0.5:4000", false},
		{"fe80::1", "[fe80::1%eth0]:4000", true},
		{"fe80::1%eth0", "[fe80::1%eth0]:4000", true},
		{"172.20.0.5", "@", false}, // a Unix socket
		{"172.20.0.5", "", false},
	} {
		g := gate(t, "TAPESHELF_TRUSTED_PROXY="+tt.proxy)
		caller, _, err := pass(g, request(tt.from, "Remote-User", "mikolaj"))
		if got := err == nil && caller == (Caller{Name: "mikolaj", Via: ViaProxy, Scope: Admin}); got != tt.trusted {
			t.Errorf("proxy %s, request from %s: %+v, %v; want trusted: %v", tt.proxy, tt.from, caller, err, tt.trusted)
		}
	}
}

// Sender is for people who recognise a computer by its address.
func TestSender(t *testing.T) {
	for _, tt := range []struct {
		from, forwarded string
		address, by     string
	}{
		{"192.0.2.40:4000", "", "192.0.2.40", ""},
		{"[::ffff:192.0.2.40]:4000", "", "192.0.2.40", ""},
		{"192.0.2.40:4000", "203.0.113.1", "192.0.2.40", ""}, // not the proxy, so its header says nothing
		{"172.20.0.5:4000", "192.0.2.40", "192.0.2.40", "172.20.0.5"},
		{"172.20.0.5:4000", "203.0.113.1, 192.0.2.40", "192.0.2.40", "172.20.0.5"},
		{"172.20.0.5:4000", "", "", "172.20.0.5"},
		{"172.20.0.5:4000", "192.0.2.40, <b>", "", "172.20.0.5"},
	} {
		r := request(tt.from, "Remote-User", "owner")
		if tt.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tt.forwarded)
		}
		_, after, _ := pass(gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5"), r)
		if address, by := Sender(after.Context()); address != tt.address || by != tt.by {
			t.Errorf("%+v: %q, %q", tt, address, by)
		}
	}
	if address, by := Sender(t.Context()); address+by != "" {
		t.Errorf("without a gate: %q, %q", address, by)
	}
}

func TestSecrets(t *testing.T) {
	secret := NewSecret()
	if !IsSecret(secret) || IsSecret(secret+"A") || IsSecret(secret[1:]) || IsSecret(secret+"\n") || IsSecret("") {
		t.Errorf("IsSecret is wrong about %q", secret)
	}
	hash := HashOf(secret)
	if code := hash.Code(); !regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){2}$`).MatchString(code) || code != HashOf(secret).Code() || code == HashOf(NewSecret()).Code() {
		t.Errorf("the code is %q", code)
	}
	if got := HashOf("ts_AAAAAAAAAAAAAAAAAAAAAAAAAA").Code(); got != "OJYJ-GMG7-4RJY" {
		t.Errorf("the code of a known token is %s; an agent of another version would show another one than tapeshelf", got)
	}
	if text := fmt.Sprintf("%v %s %#v", hash, hash, hash); strings.Contains(text, fmt.Sprint(hash[0], " ", hash[1])) || strings.Contains(text, string(hash[:4])) {
		t.Errorf("a hash prints itself: %s", text)
	}
}

func TestForwardedAddressesDoNotCount(t *testing.T) {
	g := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5")
	r := request("192.168.1.9:4000", "Remote-User", "mikolaj", "X-Forwarded-For", "172.20.0.5", "X-Real-Ip", "172.20.0.5", "Forwarded", "for=172.20.0.5")
	if caller, _, err := pass(g, r); err == nil {
		t.Errorf("the caller is %+v, want nobody", caller)
	}
}

// Nothing behind the gate can read a user header or a token, whoever sent it.
func TestCredentialsDoNotPassTheGate(t *testing.T) {
	for _, environ := range [][]string{
		nil,
		{"TAPESHELF_TRUSTED_PROXY=172.20.0.5"},
		{"TAPESHELF_TRUSTED_PROXY=172.20.0.5", "TAPESHELF_USER_HEADER=remote_user"},
	} {
		for _, from := range []string{"172.20.0.5:1", "192.168.1.9:1"} {
			r := request(from, "Remote-User", "a", "Remote_user", "b", "REMOTE_USER", "c", "remote-user", "d", "Authorization", "Bearer "+secret, "Accept", "text/html")
			_, after, _ := pass(gate(t, environ...), r)
			if len(after.Header) != 1 || after.Header.Get("Accept") == "" {
				t.Errorf("%v from %s: the headers are %v, want only Accept", environ, from, after.Header)
			}
			if len(r.Header) != 6 {
				t.Errorf("the gate has changed the request of its caller: %v", r.Header)
			}
		}
	}
}

// A request from the proxy with the right header and one that only looks like it.
func TestOtherSpellingDoesNotNameTheUser(t *testing.T) {
	g := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5")
	if caller, _, err := pass(g, request("172.20.0.5:1", "Remote-User", "mikolaj", "Remote_user", "mallory")); err != nil || caller.Name != "mikolaj" {
		t.Errorf("the caller is %+v, %v, want mikolaj", caller, err)
	}
	if caller, _, err := pass(g, request("172.20.0.5:1", "Remote_user", "mallory")); err == nil {
		t.Errorf("the caller is %+v, want nobody", caller)
	}
}

func TestAuthorizationHeader(t *testing.T) {
	const proxy, other = "172.20.0.5:1", "192.168.1.9:1"
	for _, tt := range []struct {
		from, value string
		via         Via // empty: refused
	}{
		{other, "Bearer " + secret, ViaToken},
		{other, "bearer  " + secret + " ", ViaToken},
		{proxy, "Bearer " + secret, ViaToken},
		{proxy, "Bearer ts_wrong", ""},
		{other, "Bearer ts_wrong", ""},
		{other, "Bearer tok_1", ""}, // the id in place of the secret
		{other, "Bearer ", ""},
		{other, "Bearer", ""},
		// What a proxy passes on from its own sign-in.
		{proxy, "Bearer eyJhbGciOiJSUzI1NiJ9.e30.x", ViaProxy},
		{proxy, "Basic bWlrb2xhajpodW50ZXIy", ViaProxy},
		{other, "Basic bWlrb2xhajpodW50ZXIy", ViaOpen},
	} {
		g := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5", "TAPESHELF_PROXY_ONLY=false")
		caller, _, err := pass(g, request(tt.from, "Authorization", tt.value, "Remote-User", "mikolaj"))
		if caller.Via != tt.via || (err == nil) != (tt.via != "") {
			t.Errorf("%q from %s: %+v, %v; want %q", tt.value, tt.from, caller, err, tt.via)
		}
	}
}

func TestUserNameBecomesUTF8(t *testing.T) {
	g := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5")
	for sent, want := range map[string]string{"mikołaj": "mikołaj", "Jos\xe9": "Jos\uFFFD"} {
		if caller, _, _ := pass(g, request("172.20.0.5:1", "Remote-User", sent)); caller.Name != want {
			t.Errorf("%q became %q, want %q", sent, caller.Name, want)
		}
	}
}

func TestHosts(t *testing.T) {
	g := gate(t, "TAPESHELF_HOSTS=Tapes.example.org, nas.fritz.box")
	for host, known := range map[string]bool{
		"192.168.1.5:8420": true, "192.168.1.5": true, "[fd00::5]:8420": true, "[::1]": true,
		"localhost:8420": true, "nas": true, "NAS:8420": true, "nas.lan:8420": true, "nas.local.": true, "nas.home.arpa": true, "a.b.internal": true,
		"tapes.example.org": true, "TAPES.example.org.:443": true, "nas.fritz.box:8420": true, "": true,
		"example.org": false, "x.tapes.example.org": false, "evil.com:8420": false, "lan.evil.com": false, "evillan.com": false,
		"192.168.1.5.evil.com": false, "nas.lan.evil.com:8420": false, "arpa.": true, "x.arpa": false, "notlan.notlan": false,
	} {
		for _, method := range []string{"GET", "POST"} {
			r := httptest.NewRequest(method, "/", nil)
			r.Host = host
			if caller, _, err := pass(g, r); (err == nil) != known {
				t.Errorf("%s with the host %q: %+v, %v; want known: %v", method, host, caller, err, known)
			}
		}
	}
	// With a sign-in of its own, a request may use any name.
	g = gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5")
	for _, r := range []*http.Request{
		request("172.20.0.5:1", "Remote-User", "mikolaj"),
		request("192.168.1.9:1", "Authorization", "Bearer "+secret),
	} {
		r.Host = "tapes.example.org"
		if _, _, err := pass(g, r); err != nil {
			t.Errorf("a request with a sign-in and a public name: %v", err)
		}
	}
}

func TestRequestsFromOtherWebsites(t *testing.T) {
	proxied, open := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5"), gate(t)
	for _, tt := range []struct {
		name         string
		host         string
		site, origin string
		allowed      bool
	}{
		{name: "script", host: "nas:8420", allowed: true},
		{name: "own page with https", host: "nas:8420", site: "same-origin", origin: "https://tapes.example.org", allowed: true},
		{name: "own page with http", host: "nas:8420", origin: "http://nas:8420", allowed: true},
		{name: "another website with https", host: "nas:8420", site: "cross-site", origin: "https://evil.com"},
		{name: "another website with http", host: "nas:8420", origin: "http://evil.com"},
		{name: "a neighbour with https", host: "nas:8420", site: "same-site", origin: "https://wiki.example.org"},
		{name: "another program on the NAS", host: "nas:8420", origin: "http://nas:9000"},
		{name: "a frame without an origin", host: "nas:8420", origin: "null"},
	} {
		for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "GET"} {
			for name, g := range map[string]*Gate{"proxy": proxied, "open": open} {
				r := request("172.20.0.5:1", "Remote-User", "mikolaj")
				r.Method, r.Host = method, tt.host
				if tt.site != "" {
					r.Header.Set("Sec-Fetch-Site", tt.site)
				}
				if tt.origin != "" {
					r.Header.Set("Origin", tt.origin)
				}
				_, _, err := pass(g, r)
				if want := tt.allowed || method == "GET"; (err == nil) != want {
					t.Errorf("%s, %s, %s: %v, want allowed: %v", name, tt.name, method, err, want)
				}
				// The page cannot know a token, so one is enough.
				r.Header.Set("Authorization", "Bearer "+secret)
				if _, _, err := pass(g, r); err != nil {
					t.Errorf("%s, %s, %s with a token: %v", name, tt.name, method, err)
				}
			}
		}
	}
}

func TestNothingPassesWithoutSettings(t *testing.T) {
	broken := errors.New("disk full")
	g := NewGate(func(context.Context) (config.Settings, error) { return config.Settings{}, broken }, nil, "")
	if _, _, err := pass(g, request("127.0.0.1:1", "Authorization", "Bearer "+secret)); !errors.Is(err, broken) {
		t.Errorf("the error is %v, want %v", err, broken)
	}
}

func TestNoFrames(t *testing.T) {
	rec := httptest.NewRecorder()
	gate(t).Middleware(http.NotFoundHandler()).ServeHTTP(rec, request("192.168.1.9:1"))
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
}

func TestAnnounce(t *testing.T) {
	const network = "the trusted proxy is a whole network"
	for _, tt := range []struct {
		environ   []string
		want, not []string
	}{
		{nil, []string{"level=WARN", "there is no sign-in: everybody", "TAPESHELF_TRUSTED_PROXY"}, []string{network}},
		{[]string{"TAPESHELF_PROXY_ONLY=false"}, []string{"level=WARN", "there is no sign-in: everybody"}, nil},
		{[]string{"TAPESHELF_TRUSTED_PROXY=172.20.0.5", "TAPESHELF_PROXY_ONLY=false"}, []string{"level=WARN", "bypass the reverse proxy", "TAPESHELF_PROXY_ONLY"}, []string{network}},
		{[]string{"TAPESHELF_TRUSTED_PROXY=172.20.0.5"}, []string{"level=INFO", "proxy=172.20.0.5", "header=Remote-User"}, []string{"level=WARN"}},
		{[]string{"TAPESHELF_TRUSTED_PROXY=172.20.0.5/32"}, []string{"level=INFO"}, []string{"level=WARN"}},
		// docs/product.md: the proxy alone, never the whole network.
		{[]string{"TAPESHELF_TRUSTED_PROXY=172.20.0.0/24"}, []string{"level=WARN msg=\"" + network, "proxy=172.20.0.0/24", "help=\"set TAPESHELF_TRUSTED_PROXY to the address of the reverse proxy alone", "level=INFO"}, nil},
		{[]string{"TAPESHELF_TRUSTED_PROXY=fd00::/64", "TAPESHELF_PROXY_ONLY=false"}, []string{network, "bypass the reverse proxy"}, nil},
	} {
		var log strings.Builder
		settings, err := gate(t, tt.environ...).settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		Announce(slog.New(slog.NewTextHandler(&log, nil)), settings.Access)
		for _, part := range tt.want {
			if !strings.Contains(log.String(), part) {
				t.Errorf("%v: the log has no %q: %s", tt.environ, part, &log)
			}
		}
		for _, part := range tt.not {
			if strings.Contains(log.String(), part) {
				t.Errorf("%v: the log has %q: %s", tt.environ, part, &log)
			}
		}
	}
}

func TestAddress(t *testing.T) {
	address := func(g *Gate, from, host string, headers ...string) string {
		t.Helper()
		r := request(from, headers...)
		r.Host = host
		_, after, _ := pass(g, r)
		return Address(after.Context())
	}
	const peer = "192.168.1.9:1"
	open := gate(t, "TAPESHELF_HOSTS=tapes.example.org")
	for host, want := range map[string]string{
		"nas:8420": "http://nas:8420", "NAS.lan": "http://nas.lan", "192.168.1.5:8420": "http://192.168.1.5:8420", "[fd00::5]:8420": "http://[fd00::5]:8420",
		"tapes.example.org": "http://tapes.example.org",
		// Somebody else could have these.
		"evil.com": "", "evil.com:8420": "", "lan.evil.com": "", "93.184.216.34": "", "[2606:2800::1]": "", "evil.com%2f.lan": "", "evil,com": "",
		// A phone cannot open these.
		"localhost:8420": "", "x.localhost": "", "127.0.0.1:8420": "", "[::1]:8420": "", "0.0.0.0": "", "": "", "nas:x": "",
	} {
		if got := address(open, peer, host); got != want {
			t.Errorf("without a token, the host %q gives %q, want %q", host, got, want)
		}
		if got := address(open, peer, host, "Authorization", "Bearer "+secret); got != want {
			t.Errorf("with a token, the host %q gives %q, want %q", host, got, want)
		}
	}
	// What the proxy sends may be a name that only it can use.
	const proxy = "172.20.0.5:1"
	proxied := gate(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.5")
	for _, headers := range [][]string{{"Remote-User", "mikolaj"}, {"Authorization", "Bearer " + secret}} {
		if got := address(proxied, proxy, "tapeshelf:8420", headers...); got != "" {
			t.Errorf("through the proxy with %s, the address is %q", headers[0], got)
		}
	}
	if got := address(proxied, peer, "nas", "Remote-User", "mikolaj"); got != "" {
		t.Errorf("a refused request gives %q", got)
	}
	if got := Address(With(t.Context(), Caller{Scope: Admin})); got != "" {
		t.Errorf("without a gate, the address is %q", got)
	}
}

// TestCallerWith asks who the same request would have come from with other settings.
func TestCallerWith(t *testing.T) {
	settings := func(proxy string, only bool) (s config.AccessSettings) {
		s.TrustedProxy.Value, s.UserHeader.Value, s.ProxyOnly.Value = proxy, "Remote-User", only
		return s
	}
	gate := NewGate(func(context.Context) (config.Settings, error) {
		return config.Settings{Access: settings("", true)}, nil
	},
		func(context.Context, string) (Caller, error) {
			return Caller{Name: "cron", Via: ViaToken, Scope: Read, Token: "tok_1"}, nil
		}, "")
	for _, tt := range []struct {
		from, authorization string
		after               config.AccessSettings
		want                Caller
		allowed             bool
	}{
		{"172.20.0.5", "", settings("", true), Caller{Via: ViaOpen, Scope: Admin}, true},
		{"172.20.0.5", "", settings("172.20.0.5", true), Caller{Name: "alex", Via: ViaProxy, Scope: Admin}, true},
		{"192.168.1.9", "", settings("172.20.0.5", false), Caller{Via: ViaOpen, Scope: Admin}, true},
		{"192.168.1.9", "", settings("172.20.0.5", true), Caller{}, false},
		{"192.168.1.9", "Bearer ts_x", settings("172.20.0.5", true), Caller{Name: "cron", Via: ViaToken, Scope: Read, Token: "tok_1"}, true},
	} {
		r := httptest.NewRequest("GET", "http://nas:8420/", nil)
		r.RemoteAddr = tt.from + ":4000"
		r.Header.Set("Remote-User", "alex")
		if tt.authorization != "" {
			r.Header.Set("Authorization", tt.authorization)
		}
		gate.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, err := CallerWith(r.Context(), tt.after)
			if got != tt.want || (err == nil) != tt.allowed || (RecheckWith(r.Context(), tt.after) == nil) != tt.allowed {
				t.Errorf("from %s with %+v: %+v, %v", tt.from, tt.after, got, err)
			}
		})).ServeHTTP(httptest.NewRecorder(), r)
	}
}
