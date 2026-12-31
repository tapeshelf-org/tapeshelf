package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/server"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
)

// instance is everything that run starts, except for the network.
type instance struct {
	t       *testing.T
	app     *app.App
	handler http.Handler
	log     strings.Builder
}

// newInstance returns one with an empty catalog and the simulated drive, whose page
// has the only buttons so far.
func newInstance(t *testing.T, environ ...string) *instance {
	t.Helper()
	i := &instance{t: t}
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	log, st := slog.New(slog.NewTextHandler(&i.log, nil)), storetest.New(t)
	cfg, err := config.Load(append(environ, "TAPESHELF_DATA_DIR="+t.TempDir()))
	must(err)
	current, err := settings.Open(t.Context(), cfg, st)
	must(err)
	sim, err := simulator.Open(cfg.DevDriveDir.Value)
	must(err)
	bus := events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, sim.Find)
	must(err)
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	i.app = app.New(log, st, registry, jobs, app.Versions{Tapeshelf: "1.2.3"})
	i.app.UseSetup(setuptest.Done(t, st, bus))
	backups, err := backup.Open(t.Context(), backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get})
	must(err)
	i.app.UseCatalog(catalog.New(st), backups)
	i.app.UseSettings(current)
	folders := storage.New(storage.Config{Root: t.TempDir(), Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value, Log: log, Bus: bus})
	i.app.UseStorage(folders, current.Get)
	i.app.UseFlows(buffer.New(log, st, bus, nil))
	i.app.UseCollections(collection.New(st, bus, folders))
	i.app.UseScanner(scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Files: folders,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
	}))
	i.app.UseLibrary(library.New(st, bus, current))
	gate := access.NewGate(current.Get, i.app.CallerWithToken, cfg.Hosts.Value)
	i.handler = server.Handler(gate, web.Routes(log, i.app, bus, sim), api.New(log, i.app, bus))
	return i
}

func (i *instance) token(name string, scope access.Scope) (id, secret string) {
	i.t.Helper()
	token, created, err := i.app.CreateToken(i.t.Context(), name, []string{string(scope)})
	if err != nil {
		i.t.Fatal(err)
	}
	return token.ID, created.Reveal()
}

// ask sends a request from an address. headers are names and values.
func (i *instance) ask(from, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://nas.lan:8420"+path, strings.NewReader(body))
	r.RemoteAddr = from + ":4000"
	for j := 0; j < len(headers); j += 2 {
		if headers[j] == "Host" {
			r.Host = headers[j+1]
		} else {
			r.Header.Add(headers[j], headers[j+1])
		}
	}
	rec := httptest.NewRecorder()
	i.handler.ServeHTTP(rec, r)
	return rec
}

const proxyAddress, otherAddress = "172.20.0.5", "192.168.1.9"

