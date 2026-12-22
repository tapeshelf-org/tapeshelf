package settings

import (
	"context"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"go.yaml.in/yaml/v4"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestAccessPage(t *testing.T) {
	for name, a := range map[string]application{
		"access": fixture.Open(fixture.Everyday), "access-fresh": fixture.Open(fixture.FreshInstall), "access-nothing": open(t),
		"access-network": open(t, "TAPESHELF_TRUSTED_PROXY=172.20.0.0/24"),
	} {
		rec := ask(handlers(a).access.Page, "GET", "/settings/access", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
}

// Nobody but an administrator sees the tokens, in any way in which the page gets them.
func TestTokensAreForAdministrators(t *testing.T) {
	h := handlers(fixture.Open(fixture.Everyday))
	for _, scope := range []access.Scope{access.Read, access.Queue, access.Manage} {
		body := askAs(scope, h.access.Page, "GET", "/settings/access", nil).Body.String()
		for _, wrong := range []string{"nas-cron", "home-assistant</th>", "<form", "hx-post", "hx-patch", `hx-action="/`, `id="settings-tokens"`, `class="error"`, `type="hidden"`} {
			if strings.Contains(body, wrong) {
				t.Errorf("%s: the page has %s", scope, wrong)
			}
		}
		if !strings.Contains(body, copy.SettingsTokensAdmin) || !strings.Contains(body, "172.20.0.5") || !strings.Contains(body, copy.SettingsReadOnly) {
			t.Errorf("%s: the page is %s", scope, body)
		}
		if scope == access.Read {
			golden.Check(t, "access-reader", templ.Raw(dropStream.ReplaceAllString(body, "")))
		}
		for _, id := range []string{tokensID, newTokenID} {
			rec := askAs(scope, func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue("name", id)
				h.live.ServeFragment(w, r)
			}, "GET", "/frag/"+id, nil)
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "nas-cron") {
				t.Errorf("%s: the fragment %s answers %d %s", scope, id, rec.Code, rec.Body)
			}
		}
	}
}

// gated sends a request through the gate of an instance, so that it has the caller whom
// tapeshelf would really see.
func gated(a *household, h http.HandlerFunc, method, path, from string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://nas:8420"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = from + ":40000"
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	access.NewGate(a.Settings, a.real.CallerWithToken, "").Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := access.Check(r.Context(), access.Read); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		caller, _ := access.From(r.Context())
		h(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" || caller.Scope == access.Admin })))
	})).ServeHTTP(rec, r)
	return rec
}

const proxy, desk = "172.20.0.5", "192.168.1.20"

var tag = regexp.MustCompile(`<[^>]*>`)

// words is the text of the box about whoever looks at the page.
func words(body string) string {
	_, box, _ := strings.Cut(body, `<div id="settings-caller"`)
	box, _, _ = strings.Cut(box, "</div></div>")
	return strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString("<div "+box, ""))), " ")
}

// TestWhoLooks has the four ways into tapeshelf.
func TestWhoLooks(t *testing.T) {
	behind := []string{"TAPESHELF_TRUSTED_PROXY=" + proxy, "TAPESHELF_USER_HEADER=X-User"}
	past := append(slices.Clone(behind), "TAPESHELF_PROXY_ONLY=false")
	for name, tt := range map[string]struct {
		env     []string
		from    string
		headers []string
		want    string
	}{
		"no proxy":                   {nil, desk, nil, "There is no sign-in. Everybody who can reach this address can do everything, also erase tapes."},
		"a proxy nobody has set":     {nil, proxy, []string{"Remote-User", "alex"}, "There is no sign-in. Everybody who can reach this address can do everything, also erase tapes."},
		"through the proxy":          {behind, proxy, []string{"X-User", "alex"}, "✓ You're signed in as alex through your proxy (header X-User)."},
		"through it, with a way out": {past, proxy, []string{"X-User", "alex"}, "✓ You're signed in as alex through your proxy (header X-User). " + copy.SettingsPastProxyOpen},
		"past the proxy":             {past, desk, []string{"X-User", "alex"}, copy.SettingsPastProxy + " " + copy.SettingsPastProxyMeans},
	} {
		a := open(t, tt.env...)
		rec := gated(a, handlers(a).access.Page, "GET", "/settings/access", tt.from, nil, tt.headers...)
		if got := words(rec.Body.String()); rec.Code != http.StatusOK || got != tt.want {
			t.Errorf("%s: %d %q, want %q", name, rec.Code, got, tt.want)
		}
	}

	a := open(t, behind...)
	_, secret, err := a.CreateToken(t.Context(), "dashboard", []string{"queue"})
	if err != nil {
		t.Fatal(err)
	}
	rec := gated(a, handlers(a).access.Page, "GET", "/settings/access", desk, nil, "Authorization", "Bearer "+secret.Reveal())
	if got := words(rec.Body.String()); got != "This request came with the API token dashboard. It can: queue jobs, read status." || strings.Contains(rec.Body.String(), secret.Reveal()) {
		t.Errorf("%q", got)
	}
}

