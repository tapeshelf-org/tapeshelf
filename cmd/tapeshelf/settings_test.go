package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
)

// change sends a PATCH of the settings, based on the settings as they are now, and
// returns the status and the field that a refusal names.
func (i *instance) change(from, groups string, headers ...string) (status int, field, message string) {
	i.t.Helper()
	current, err := i.app.Settings(i.t.Context())
	if err != nil {
		i.t.Fatal(err)
	}
	rec := i.ask(from, "PATCH", "/api/v1/settings", fmt.Sprintf(`{"version":%d,%s}`, current.Version, groups), headers...)
	var answer struct {
		Error struct {
			Message string
			Details struct{ Field string }
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		i.t.Fatal(err)
	}
	return rec.Code, answer.Error.Details.Field, answer.Error.Message
}

// Whoever changes the sign-in can still send the next request.
func TestNobodyLocksThemselvesOut(t *testing.T) {
	t.Parallel()
	user := []string{"Remote-User", "mikolaj"}
	public := append([]string{"Host", "tapes.example.org"}, user...)
	for _, tt := range []struct {
		name    string
		before  string // stored through a token, which is always let in
		from    string
		headers []string
		change  string
		field   string // of the refusal, or empty
	}{
		{name: "proxy, set directly", from: otherAddress, change: `"access":{"trusted_proxy":"172.20.0.5"}`, field: "access.trusted_proxy"},
		{name: "the same while direct access stays", from: otherAddress, change: `"access":{"trusted_proxy":"172.20.0.5","proxy_only":false}`},
		{name: "proxy, set through it", from: proxyAddress, headers: user, change: `"access":{"trusted_proxy":"172.20.0.0/16"}`},
		{name: "through a proxy that names nobody", from: proxyAddress, change: `"access":{"trusted_proxy":"172.20.0.5"}`, field: "access.trusted_proxy"},
		{name: "through another proxy", from: proxyAddress, headers: user, change: `"access":{"trusted_proxy":"172.20.0.6"}`, field: "access.trusted_proxy"},
		{name: "proxy only, directly", before: `"access":{"trusted_proxy":"172.20.0.5","proxy_only":false}`, from: otherAddress,
			change: `"access":{"proxy_only":true}`, field: "access.proxy_only"},
		{name: "proxy only, through the proxy", before: `"access":{"trusted_proxy":"172.20.0.5","proxy_only":false}`, from: proxyAddress, headers: user,
			change: `"access":{"proxy_only":true}`},
		{name: "back to the default of proxy only", before: `"access":{"trusted_proxy":"172.20.0.5","proxy_only":false}`, from: otherAddress,
			change: `"access":{"proxy_only":null}`, field: "access.proxy_only"},
		{name: "header that the proxy does not send", before: `"access":{"trusted_proxy":"172.20.0.5"}`, from: proxyAddress, headers: user,
			change: `"access":{"user_header":"X-User"}`, field: "access.user_header"},
		{name: "header that it sends too", before: `"access":{"trusted_proxy":"172.20.0.5"}`, from: proxyAddress, headers: append([]string{"X-User", "ann"}, user...),
			change: `"access":{"user_header":"X-User"}`},
		{name: "no proxy any more, under a private name", before: `"access":{"trusted_proxy":"172.20.0.5"}`, from: proxyAddress, headers: user,
			change: `"access":{"trusted_proxy":""}`},
		{name: "no proxy any more, under a public name", before: `"access":{"trusted_proxy":"172.20.0.5"}`, from: proxyAddress, headers: public,
			change: `"access":{"trusted_proxy":null}`, field: "access.trusted_proxy"},
		{name: "another setting", before: `"access":{"trusted_proxy":"172.20.0.5"}`, from: proxyAddress, headers: public, change: `"checks":{"every_months":6}`},
	} {
		i := newInstance(t)
		_, secret := i.token("admin", access.Admin)
		token := []string{"Authorization", "Bearer " + secret}
		if tt.before != "" {
			if status, _, message := i.change(otherAddress, tt.before, token...); status != 200 {
				t.Fatalf("%s: before: %d %s", tt.name, status, message)
			}
		}
		status, field, message := i.change(tt.from, tt.change, tt.headers...)
		if want := map[bool]int{true: 200, false: 400}[tt.field == ""]; status != want || field != tt.field {
			t.Errorf("%s: %d for %q (%s), want %d for %q", tt.name, status, field, message, want, tt.field)
		}
		if tt.field != "" && !strings.Contains(message, "lock you out") {
			t.Errorf("%s: the message is %q", tt.name, message)
		}
		if got := i.ask(tt.from, "GET", "/api/v1/settings", "", tt.headers...).Code; got != 200 {
			t.Errorf("%s: the next request gets %d", tt.name, got)
		}
		// A script may do it, because its token works afterwards too.
		if status, _, message := i.change(otherAddress, tt.change, token...); status != 200 {
			t.Errorf("%s: with a token: %d %s", tt.name, status, message)
		}
	}
}

// The way that docs/api.md describes for an owner without a token.
func TestSignInCanBeTurnedOnStepByStep(t *testing.T) {
	t.Parallel()
	i := newInstance(t)
	user := []string{"Remote-User", "mikolaj", "Host", "tapes.example.org"}
	must := func(status int, _, message string) {
		t.Helper()
		if status != 200 {
			t.Fatalf("%d %s", status, message)
		}
	}
	if got := i.ask(proxyAddress, "GET", "/", "", user...).Code; got != 401 {
		t.Errorf("through the proxy before the change: %d, want 401 because of the name", got)
	}
	must(i.change(otherAddress, `"access":{"trusted_proxy":"172.20.0.5","proxy_only":false}`))
	must(i.change(proxyAddress, `"access":{"proxy_only":true}`, user...))
	if got := i.ask(otherAddress, "GET", "/", "").Code; got != 401 {
		t.Errorf("directly after the change: %d, want 401", got)
	}
	if got := i.ask(proxyAddress, "GET", "/", "", user...).Code; got != 200 {
		t.Errorf("through the proxy after the change: %d, want 200", got)
	}
}

func TestAccessCannotBeWeakened(t *testing.T) {
	t.Parallel()
	i := newInstance(t, "TAPESHELF_TRUSTED_PROXY="+proxyAddress, "TAPESHELF_PROXY_ONLY=true")
	const open = `"access":{"proxy_only":false}`
	for _, scope := range []access.Scope{access.Read, access.Queue, access.Manage} {
		_, secret := i.token(string(scope), scope)
		// The proxy names the owner as well, but the token decides.
		for _, from := range []string{otherAddress, proxyAddress} {
			if status, _, _ := i.change(from, open, "Authorization", "Bearer "+secret, "Remote-User", "mikolaj"); status != 403 {
				t.Errorf("a token with the scope %s gets %d, want 403", scope, status)
			}
		}
	}
	if status, _, _ := i.change(otherAddress, open, "Remote-User", "mikolaj"); status != 401 {
		t.Errorf("without a token: %d, want 401", status)
	}
	if status, _, _ := i.change(proxyAddress, open, "Remote-User", "mikolaj", "Origin", "https://evil.com"); status != 401 {
		t.Errorf("from another website: %d, want 401", status)
	}
	_, secret := i.token("admin", access.Admin)
	for _, headers := range [][]string{{"Remote-User", "mikolaj"}, {"Authorization", "Bearer " + secret}} {
		if status, field, _ := i.change(proxyAddress, open, headers...); status != 409 || field != "access.proxy_only" {
			t.Errorf("the owner changes what a variable sets: %d for %q, want 409", status, field)
		}
	}
	if got := i.ask(otherAddress, "GET", "/", "").Code; got != 401 {
		t.Errorf("the instance is open: %d", got)
	}
}

// An open page of somebody who has no access any more ends with its next heartbeat.
func TestStreamsEndWhenTheSignInChanges(t *testing.T) {
	t.Parallel()
	i := newInstance(t)
	var open *http.Request
	gate := access.NewGate(i.app.Settings, i.app.CallerWithToken, "")
	r := httptest.NewRequest("GET", "http://nas.lan:8420/events", nil)
	r.RemoteAddr = otherAddress + ":4000"
	gate.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { open = r })).ServeHTTP(httptest.NewRecorder(), r)
	if err := i.app.StillAllowed(open.Context()); err != nil {
		t.Errorf("before the change: %v", err)
	}
	if status, _, message := i.change(proxyAddress, `"access":{"trusted_proxy":"172.20.0.5"}`, "Remote-User", "mikolaj"); status != 200 {
		t.Fatal(message)
	}
	if err := i.app.StillAllowed(open.Context()); err == nil {
		t.Error("the stream of somebody without a sign-in goes on")
	}
}

