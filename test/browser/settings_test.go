package browser

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// notificationsSite is the real application with a notifier that sends for real.
func notificationsSite(t *testing.T) http.Handler {
	t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{})
	a.UseSettings(current)
	a.UseNotifier(notify.New(t.Context(), log, current.Get, cfg.Secrets))
	return behindGate(t, web.DemoRoutes(log, web.Demo{App: a, Now: time.Now}))
}

// TestNotifications saves a channel and sends a test to it, while somebody types into
// another field: the answer to the test must not touch that.
func TestNotifications(t *testing.T) {
	t.Parallel()
	arrived, answer := make(chan string, 1), make(chan int)
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		arrived <- r.URL.Path
		w.WriteHeader(<-answer)
		io.WriteString(w, `{"id":"1"}`)
	}))
	defer ntfy.Close()
	p := open(t, serve(t, notificationsSite(t))+routes.SettingsNotify())
	p.expect("/settings: status 400")
	const topic, result, send = "#settings-notify-ntfy-url", "#settings-notify-ntfy-test", `#settings-notify button[aria-label="Send a test, Phone"]`
	text := func(selector string) string { return `document.querySelector("` + selector + `")?.textContent` }

	p.waitUntil("a test needs an address", `document.querySelector('`+send+`').ariaDisabled === "true"`)
	p.click(topic)
	p.press("ntfy.sh\r")
	p.waitUntil("the error is next to the address, with what was typed",
		text(topic+"-error")+`?.startsWith("Topic URL must be") && document.querySelector("`+topic+`").value === "ntfy.sh"`)
	p.run(`document.querySelector("` + topic + `").select()`)
	p.press(ntfy.URL + "/my-topic\r")
	p.waitUntil("it is saved", text(`#settings-notify > .row > [role=status]`)+`.startsWith("Saved ") && !document.querySelector("`+topic+`-error")`)

	for status, want := range map[int]string{http.StatusOK: "has accepted the message", http.StatusForbidden: "✗"} {
		p.click(send)
		if path := <-arrived; path != "/my-topic" && path != "/" {
			t.Errorf("the test went to %s", path)
		}
		p.run(`document.querySelector("#settings-notify-mail-to").value = ""`)
		p.click("#settings-notify-mail-to")
		p.press("you@")
		answer <- status
		p.waitUntil("the result is below the channel", text(result)+`.includes("`+want+`")`)
		if got := value[string](p, `document.querySelector("#settings-notify-mail-to").value`); got != "you@" {
			t.Errorf("after a test, the email address is %q", got)
		}
	}
}

// TestCopy presses the button below an example for compose.yml. A page without HTTPS has
// no navigator.clipboard, so the test takes it away too. It also replaces the old command,
// because a test must not write to the clipboard of whoever runs it.
func TestCopy(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, notificationsSite(t))+routes.SettingsNotify())
	p.run(`window.copied = []; document.execCommand = (command) => command === "copy" && window.copied.push(String(getSelection())) > 0`)
	p.run(`Object.defineProperty(navigator, "clipboard", {value: undefined, configurable: true})`)
	p.click("[data-copy]")
	p.waitUntil("the old command copies the example",
		`copied.length === 1 && copied[0].includes("TAPESHELF_NTFY_URL") && document.querySelector("[data-copy] + [role=status]").textContent === "Copied."`)

	p.run(`document.execCommand = () => false`)
	p.click("[data-copy]")
	p.waitUntil("the example is selected", `document.querySelector("[data-copy] + [role=status]").textContent.startsWith("Selected.") && String(getSelection()).includes("TAPESHELF_NTFY_URL")`)

	p.run(`Object.defineProperty(navigator, "clipboard", {value: {writeText: async (text) => { window.written = text }}})`)
	p.click("[data-copy]")
	p.waitUntil("the clipboard has the example",
		`window.written === document.querySelector(".settings-copy pre").textContent && document.querySelector("[data-copy] + [role=status]").textContent === "Copied."`)
}