// TestTurnOnTheSignIn follows the steps on the page, and tries to take a shortcut.
func TestTurnOnTheSignIn(t *testing.T) {
	a := open(t)
	h := handlers(a)
	form := sent(gated(a, h.access.Page, "GET", "/settings/access", desk, nil).Body.String())
	if form.Get(fieldForm) != signInID || !form.Has(fieldProxyOnly) || form.Has(fieldTopic) || form.Has(fieldPrefix) {
		t.Fatalf("the form sends %v", form)
	}

	// With the tick, whoever saves this would be out.
	form.Set(fieldProxy, proxy)
	rec := gated(a, h.Save, "PATCH", "/settings", desk, form)
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || a.now(t).Version != 1 || !strings.Contains(body, `<p id="settings-signin-trusted-proxy-error" class="text-bad small" role="alert">Trusted proxy cannot be changed like this, because it would lock you out.`) ||
		!strings.Contains(body, "“"+copy.SettingsProxyOnly+"” set to false") || !strings.Contains(body, `value="`+proxy+`"`) {
		t.Errorf("%d %s", rec.Code, body)
	}

	form[fieldProxyOnly] = []string{"false"}
	rec = gated(a, h.Save, "PATCH", "/settings", desk, form)
	body = rec.Body.String()
	if got := words(body); rec.Code != http.StatusOK || !strings.HasPrefix(body, `<form id="settings-signin"`) || !strings.Contains(body, "Saved 21:24.") ||
		!strings.Contains(body, `<hx-partial hx-target="#settings-caller"`) || !strings.HasPrefix(got, copy.SettingsPastProxy) {
		t.Errorf("%d %s\n%s", rec.Code, got, body)
	}

	user := []string{"Remote-User", "alex"}
	form = sent(gated(a, h.access.Page, "GET", "/settings/access", proxy, nil, user...).Body.String())
	form[fieldProxyOnly] = []string{"false", "true"}
	rec = gated(a, h.Save, "PATCH", "/settings", proxy, form, user...)
	if got := words(rec.Body.String()); rec.Code != http.StatusOK || got != "✓ You're signed in as alex through your proxy (header Remote-User)." {
		t.Errorf("%d %s", rec.Code, got)
	}
	if rec := gated(a, h.access.Page, "GET", "/settings/access", desk, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("past the proxy: %d", rec.Code)
	}

	// The tick that was set does not stand in the way when the proxy goes.
	form = sent(rec.Body.String())
	form.Set(fieldProxy, "")
	rec = gated(a, h.Save, "PATCH", "/settings", proxy, form, user...)
	if s := a.now(t).Access; rec.Code != http.StatusOK || s.TrustedProxy.Value != "" || s.ProxyOnly.Source != config.FromDefault || !strings.HasPrefix(words(rec.Body.String()), copy.SettingsNoSignIn) {
		t.Errorf("%d %+v %s", rec.Code, s, rec.Body)
	}
}

// docs/product.md asks for the address of the proxy alone, never the whole network. A network
// still works, as it did, and the form says what it means, also to whoever may only read it.
func TestAProxyNetworkIsNamed(t *testing.T) {
	t.Parallel()
	a := open(t)
	h := handlers(a)
	warning := `<p class="text-warn small">` + html.EscapeString(copy.SettingsProxyNetwork) + `</p>`
	shown := func(when string, want bool) {
		t.Helper()
		for _, scope := range []access.Scope{access.Admin, access.Read} {
			if body := askAs(scope, h.access.Page, "GET", "/settings/access", nil).Body.String(); strings.Contains(body, warning) != want {
				t.Errorf("%s, for %s: the page has the warning: %t, want %t", when, scope, !want, want)
			}
		}
	}
	shown("without a proxy", false)

	form := sent(gated(a, h.access.Page, "GET", "/settings/access", desk, nil).Body.String())
	form.Set(fieldProxy, "172.20.0.0/24")
	form[fieldProxyOnly] = []string{"false"}
	rec := gated(a, h.Save, "PATCH", "/settings", desk, form)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, warning) || a.now(t).Access.TrustedProxy.Value != "172.20.0.0/24" {
		t.Errorf("a network: %d %s", rec.Code, body)
	}
	shown("with a network", true)

	form = sent(rec.Body.String())
	form.Set(fieldProxy, proxy+"/32")
	rec = gated(a, h.Save, "PATCH", "/settings", desk, form)
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, warning) {
		t.Errorf("one address: %d %s", rec.Code, body)
	}
	shown("with one address", false)
}