// The program uses a new value at once, and has it after a restart.
func TestRunUsesChangedSettingsAtOnce(t *testing.T) {
	received := make(chan string, 3)
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.URL.Path
		w.Write([]byte(`{"event":"message"}`))
	}))
	defer ntfy.Close()
	environ := environment("127.0.0.1:0", t.TempDir())
	patch := func(addr, body string) {
		t.Helper()
		r, err := http.NewRequest("PATCH", "http://"+addr+"/api/v1/settings", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("PATCH %s = %d", body, res.StatusCode)
		}
	}
	runUntilSIGTERM(t, environ, func(addr string) {
		if testNotification(t, addr, "ntfy").OK {
			t.Error("a message was sent without an address")
		}
		patch(addr, `{"version":1,"notify":{"ntfy_url":"`+ntfy.URL+`/one"}}`)
		testNotificationAgain(t, addr)
		patch(addr, `{"version":2,"notify":{"ntfy_url":"`+ntfy.URL+`/two"}}`)
		testNotificationAgain(t, addr)
	})
	runUntilSIGTERM(t, environ, func(addr string) { testNotificationAgain(t, addr) })
	close(received)
	var got []string
	for path := range received {
		got = append(got, path)
	}
	if fmt.Sprint(got) != "[/one /two /two]" {
		t.Errorf("the messages went to %v, want /one, /two and, after the restart, /two", got)
	}
}

// testNotificationAgain is testNotification without an Idempotency-Key.
func testNotificationAgain(t *testing.T, addr string) {
	t.Helper()
	res, err := http.Post("http://"+addr+"/api/v1/settings/notifications/test", "application/json", strings.NewReader(`{"channel":"ntfy"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Errorf("the test message gets %d", res.StatusCode)
	}
}
