package browser

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// settingsSite is the real application with a notifier that sends for real, and with
// backups of the catalog.
func settingsSite(t *testing.T) http.Handler {
	site, _, _ := siteWithSettings(t)
	return site
}

// siteWithSettings is settingsSite with its application and its storage folder.
func siteWithSettings(t *testing.T) (site http.Handler, a *app.App, root string) {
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
	a, root = app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{}), t.TempDir()
	a.UseSettings(current)
	a.UseNotifier(notify.New(t.Context(), log, current.Get, cfg.Secrets))
	a.UseSetup(setup.New(st, bus))
	a.UseLibrary(library.New(st, bus, current))
	a.UseCollections(collection.New(st, bus, storage.New(storage.Config{Root: root, Log: log, Bus: bus})))
	backups, err := backup.Open(t.Context(), backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get})
	if err != nil {
		t.Fatal(err)
	}
	a.UseCatalog(catalog.New(st), backups)
	ctx, stop := context.WithCancel(context.Background())
	var wait sync.WaitGroup
	wait.Go(func() { backups.Run(ctx) })
	t.Cleanup(func() { stop(); wait.Wait() })
	return behindGate(t, web.Routes(log, a, bus, nil)), a, root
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
	p := open(t, serve(t, settingsSite(t))+routes.SettingsNotify())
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
	p := open(t, serve(t, settingsSite(t))+routes.SettingsNotify())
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

// TestToken makes a token, sees its secret once, and revokes it. The secret is gone after
// the button Back, and it is in nothing that the browser keeps.
func TestToken(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, settingsSite(t))+routes.SettingsAccess())
	p.expect("/tokens: status 400")
	const secret, name = "#settings-token[data-secret] pre", "#settings-token-name"

	p.click("#settings-token summary")
	p.click(name)
	p.press("\r")
	p.waitUntil("the error is next to the name",
		`document.querySelector("`+name+`-error")?.textContent.startsWith("Name must be") && document.querySelector("#settings-token details").open`)
	p.click(name)
	p.press("nas-cron")
	p.click(`#settings-token [value="queue"]`)
	p.press("\r")
	p.waitUntil("the secret and the token are there",
		`document.querySelector("`+secret+`")?.textContent.startsWith("ts_") && document.querySelector("#settings-tokens tbody").textContent.includes("nas-cron")`)

	// What the browser still has of the answers, and what tapeshelf says again.
	if text := value[string](p, `(async () => {
		const read = async (url) => (await fetch(url, {cache: "force-cache"})).text();
		const again = await Promise.all(["/settings/access", "/frag/settings-token", "/frag/settings-tokens"].map(read));
		return again.join("") + JSON.stringify([history.state, {...localStorage}, {...sessionStorage}]);
	})()`); strings.Contains(text, "ts_") || !strings.Contains(text, "nas-cron") {
		t.Errorf("the secret can be read again: %s", text)
	}

	p.click(`.tabs a[href="/settings/catalog"]`)
	p.do("wait for the next page", chromedp.WaitVisible(chromedp.CSS("#settings-catalog")))
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	// The page may come back as it was, without the secret, and then load itself again.
	p.do("wait for the form", chromedp.WaitVisible(chromedp.CSS("form#settings-token")))
	p.waitUntil("the form is back, without the secret",
		`document.querySelector("form#settings-token") && document.querySelector("#settings-tokens tbody").textContent.includes("nas-cron") && !document.documentElement.innerHTML.includes("ts_")`)

	questions := make(chan string, 2)
	accept := false
	p.tab.OnDialog(func(question string) bool { questions <- question; return accept })
	p.click("#settings-tokens button")
	if q := <-questions; !strings.Contains(q, "Revoke the token nas-cron?") || !strings.Contains(q, "cannot be undone") {
		t.Errorf("the question is %q", q)
	}
	p.waitUntil("nothing has happened", `document.querySelector("#settings-tokens tbody").textContent.includes("nas-cron")`)
	accept = true
	p.click("#settings-tokens button")
	p.waitUntil("the token is gone", `!document.querySelector("#settings-tokens tbody")`)
}

// TestBackupWhileTyping starts a backup on the page with the settings of the backups. The
// state of the backup changes inside the form, and what was typed into the form stays.
func TestBackupWhileTyping(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	p := open(t, serve(t, settingsSite(t))+routes.SettingsCatalog())
	const dir, prefix, state = "#settings-catalog-backup-dir", "#settings-catalog-prefix", "#settings-backup"
	// The path is long, and each key takes a while in a busy browser. So it is not typed.
	p.run(`const dir = document.querySelector("` + dir + `"); dir.focus(); dir.value = "` + folder + `"`)
	p.press("\r")
	p.waitUntil("the folder is saved", `document.querySelector("`+state+`").textContent.includes("`+folder+`")`)

	p.run(`document.querySelector("` + prefix + `").select()`)
	p.press("K")
	p.click(state + " button")
	p.waitUntil("the backup is there", `document.querySelector("`+state+`").textContent.includes("1 backup in the folder")`)
	if got := value[string](p, `document.querySelector("`+prefix+`").value`); got != "K" {
		t.Errorf("after the backup, the prefix is %q", got)
	}
	p.click(prefix)
	p.press("\r")
	p.waitUntil("the prefix is saved", `document.querySelector("`+state+`").textContent.includes("1 backup") && document.querySelector("#settings-catalog .kv").textContent.includes("K001")`)
}

// TestSettingsOnAPhone looks for anything that makes a page wider than the window.
func TestSettingsOnAPhone(t *testing.T) {
	t.Parallel()
	address := serve(t, settingsSite(t))
	for _, path := range []string{routes.SettingsAccess(), routes.SettingsCatalog()} {
		p := openSized(t, address+path, 390, 844)
		p.run(`for (const d of document.querySelectorAll("details")) d.open = true`)
		if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
			t.Errorf("%s is %d px wide", path, wide)
		}
	}
}