func TestLockedSignIn(t *testing.T) {
	a := open(t, "TAPESHELF_TRUSTED_PROXY="+proxy, "TAPESHELF_USER_HEADER=X-User", "TAPESHELF_PROXY_ONLY=false")
	h := handlers(a)
	body := ask(h.access.Page, "GET", "/settings/access", nil).Body.String()
	form := sent(body)
	for name := range form {
		if strings.HasPrefix(name, "access.") {
			t.Errorf("the form sends the locked value %s", name)
		}
	}
	for field, tt := range map[string][2]string{
		fieldProxy: {"10.0.0.1", "TAPESHELF_TRUSTED_PROXY"}, fieldHeader: {"X-Other", "TAPESHELF_USER_HEADER"}, fieldProxyOnly: {"true", "TAPESHELF_PROXY_ONLY"},
	} {
		if !strings.Contains(body, "<code>"+tt[1]+"</code>") {
			t.Errorf("the page does not name %s", tt[1])
		}
		forged := maps.Clone(form)
		forged[field] = []string{tt[0]}
		rec := ask(h.Save, "PATCH", "/settings", forged)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is set by "+tt[1]+" and cannot be changed here.") || a.now(t).Version != 1 {
			t.Errorf("%s: %d %s", field, rec.Code, rec.Body)
		}
	}
}

// TestNewToken follows a secret: it is in one answer, which the browser must not store,
// and nowhere else.
func TestNewToken(t *testing.T) {
	a := open(t)
	h := handlers(a)
	create := func(form url.Values) *httptest.ResponseRecorder {
		return ask(h.access.CreateToken, "POST", "/tokens", form)
	}
	page := func() string { return ask(h.access.Page, "GET", "/settings/access", nil).Body.String() }

	rec := create(url.Values{fieldName: {" nas-cron "}, fieldScopes: {"queue"}})
	body := rec.Body.String()
	secret := regexp.MustCompile(`ts_[A-Z0-9]{26}`).FindString(body)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || secret == "" || strings.Count(body, secret) != 1 {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), body)
	}
	for _, want := range []string{
		`<hx-partial hx-target="#settings-token" hx-swap="outerMorph"><section id="settings-token" data-secret>`,
		`<hx-partial hx-target="#settings-tokens" hx-swap="outerMorph"><section id="settings-tokens"`,
		"The token nas-cron is ready.", copy.SettingsTokenOnce, "queue jobs, read status", "never",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer does not have %s:\n%s", want, body)
		}
	}
	if caller, err := a.real.CallerWithToken(t.Context(), secret); err != nil || caller.Name != "nas-cron" || caller.Scope != access.Queue {
		t.Errorf("the secret belongs to %+v, %v", caller, err)
	}
	if body := page(); strings.Contains(body, secret) || strings.Contains(body, "ts_") || !strings.Contains(body, "nas-cron") {
		t.Errorf("the page has %s", body)
	}

	// A computer with a tape drive needs a token of its own kind, which the form offers last,
	// says what it gives away, and never chooses by itself.
	scopes := newNewToken(entry{}).Scopes
	last := scopes[len(scopes)-1]
	if len(scopes) != len(access.Scopes)+1 || last.Value != string(access.Drive) || last.Checked || !scopes[0].Checked || !strings.Contains(last.Note, "gets the files") {
		t.Errorf("the choices are %+v", scopes)
	}
	body = create(url.Values{fieldName: {"Workshop drive"}, fieldScopes: {last.Value}}).Body.String()
	if caller, err := a.real.CallerWithToken(t.Context(), regexp.MustCompile(`ts_[A-Z0-9]{26}`).FindString(body)); err != nil || caller.Scope != access.Drive {
		t.Errorf("the token for a drive belongs to %+v, %v", caller, err)
	}
	if !strings.Contains(body, "connect a tape drive, nothing else") {
		t.Errorf("the list does not say what the token for a drive can do: %s", body)
	}

	// Another token is revoked while the secret is still on the page.
	if _, _, err := a.CreateToken(t.Context(), "old", []string{"read"}); err != nil {
		t.Fatal(err)
	}
	all, _ := a.Tokens(t.Context())
	id := all[slices.IndexFunc(all, func(t token.Token) bool { return t.Name == "old" })].ID
	revoke := func(id string) *httptest.ResponseRecorder {
		return ask(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("id", id)
			h.access.RevokeToken(w, r)
		}, "DELETE", "/tokens/"+id, nil)
	}
	if rec := revoke(id); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `<section id="settings-tokens"`) || strings.Contains(rec.Body.String(), `settings-token"`) || strings.Contains(rec.Body.String(), ">old") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec := revoke(id); rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Body.String(), `<hx-partial hx-target="#settings-tokens-error"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}

	// A mistake keeps the form open, with what was typed.
	rec = create(url.Values{fieldName: {"  "}, fieldScopes: {"manage"}})
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, "Name must be one line with 1 to 100 characters.") ||
		!strings.Contains(body, "<details open>") || !strings.Contains(body, `value="manage" checked`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	rec = create(url.Values{fieldName: {"x"}})
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, "What it can do must have at least one of") {
		t.Errorf("%d %s", rec.Code, body)
	}
	rec = create(url.Values{fieldName: {"nas-cron"}, fieldScopes: {"read"}})
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<hx-partial hx-target="#settings-token-error"`) || !strings.Contains(body, "There is already a token") {
		t.Errorf("%d %s", rec.Code, body)
	}
}

