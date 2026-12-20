package api

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
)

// internal/notify tests what the details say. The whole way to the servers is in
// cmd/tapeshelf.
func TestNotificationTest(t *testing.T) {
	t.Parallel()
	const url = "/api/v1/settings/notifications/test"
	var received atomic.Int32
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		w.Write([]byte(`{"event":"message"}`))
	}))
	defer ntfy.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_NTFY_URL=" + ntfy.URL + "/topic",
		"TAPESHELF_SMTP_URL=smtp://" + closed.Addr().String(), "TAPESHELF_MAIL_TO=you@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, app.Versions{})
	settings := func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) }
	c.api.app.UseNotifier(notify.New(t.Context(), slog.New(slog.DiscardHandler), settings, cfg.Secrets))

	// The second request with the same key sends nothing.
	for range 2 {
		c.want(200, `{"ok":true,"detail":"`+ntfy.Listener.Addr().String()+` has accepted the message. If it does not arrive, check whether the app has subscribed to this topic."}`,
			"POST", url, `{"channel":"ntfy"}`, "Idempotency-Key", "k")
	}
	if got := received.Load(); got != 1 {
		t.Errorf("ntfy got %d messages, want 1", got)
	}
	c.want(200, `{"ok":false,"detail":"127.0.0.1 has refused the connection. Check the port, and whether the service is running."}`, "POST", url, `{"channel":"email"}`)
	c.want(200, `{"ok":false,"detail":"No other service is set. Put its shoutrrr URL into TAPESHELF_NOTIFY_URLS, or into a file that TAPESHELF_NOTIFY_URLS_FILE names."}`,
		"POST", url, `{"channel":"extra"}`)

	// A test message that got through is off the list of what is left to do after the setup.
	if s, err := setup.New(c.store, events.New()).State(t.Context()); err != nil || s.Tested != notify.Ntfy {
		t.Errorf("the setup has %+v, %v", s, err)
	}

	for body, field := range map[string]string{
		``:                    "channel",
		`{"channel":"phone"}`: "channel",
		`{"channel":"ntfy","url":"http://192.168.1.1/"}`: "url",
	} {
		if details := c.wantError(400, "bad_request", "POST", url, body); details["field"] != field {
			t.Errorf("%s: details = %v, want the field %s", body, details, field)
		}
	}
	c.caller = withScope(access.Manage)
	c.wantError(403, "forbidden_scope", "POST", url, `{"channel":"ntfy"}`)
}