// TestDecisions sends every combination of address, settings, user header and token,
// and compares the answers with the row of the table in docs/api.md, "Access", that
// fits first.
func TestDecisions(t *testing.T) {
	t.Parallel()
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(document), "\n### Access\n")
	section, _, _ = strings.Cut(section, "\n### ")
	documented := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\| (\d+) \|`).FindAllStringSubmatch(section, -1) {
		documented[m[1]] = true
	}
	tested := map[string]bool{}

	type settings struct {
		name          string
		proxy, closed bool
		environ       []string
	}
	for _, s := range []settings{
		{name: "fresh install"},
		{name: "proxy only", proxy: true, closed: true, environ: []string{"TAPESHELF_TRUSTED_PROXY=172.20.0.0/16"}},
		{name: "not proxy only", proxy: true, environ: []string{"TAPESHELF_TRUSTED_PROXY=172.20.0.0/16", "TAPESHELF_PROXY_ONLY=false"}},
	} {
		i := newInstance(t, s.environ...)
		_, reader := i.token("reader", access.Read)
		_, admin := i.token("admin", access.Admin)
		id, revoked := i.token("revoked", access.Admin)
		if err := i.app.RevokeToken(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		users := map[string][]string{
			"absent": nil, "present": {"Remote-User", "mikolaj"}, "empty": {"Remote-User", ""},
			"twice": {"Remote-User", "mikolaj", "Remote-User", "mallory"},
		}
		tokens := map[string][]string{
			"absent": nil, "reader": {"Authorization", "Bearer " + reader}, "admin": {"Authorization", "Bearer " + admin},
			"wrong": {"Authorization", "Bearer ts_WRONG"}, "revoked": {"Authorization", "Bearer " + revoked},
			"twice": {"Authorization", "Bearer " + admin, "Authorization", "Bearer " + reader},
		}
		for _, from := range []string{proxyAddress, otherAddress} {
			for user, userHeader := range users {
				for token, tokenHeader := range tokens {
					var row string
					want := access.Caller{}
					switch {
					case token == "reader":
						row, want = "2", access.Caller{Name: "reader", Via: access.ViaToken, Scope: access.Read}
					case token == "admin":
						row, want = "2", access.Caller{Name: "admin", Via: access.ViaToken, Scope: access.Admin}
					case token != "absent":
						row = "3"
					case s.proxy && from == proxyAddress && user == "present":
						row, want = "4", access.Caller{Name: "mikolaj", Via: access.ViaProxy, Scope: access.Admin}
					case s.proxy && from == proxyAddress:
						row = "5"
					case s.proxy && s.closed:
						row = "6"
					case s.proxy:
						row, want = "7", access.Caller{Via: access.ViaOpen, Scope: access.Admin}
					default:
						row, want = "8", access.Caller{Via: access.ViaOpen, Scope: access.Admin}
					}
					tested[row] = true
					name := fmt.Sprintf("row %s: %s, from %s, user %s, token %s", row, s.name, from, user, token)
					i.check(name, want, from, slices.Concat(userHeader, tokenHeader))
				}
			}
		}
		for _, secret := range []string{reader, admin, revoked} {
			if strings.Contains(i.log.String(), secret[len(access.TokenPrefix):]) {
				t.Errorf("%s: the log has a token", s.name)
			}
		}
		if strings.Contains(i.log.String(), "mallory") {
			t.Errorf("%s: the log has a user that nobody has confirmed", s.name)
		}
	}
	tested["1"] = true // by check
	if len(documented) != len(tested) {
		t.Errorf("docs/api.md has the rows %v, but this test covers %v", documented, tested)
	}
	for row := range tested {
		if !documented[row] {
			t.Errorf("docs/api.md has no row %s", row)
		}
	}
}

// check sends a request of every kind, and compares the answers with what want may
// do. An empty one may do nothing.
func (i *instance) check(name string, want access.Caller, from string, headers []string) {
	i.t.Helper()
	expect := func(needed access.Scope, allowed int) int {
		switch {
		case want.Via == "":
			return http.StatusUnauthorized
		case !want.Scope.Includes(needed):
			return http.StatusForbidden
		}
		return allowed
	}
	const html, inJSON = "text/html; charset=utf-8", "application/json"
	for _, tt := range []struct {
		what, method, path string
		status             int
		contentType        string
	}{
		{"page", "GET", "/", expect(access.Read, 200), html},
		{"unknown page", "GET", "/no-such-page", expect(access.Read, 404), ""},
		// An incomplete request, so 400 shows that the handler ran.
		{"button", "POST", "/dev/drive/fail-drive", expect(access.Admin, 400), html},
		{"API", "GET", "/api/v1/version", expect(access.Read, 200), inJSON},
		{"action of the API", "POST", "/api/v1/tokens", expect(access.Admin, 400), inJSON},
		{"healthz", "GET", "/healthz", 200, inJSON},
		{"style sheet", "GET", "/static/x/app.css", 200, ""},
	} {
		rec := i.ask(from, tt.method, tt.path, "", headers...)
		if rec.Code != tt.status {
			i.t.Errorf("%s: %s = %d, want %d: %s", name, tt.what, rec.Code, tt.status, rec.Body)
		}
		if got := rec.Header().Get("Content-Type"); tt.contentType != "" && got != tt.contentType {
			i.t.Errorf("%s: %s has the type %q, want %q", name, tt.what, got, tt.contentType)
		}
	}
	if want.Via == "" {
		return
	}
	var me api.Me
	if err := json.Unmarshal(i.ask(from, "GET", "/api/v1/me", "", headers...).Body.Bytes(), &me); err != nil ||
		me.User != want.Name || me.Via != want.Via || !slices.Equal(me.Scopes, want.Scope.List()) {
		i.t.Errorf("%s: the caller is %+v, %v, want %+v", name, me, err, want)
	}
}

// A website that the owner visits makes the browser send these, through the proxy
// with the sign-in of the owner, or to an open instance.
func TestOtherWebsitesCanDoNothing(t *testing.T) {
	t.Parallel()
	proxied, open := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress), newInstance(t)
	for name, send := range map[string]func(method, path string, headers ...string) *httptest.ResponseRecorder{
		"proxy": func(method, path string, headers ...string) *httptest.ResponseRecorder {
			return proxied.ask(proxyAddress, method, path, "", append(headers, "Remote-User", "mikolaj")...)
		},
		"open": func(method, path string, headers ...string) *httptest.ResponseRecorder {
			return open.ask(otherAddress, method, path, "", headers...)
		},
	} {
		for _, path := range []string{"/dev/drive/fail-drive", "/api/v1/tokens"} {
			for _, headers := range [][]string{
				{"Origin", "https://evil.com", "Sec-Fetch-Site", "cross-site"},
				{"Origin", "http://evil.com"},
				{"Origin", "null"},
			} {
				if got := send("POST", path, headers...).Code; got != http.StatusUnauthorized {
					t.Errorf("%s: POST %s with %v = %d, want 401", name, path, headers, got)
				}
			}
			// The same request from tapeshelf itself, and from a script.
			for _, headers := range [][]string{{"Origin", "http://nas.lan:8420"}, {"Origin", "https://tapes.example.org", "Sec-Fetch-Site", "same-origin"}, nil} {
				if got := send("POST", path, headers...).Code; got != http.StatusBadRequest {
					t.Errorf("%s: POST %s with %v = %d, want 400 from the handler", name, path, headers, got)
				}
			}
		}
	}

	// DNS rebinding: for the browser, the page of evil.com is on the same website.
	for _, path := range []string{"/", "/api/v1/version"} {
		rec := open.ask(otherAddress, "GET", path, "", "Host", "evil.com:8420", "Sec-Fetch-Site", "same-origin")
		if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "1.2.3") {
			t.Errorf("GET %s at evil.com = %d %s, want 401", path, rec.Code, rec.Body)
		}
	}
	if got := open.ask(otherAddress, "POST", "/api/v1/tokens", "", "Host", "evil.com:8420", "Origin", "http://evil.com:8420").Code; got != http.StatusUnauthorized {
		t.Errorf("POST at evil.com = %d, want 401", got)
	}
}

func TestLifeOfATokenThroughTheAPI(t *testing.T) {
	t.Parallel()
	i := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress)
	asOwner := func(method, path, body string) *httptest.ResponseRecorder {
		return i.ask(proxyAddress, method, path, body, "Remote-User", "mikolaj", "Idempotency-Key", "k")
	}
	var token api.NewToken
	if err := json.Unmarshal(asOwner("POST", "/api/v1/tokens", `{"name":"nas-cron","scopes":["queue"]}`).Body.Bytes(), &token); err != nil {
		t.Fatal(err)
	}
	use := func() int {
		return i.ask(otherAddress, "GET", "/api/v1/me", "", "Authorization", "Bearer "+token.Secret).Code
	}
	if got := use(); got != http.StatusOK {
		t.Errorf("with the new token: %d, want 200", got)
	}

	list := asOwner("GET", "/api/v1/tokens", "").Body.String()
	if !strings.Contains(list, token.ID) || strings.Contains(list, "ts_") || strings.Contains(list, `"last_used_at":null`) {
		t.Errorf("the list is %s, want the token without its secret and with the time of its use", list)
	}

	// A stream that the token has opened before.
	stream := access.With(t.Context(), access.Caller{Via: access.ViaToken, Token: token.ID, Scope: access.Queue})
	if err := i.app.StillAllowed(stream); err != nil {
		t.Errorf("StillAllowed = %v", err)
	}
	if got := asOwner("DELETE", "/api/v1/tokens/"+token.ID, "").Code; got != http.StatusNoContent {
		t.Errorf("revoke: %d, want 204", got)
	}
	if got := use(); got != http.StatusUnauthorized {
		t.Errorf("with the revoked token: %d, want 401", got)
	}
	if err := i.app.StillAllowed(stream); err == nil {
		t.Error("a stream goes on after its token was revoked")
	}
	if err := i.app.StillAllowed(access.With(t.Context(), access.Caller{Via: access.ViaProxy, Name: "mikolaj"})); err != nil {
		t.Errorf("a stream through the proxy ends: %v", err)
	}
	if err := i.app.StillAllowed(t.Context()); err == nil {
		t.Error("a stream without a caller goes on")
	}
}

// TestAddressesForTokensBelowAdmin: on ntfy.sh the topic works as a password, and a token with
// read is the kind that a dashboard gets. No way that such a token may go has the topic, the user
// of the mail server or the mailbox: neither the API nor a page or a fragment, which a token may
// open as well. Whoever may change the settings sees them. The plan of the setup has the topic
// too; internal/web/pages/setup tests it.
func TestAddressesForTokensBelowAdmin(t *testing.T) {
	t.Parallel()
	i := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress, "TAPESHELF_NTFY_URL=https://ntfy.example.org/ts-7f3a",
		"TAPESHELF_SMTP_URL=smtps://nas-mailer@smtp.example.org:465", "TAPESHELF_MAIL_TO=household@example.org")
	hidden := []string{"ts-7f3a", "nas-mailer", "household@"}
	paths := []string{"/api/v1/settings", "/settings/notifications", "/frag/settings-notify"}
	for _, scope := range access.Scopes {
		_, secret := i.token(string(scope), scope)
		for _, path := range paths {
			rec := i.ask(otherAddress, "GET", path, "", "Authorization", "Bearer "+secret)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, "ntfy.example.org/") {
				t.Errorf("%s: GET %s = %d %s", scope, path, rec.Code, body)
			}
			for _, address := range hidden {
				if strings.Contains(body, address) != (scope == access.Admin) {
					t.Errorf("%s: GET %s has %s: %t", scope, path, address, scope == access.Admin)
				}
			}
		}
	}
	for _, path := range paths {
		body := i.ask(proxyAddress, "GET", path, "", "Remote-User", "alex").Body.String()
		if !strings.Contains(body, "ts-7f3a") {
			t.Errorf("the owner does not see the topic in %s: %s", path, body)
		}
	}
}

// TestLifeOfATokenOnThePage is the same with the buttons of Settings. The secret is in the
// answer of the button, and neither on a page, nor in a fragment, nor in the log.
func TestLifeOfATokenOnThePage(t *testing.T) {
	t.Parallel()
	i := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress)
	asOwner := func(method, path, body string) *httptest.ResponseRecorder {
		return i.ask(proxyAddress, method, path, body, "Remote-User", "alex", "HX-Request", "true", "Content-Type", "application/x-www-form-urlencoded")
	}
	made := asOwner("POST", "/tokens", "name=nas-cron&scopes=read")
	secret := regexp.MustCompile(`ts_[A-Z0-9]{26}`).FindString(made.Body.String())
	if made.Code != http.StatusOK || secret == "" || made.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", made.Code, made.Header(), made.Body)
	}
	use := func(method, path string) int {
		return i.ask(otherAddress, method, path, "", "Authorization", "Bearer "+secret).Code
	}
	for path, want := range map[string]int{"/api/v1/me": 200, "/settings/access": 200, "/api/v1/tokens": 403, "/frag/settings-tokens": 403} {
		if got := use("GET", path); got != want {
			t.Errorf("GET %s with the token: %d, want %d", path, got, want)
		}
	}
	for _, action := range []string{"POST /tokens", "DELETE /tokens/tok_x", "PATCH /settings", "POST /catalog/backup"} {
		method, path, _ := strings.Cut(action, " ")
		if got := use(method, path); got != http.StatusForbidden {
			t.Errorf("%s with the token: %d, want 403", action, got)
		}
	}
	for _, path := range []string{"/settings/access", "/frag/settings-tokens", "/frag/settings-token"} {
		if body := asOwner("GET", path, "").Body.String(); strings.Contains(body, "ts_") {
			t.Errorf("%s has a secret: %s", path, body)
		}
	}
	if strings.Contains(i.log.String(), secret) {
		t.Error("the log has the secret")
	}

	list := asOwner("GET", "/frag/settings-tokens", "").Body.String()
	revoke := regexp.MustCompile(`hx-action="(/tokens/tok_[a-z0-9]+)" hx-method="delete"`).FindStringSubmatch(list)
	if revoke == nil || !strings.Contains(list, `hx-confirm="Revoke the token nas-cron?`) {
		t.Fatalf("no button asks whether to revoke the token: %s", list)
	}
	if got := asOwner("DELETE", revoke[1], ""); got.Code != http.StatusOK || strings.Contains(got.Body.String(), "nas-cron") {
		t.Errorf("revoke: %d %s", got.Code, got.Body)
	}
	if got := use("GET", "/api/v1/me"); got != http.StatusUnauthorized {
		t.Errorf("with the revoked token: %d, want 401", got)
	}
}

// limited is an answer of a server whose reading can have a deadline.
type limited struct {
	*httptest.ResponseRecorder
	until time.Time
}

func (l *limited) SetReadDeadline(until time.Time) error { l.until = until; return nil }

// The server waits for the body of a request that is refused too, so its limit is outside the gate.
func TestARefusedBodyHasALimit(t *testing.T) {
	t.Parallel()
	i := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress)
	r := httptest.NewRequest("POST", "http://nas.lan:8420/api/v1/scan", strings.NewReader("{}"))
	r.RemoteAddr = otherAddress + ":4000"
	rec := &limited{ResponseRecorder: httptest.NewRecorder()}
	i.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized || rec.until.IsZero() {
		t.Errorf("the status is %d, and the body may come until %s", rec.Code, rec.until)
	}
}
