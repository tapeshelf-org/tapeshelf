package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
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
	a.UseEvents(bus)
	a.UseNotifier(notify.New(t.Context(), log, current.Get, cfg.Secrets))
	a.UseSetup(setuptest.Done(t, st, bus))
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
	t.Cleanup(func() { stop(); waitForEnd(t, "the backups", &wait) })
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
		select {
		case status := <-answer:
			w.WriteHeader(status)
		case <-r.Context().Done():
			return
		}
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
		if path := receive(t, "the message for the phone", arrived); path != "/my-topic" && path != "/" {
			t.Errorf("the test went to %s", path)
		}
		p.run(`document.querySelector("#settings-notify-mail-to").value = ""`)
		p.click("#settings-notify-mail-to")
		p.press("you@")
		give(t, "the server of the channel", answer, status)
		p.waitUntil("the result is below the channel", text(result)+`.includes("`+want+`")`)
		if got := value[string](p, `document.querySelector("#settings-notify-mail-to").value`); got != "you@" {
			t.Errorf("after a test, the email address is %q", got)
		}
	}
	p.run(`location.reload()`)
	p.waitUntil("the result is still there", text(result)+`?.includes("“Test from tapeshelf”")`)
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
	if q := receive(t, "the question", questions); !strings.Contains(q, "Revoke the token nas-cron?") || !strings.Contains(q, "cannot be undone") {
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

// TestSettingsFollow changes settings while other tabs show them. A tab follows, but never loses
// what somebody types there, and nobody takes back a change that they have not seen.
func TestSettingsFollow(t *testing.T) {
	t.Parallel()
	site, a, _ := siteWithSettings(t)
	base := serve(t, site)
	owner := access.With(t.Context(), accesstest.Owner)
	change := func(values map[string]string) {
		t.Helper()
		now, err := a.Settings(owner)
		if err != nil {
			t.Fatal(err)
		}
		raw := map[string]json.RawMessage{}
		for name, value := range values {
			raw[name] = json.RawMessage(value)
		}
		if _, err := a.ChangeSettings(owner, now.Version, raw); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() config.WritingSettings {
		t.Helper()
		now, err := a.Settings(owner)
		if err != nil {
			t.Fatal(err)
		}
		return now.Writing
	}
	const (
		form, memory, repeat = "#settings-writing", "#settings-writing-buffer-mb", "#settings-writing-sync-every-gb"
		size, below          = "#settings-writing-staging-gb", "#settings-writing-stage-below-mb-s"
		always, stage        = "#settings-writing-stage-always", "#settings-writing-stage"
		after                = "#settings-drives-eject-eject-after-minutes" // in another form of the same page
	)
	has := func(field, value string) string {
		return fmt.Sprintf(`document.querySelector(%q).value === %q`, field, value)
	}
	text := func(element string) string { return `document.querySelector("` + element + `").innerText` }
	typed := func(p *page, field, value string) {
		t.Helper()
		p.run(fmt.Sprintf(`document.querySelector(%q).select()`, field))
		p.press(value)
	}

	p, watched := open(t, base+routes.SettingsDrives()), open(t, base+routes.SettingsDrives())
	messages, signIn, numbers := open(t, base+routes.SettingsNotify()), open(t, base+routes.SettingsAccess()), open(t, base+routes.SettingsCatalog())

	// The speed is there only for the choice that needs it.
	if value[bool](p, `document.querySelector("`+below+`").checkVisibility()`) {
		t.Error("the speed is there without its choice")
	}
	p.run(`const stage = document.querySelector("` + stage + `"); stage.value = "own"; stage.dispatchEvent(new Event("change", { bubbles: true }))`)
	typed(p, below, "70")
	typed(p, always, "/storage/tv")
	typed(p, memory, "500")
	p.press("\r")
	p.waitUntil("the form is saved", text(form)+`.includes("Saved ")`)
	watched.waitUntil("the other tab follows", has(memory, "500")+" && "+has(always, "/storage/tv")+" && "+has(stage, "own")+` && document.querySelector("`+below+`").checkVisibility() && `+has(below, "70"))

	// "Saved" is about this tab, so the stream, which knows nothing of it, leaves it there.
	change(map[string]string{"writing.staging_gb": "120", "notify.mail_to": `"you@example.org"`, "numbering.prefix": `"K"`, "access.user_header": `"X-User"`})
	p.waitUntil("the stream brings the form", has(size, "120"))
	if !value[bool](p, text(form)+`.includes("Saved ")`) {
		t.Error("an update has taken “Saved” away")
	}
	watched.waitUntil("the other tab follows again", has(size, "120"))
	messages.waitUntil("the page Notifications follows", has("#settings-notify-mail-to", "you@example.org"))
	numbers.waitUntil("the page Catalog follows", has("#settings-catalog-prefix", "K"))
	signIn.waitUntil("the page Access follows", has("#settings-signin-user-header", "X-User"))
	made, _, err := a.CreateToken(owner, "dashboard", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	signIn.waitUntil("the new token is there", text("#settings-tokens")+`.includes("dashboard")`)
	if err := a.RevokeToken(owner, made.ID); err != nil {
		t.Fatal(err)
	}
	signIn.waitUntil("the token is gone", "!"+text("#settings-tokens")+`.includes("dashboard")`)

	// Somebody types, and goes to the next field. Meanwhile other settings change.
	typed(p, memory, "600")
	p.press("\t")
	change(map[string]string{"drives.eject_after_minutes": "45"})
	p.waitUntil("the stream brings the other form", has(after, "45"))
	if !value[bool](p, has(memory, "600")) {
		t.Error("an update has taken what was typed")
	}
	p.click(form + " button")
	watched.waitUntil("the other tab has it", has(memory, "600"))
	if got := stored(); got.BufferMB.Value != 600 || got.StagingGB.Value != 120 {
		t.Errorf("stored %+v", got)
	}

	// Now the same setting changes, and another one of this form. Nothing is lost on either side.
	typed(p, memory, "700")
	p.press("\t")
	change(map[string]string{"drives.eject_after_minutes": "50", "writing.buffer_mb": "800", "writing.sync_every_gb": "20"})
	p.waitUntil("the stream brings the other form again", has(after, "50"))
	if !value[bool](p, has(memory, "700")+" && "+has(repeat, "10")) {
		t.Error("an update has changed the form in which somebody types")
	}
	p.expect("/settings: status 409")
	p.click(form + " button")
	p.waitUntil("the change is refused", text("#settings-writing-error")+`.includes("changed in the meantime")`)
	if got := stored(); got.BufferMB.Value != 800 || !value[bool](p, has(memory, "700")) {
		t.Errorf("stored %+v", got)
	}

	// What is wrong stays there with its message.
	typed(watched, memory, "1")
	watched.expect("/settings: status 400")
	watched.press("\r")
	watched.waitUntil("the mistake is shown", text(form)+`.includes("from 64 to 64000")`)
	change(map[string]string{"drives.eject_after_minutes": "55", "writing.buffer_mb": "900"})
	watched.waitUntil("the stream brings the other form", has(after, "55"))
	if !value[bool](watched, has(memory, "1")+" && "+text(form)+`.includes("from 64 to 64000")`) {
		t.Error("an update has taken the mistake and its message away")
	}
}

// TestTypingWhileSaving types into a form while the answer to its Save is on the way. The answer
// knows only what was sent, and leaves what was typed since then, in a field that was sent and
// in one that was not.
func TestTypingWhileSaving(t *testing.T) {
	t.Parallel()
	site, a, _ := siteWithSettings(t)
	save := hold(site, "PATCH "+routes.Settings())
	url := serve(t, save)
	t.Cleanup(func() { close(save.release) }) // an answer that is still held goes with the test
	p := open(t, url+routes.SettingsDrives())
	const form, memory, repeat = "#settings-writing", "#settings-writing-buffer-mb", "#settings-writing-sync-every-gb"
	typed := func(field, value string) {
		t.Helper()
		p.run(fmt.Sprintf(`document.querySelector(%q).select()`, field))
		p.press(value)
	}
	values := `[...document.querySelectorAll("` + memory + `, ` + repeat + `")].map((field) => field.value).join(" ")`

	typed(memory, "500\r")
	save.wait(t)
	typed(memory, "600\t")
	typed(repeat, "20\t")
	save.letOne(t)
	p.waitUntil("the form is saved", `document.querySelector("`+form+`").innerText.includes("Saved ")`)
	if got := value[string](p, values); got != "600 20" {
		t.Errorf("after the answer, the fields have %q, want what was typed", got)
	}
	p.click(form + " button")
	save.wait(t)
	save.letOne(t)
	p.waitUntil("what was typed is saved", values+` === "600 20" && document.querySelector("`+memory+`").defaultValue === "600"`)
	now, err := a.Settings(access.With(t.Context(), accesstest.Owner))
	if err != nil {
		t.Fatal(err)
	}
	if got := now.Writing; got.BufferMB.Value != 600 || got.SyncEveryGB.Value != 20 {
		t.Errorf("stored %+v", got)
	}
}