func TestTokenList(t *testing.T) {
	all, _ := fixture.Open(fixture.Everyday).Tokens(t.Context())
	rows := newTokens(all, golden.Now)
	if len(rows) != 2 || rows[0].Used != "today 02:00" || rows[1].Used != "5 min ago" || rows[0].Can != "queue jobs, read status" || rows[1].Can != "read status" {
		t.Errorf("the rows are %+v", rows)
	}
	if r := rows[0].Revoke; r.Method != "DELETE" || !strings.Contains(r.Confirm, "nas-cron") || !strings.Contains(r.Confirm, "cannot be undone") || r.Of != "nas-cron" {
		t.Errorf("revoking is %+v", r)
	}
	for _, scope := range append(slices.Clone(access.Scopes), access.Drive) {
		if name, note := copy.SettingsTokenScope(string(scope)); name == string(scope) || note == "" || copy.SettingsTokenCan(string(scope)) == string(scope) {
			t.Errorf("nothing explains the scope %s", scope)
		}
	}
}

func TestAddress(t *testing.T) {
	for _, tt := range []struct {
		host, base, proto string
		via               access.Via
		want              string
	}{
		{"nas.lan:8420", "", "", access.ViaOpen, "http://nas.lan:8420"},
		{"nas.lan:8420", "https://tapes.example.org", "https", access.ViaOpen, "http://nas.lan:8420"},
		{"[fd00::5]:8420", "", "", access.ViaToken, "http://[fd00::5]:8420"},
		{"tapeshelf:8420", "https://tapes.example.org", "", access.ViaProxy, "https://tapes.example.org"},
		{"tapes.example.org", "", "", access.ViaProxy, "https://tapes.example.org"},
		{"tapes.lan", "", "http", access.ViaProxy, "http://tapes.lan"},
		{`nas";reboot;"`, "", "", access.ViaOpen, copy.SettingsAddressSample},
		{"nas$(reboot)", "", "", access.ViaProxy, copy.SettingsAddressSample},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = tt.host
		r.Header.Set("X-Forwarded-Proto", tt.proto)
		var s config.Settings
		s.Web.BaseURL.Value = tt.base
		if got := addressOf(r, access.Caller{Via: tt.via}, s); got != tt.want {
			t.Errorf("%+v: %s", tt, got)
		}
	}
	if callNote(copy.SettingsAddressSample, access.Caller{}) == "" || callNote("http://nas", access.Caller{Via: access.ViaOpen}) != "" || callNote("https://x", access.Caller{Via: access.ViaProxy}) == "" {
		t.Error("the note does not fit the address")
	}
}

// TestExampleCall carries out the example as it is on the page, in a shell.
func TestExampleCall(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Fatal("this test runs the example of the page, which needs curl: install it")
	}
	type request struct{ method, path, authorization string }
	got := make(chan request, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- request{r.Method, r.URL.Path, r.Header.Get("Authorization")}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "sh", "-c", copy.SettingsTokenCall(server.URL))
	command.Env = append(command.Environ(), "TOKEN=ts_secret", "no_proxy=*")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if r := <-got; r != (request{"POST", "/api/v1/scan", "Bearer ts_secret"}) {
		t.Errorf("the example sends %+v", r)
	}
}

// TestSignInVariables compares the example for compose.yml with the variables that exist.
func TestSignInVariables(t *testing.T) {
	var shown struct{ Environment map[string]string }
	if err := yaml.Unmarshal([]byte(copy.SettingsAccessCompose), &shown); err != nil {
		t.Fatal(err)
	}
	env := []string{"TAPESHELF_DATA_DIR=" + t.TempDir()}
	for name, value := range shown.Environment {
		env = append(env, name+"="+value)
	}
	cfg, err := config.Load(env)
	if err != nil {
		t.Fatal(err)
	}
	s, err := cfg.WithUI(nil)
	if a := s.Access; err != nil || a.TrustedProxy.Source != config.FromEnv || a.UserHeader.Source != config.FromEnv || a.ProxyOnly.Source != config.FromEnv || len(shown.Environment) != 3 {
		t.Errorf("the example gives %+v, %v", a, err)
	}
}
