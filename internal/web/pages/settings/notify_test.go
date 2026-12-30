package settings

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"go.yaml.in/yaml/v4"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// application is an App with what all pages and the sidebar need.
type application interface {
	collections.LeftOutApp
	DrivesApp
	BufferApp
	NotifyApp
	AccessApp
	CatalogApp
	SaveApp
	sse.App
}

// site has the handlers of all pages, as in package web.
type site struct {
	live    *sse.Live
	drives  *DrivesHandler
	buffer  *BufferHandler
	notify  *NotifyHandler
	access  *AccessHandler
	catalog *CatalogHandler
	Save    http.HandlerFunc
}

func handlers(a application) site {
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), func(context.Context) error { return nil }))
	now := func() time.Time { return golden.Now }
	collections.AddLeftOut(live, a, now)
	elsewhere.NewKnocks(live, fixture.Open(fixture.FreshInstall), now) // nobody knocks
	s := site{
		live: live, drives: NewDrives(rd, live, a, now), buffer: NewBuffer(rd, live, a, now), notify: NewNotify(rd, live, a, now),
		access: NewAccess(rd, live, a, now), catalog: NewCatalog(rd, live, a, now),
	}
	s.Save = NewSave(rd, live, a, now, s.drives, s.drives.Writing(), s.drives.Power(), s.buffer, s.notify, s.access, s.catalog).Save
	return s
}

// ask sends a request of the owner to one handler, with a form that may be nil.
func ask(h http.HandlerFunc, method, path string, form url.Values) *httptest.ResponseRecorder {
	return askAs(access.Admin, h, method, path, form)
}

// askAs does what web.Mux does: ui.May knows that everything here that changes something, and
// the download of a backup, is for an administrator.
func askAs(scope access.Scope, h http.HandlerFunc, method, path string, form url.Values) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	accesstest.As(access.Caller{Scope: scope}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r.WithContext(ui.WithMay(r.Context(), func(method, url string) bool {
			reads := method == "GET" && !strings.HasPrefix(url, routes.CatalogBackupFile("")) && url != routes.CollectionPreviewsDelete("photos")
			return reads || scope == access.Admin
		})))
	})).ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

// household is the sample data with the settings of a real application, which can be
// changed, and with a channel that says what the test wants.
type household struct {
	*fixture.App
	real   *app.App
	result notify.Result
	err    error // of TestNotification
	tested []notify.Channel
	last   []notices.Last
}

func (a *household) Settings(ctx context.Context) (config.Settings, error) {
	return a.real.Settings(ctx)
}

func (a *household) ChangeSettings(ctx context.Context, version int64, values map[string]json.RawMessage) (config.Settings, error) {
	return a.real.ChangeSettings(ctx, version, values)
}

// Me is whoever has sent the request, and the tokens are real.
func (a *household) Me(ctx context.Context) (access.Caller, error) { return a.real.Me(ctx) }

func (a *household) Tokens(ctx context.Context) ([]token.Token, error) { return a.real.Tokens(ctx) }

func (a *household) CreateToken(ctx context.Context, name string, scopes []string) (token.Token, config.Secret, error) {
	return a.real.CreateToken(ctx, name, scopes)
}

func (a *household) RevokeToken(ctx context.Context, id string) error {
	return a.real.RevokeToken(ctx, id)
}

func (a *household) TestNotification(_ context.Context, channel notify.Channel) (notify.Result, error) {
	a.tested = append(a.tested, channel)
	result := a.result
	result.Channel = channel
	return result, a.err
}

func (a *household) LastMessages(context.Context) ([]notices.Last, error) { return a.last, nil }

func open(t *testing.T, env ...string) *household {
	t.Helper()
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()}, env...))
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.New(t)
	service, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(slog.New(slog.DiscardHandler), st, nil, nil, app.Versions{})
	a.UseSettings(service)
	return &household{App: fixture.Open(fixture.Everyday), real: a}
}

func (a *household) now(t *testing.T) config.Settings {
	t.Helper()
	s, err := a.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNotifyPage(t *testing.T) {
	for name, a := range map[string]application{
		"notify": fixture.Open(fixture.Everyday), "notify-fresh": fixture.Open(fixture.FreshInstall), "notify-migration": fixture.Open(fixture.Migration),
		"notify-nothing": open(t),
		"notify-locked": open(t, "TAPESHELF_SMTP_URL=smtp://me@mail.example.org:2525", "TAPESHELF_MAIL_TO=you@example.org", "TAPESHELF_QUIET_TO=06:30",
			"TAPESHELF_NOTIFY_URLS=gotify://gotify.example.org/verysecret,ntfy://:hidden@ntfy.sh/x", "TAPESHELF_WEEKLY_SUMMARY=false"),
	} {
		h := handlers(a)
		rec := ask(h.notify.Page, "GET", "/settings/notifications", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
}

// A reader sees the values, and nothing that changes them or sends something. The addresses
// are there only in part, as the API shows them to a token below admin: on ntfy.sh the topic
// works as a password.
func TestNotifyPageForReaders(t *testing.T) {
	h := handlers(fixture.Open(fixture.Everyday))
	rec := askAs(access.Read, h.notify.Page, "GET", "/settings/notifications", nil)
	body := rec.Body.String()
	for _, wrong := range []string{"<form", "hx-patch", `hx-action="/`, `type="submit"`, `type="hidden"`, ` name="notify.mail_to"`,
		"ts-7f3a", `value="you@example.org"`, "tapeshelf@example.org", "tapeshelf%40"} {
		if strings.Contains(body, wrong) {
			t.Errorf("a reader gets %s", wrong)
		}
	}
	for _, shown := range []string{`value="https://ntfy.example.org/…"`, `value="…@example.org"`, `value="smtp.example.org:465"`, `value="…"`, copy.SettingsReadOnly} {
		if !strings.Contains(body, shown) {
			t.Errorf("a reader does not get %s: %d %s", shown, rec.Code, body)
		}
	}
	whole := askAs(access.Admin, h.notify.Page, "GET", "/settings/notifications", nil).Body.String()
	for _, shown := range []string{`value="https://ntfy.example.org/ts-7f3a"`, `value="you@example.org"`, `value="tapeshelf@example.org"`} {
		if !strings.Contains(whole, shown) {
			t.Errorf("an administrator does not get %s: %s", shown, whole)
		}
	}
	golden.Check(t, "notify-reader", templ.Raw(dropStream.ReplaceAllString(body, "")))
}

var (
	input    = regexp.MustCompile(`<input [^>]*>`)
	option   = regexp.MustCompile(`(?s)<select [^>]* name="([^"]+)"([^>]*)>(.*?)</select>`)
	selected = regexp.MustCompile(`<option value="([^"]+)" selected>`)
	attr     = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
)

// sent returns what a browser sends for the form as it is on the page.
func sent(html string) url.Values {
	v := url.Values{}
	for _, tag := range input.FindAllString(html, -1) {
		a := map[string]string{}
		for _, m := range attr.FindAllStringSubmatch(tag, -1) {
			a[m[1]] = m[2]
		}
		if a["name"] == "" || strings.Contains(tag, " disabled") || a["type"] == "checkbox" && !strings.Contains(tag, " checked") {
			continue
		}
		v.Add(a["name"], a["value"])
	}
	for _, m := range option.FindAllStringSubmatch(html, -1) {
		if !strings.Contains(m[2], "disabled") {
			v.Set(m[1], selected.FindStringSubmatch(m[3])[1])
		}
	}
	return v
}

func load(t *testing.T, h site) url.Values {
	t.Helper()
	return sent(ask(h.notify.Page, "GET", "/settings/notifications", nil).Body.String())
}

func TestSave(t *testing.T) {
	a := open(t)
	h := handlers(a)

	// Nothing was changed, so every default stays one.
	form := load(t, h)
	if rec := ask(h.Save, "PATCH", "/settings", form); rec.Code != http.StatusOK || a.now(t).Version != 1 || a.now(t).Notify.QuietFrom.Source != config.FromDefault {
		t.Fatalf("%d, version %d: %s", rec.Code, a.now(t).Version, rec.Body)
	}

	form.Set(fieldTopic, " https://ntfy.sh/my-topic ")
	form.Set(fieldMailTo, "you@example.org")
	form.Set(fieldServer, "smtp.example.org:465")
	form.Set(fieldUser, "me@example.org")
	form.Set(fieldTo, "06:00")
	form.Set(fieldAddress, "https://tapes.example.org")
	form["phone.weekly_summary"] = []string{"false", "true"}
	form["email.problem"] = []string{"false"}
	rec := ask(h.Save, "PATCH", "/settings", form)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(body, `<form id="settings-notify"`) || !strings.Contains(body, "Saved 21:24.") || !strings.Contains(body, `name="version" value="2-`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	n := a.now(t).Notify
	if a.now(t).Web.BaseURL.Value != "https://tapes.example.org" {
		t.Errorf("stored the address %+v", a.now(t).Web)
	}
	if n.NtfyURL.Value != "https://ntfy.sh/my-topic" || n.MailTo.Value != "you@example.org" || n.SMTPURL.Value != "smtps://me%40example.org@smtp.example.org:465" ||
		n.QuietTo.Value != "06:00" || n.QuietFrom.Source != config.FromDefault || n.WeeklySummary.Source != config.FromDefault {
		t.Errorf("stored %+v", n)
	}
	want := config.NotifyRule{Event: config.EventProblem, Phone: true}
	if n.Rules[1] != want || !n.Rules[7].Phone || !n.Rules[7].Email || n.Rules[2].MinJobSeconds != 600 {
		t.Errorf("stored the rules %+v", n.Rules)
	}

	// The answer is a form that can be sent again, and an address can be removed.
	form = sent(body)
	form.Set(fieldServer, "")
	form.Set(fieldUser, "")
	if rec := ask(h.Save, "PATCH", "/settings", form); rec.Code != http.StatusOK || a.now(t).Notify.SMTPURL.Value != "" || a.now(t).Version != 3 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}

	// This page is older than the last change.
	form.Set(fieldTopic, "https://ntfy.sh/other")
	rec = ask(h.Save, "PATCH", "/settings", form)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<hx-partial hx-target="#settings-notify-error"`) || a.now(t).Version != 3 {
		t.Errorf("%d %s", rec.Code, body)
	}
}

// Every error is next to its field, and what was typed stays.
func TestSaveWithMistakes(t *testing.T) {
	a := open(t)
	h := handlers(a)
	form := load(t, h)
	form.Set(fieldTopic, "ntfy.sh")
	form.Set(fieldMailTo, "nobody")
	form.Set(fieldServer, "https://mail")
	form.Set(fieldFrom, "late")
	rec := ask(h.Save, "PATCH", "/settings", form)
	if rec.Code != http.StatusBadRequest || a.now(t).Version != 1 {
		t.Errorf("status %d, version %d", rec.Code, a.now(t).Version)
	}
	golden.Check(t, "notify-mistakes", templ.Raw(rec.Body.String()))
}

// TestLockedValues sends what the page never sends: a value that a variable has set.
func TestLockedValues(t *testing.T) {
	env := []string{"TAPESHELF_NTFY_URL=https://ntfy.sh/mine", "TAPESHELF_SMTP_URL=smtps://me@smtp.example.org:465", "TAPESHELF_MAIL_TO=you@example.org",
		"TAPESHELF_QUIET_FROM=22:30", "TAPESHELF_QUIET_TO=06:30", "TAPESHELF_WEEKLY_SUMMARY=false", "TAPESHELF_BASE_URL=https://tapes.example.org"}
	a := open(t, env...)
	h := handlers(a)
	form, before := load(t, h), a.now(t)
	for name := range form {
		if strings.HasPrefix(name, "notify.") || name == fieldAddress || strings.HasSuffix(name, "weekly_summary") {
			t.Errorf("the form sends the locked value %s", name)
		}
	}
	for field, tt := range map[string]struct{ value, variable string }{
		fieldTopic: {"https://ntfy.sh/theirs", "TAPESHELF_NTFY_URL"}, fieldMailTo: {"them@example.org", "TAPESHELF_MAIL_TO"},
		fieldServer: {"evil.example.org", "TAPESHELF_SMTP_URL"}, fieldUser: {"them", "TAPESHELF_SMTP_URL"},
		fieldAddress: {"https://evil.example.org", "TAPESHELF_BASE_URL"},
		fieldFrom:    {"01:00", "TAPESHELF_QUIET_FROM"}, fieldTo: {"02:00", "TAPESHELF_QUIET_TO"},
		"phone.weekly_summary": {"true", "TAPESHELF_WEEKLY_SUMMARY"},
	} {
		forged := maps.Clone(form)
		forged[field] = []string{tt.value}
		// Something else that is allowed is not stored either.
		forged["email.tape_needed"] = []string{"true"}
		rec := ask(h.Save, "PATCH", "/settings", forged)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict || !strings.Contains(body, "is set by "+tt.variable+" and cannot be changed here.") || strings.Contains(body, tt.value+`"`) && tt.value != "true" && !strings.Contains(tt.value, ":00") {
			t.Errorf("%s: %d %s", field, rec.Code, body)
		}
		if after := a.now(t); after.Version != before.Version || after.Notify.Rules[0].Email || after.Notify.NtfyURL != before.Notify.NtfyURL {
			t.Errorf("%s: the settings are now %+v", field, after.Notify)
		}
	}
}

// Secrets never get to the page: not those of the environment, and not one that somebody
// has typed into the wrong field.
func TestSecretsStayAway(t *testing.T) {
	a := open(t, "TAPESHELF_NOTIFY_URLS=gotify://gotify.example.org/verysecret,telegram://123:verysecret@telegram?chats=1,2")
	h := handlers(a)
	a.result = notify.Result{Status: notify.Failed, Detail: "telegram refuses the token."}
	form := load(t, h)
	body := ask(h.notify.Page, "GET", "/settings/notifications", nil).Body.String()
	if !strings.Contains(body, "gotify://…") || !strings.Contains(body, "telegram://…") || strings.Contains(body, "verysecret") || strings.Contains(body, "gotify.example.org") {
		t.Errorf("the page has %s", body)
	}
	for field, typed := range map[string][]string{
		fieldTopic:   {"https://me:verysecret@ntfy.sh/mine", "https://tk_verysecret@ntfy.sh/mine", "https://ntfy.sh/mine?auth=verysecret", "ntfy.sh/mine?auth=verysecret", "https://me:very@verysecret@ntfy.sh/mine"},
		fieldAddress: {"https://me:verysecret@tapes.example.org", "https://tapes.example.org?token=verysecret"},
		fieldServer:  {"smtps://me:verysecret@smtp.example.org", "me:verysecret@smtp.example.org:465", "smtp.example.org#verysecret"},
	} {
		for _, value := range typed {
			form := maps.Clone(form)
			form.Set(field, value)
			rec := ask(h.Save, "PATCH", "/settings", form)
			if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "verysecret") || !strings.Contains(rec.Body.String(), `aria-invalid="true"`) {
				t.Errorf("%s: %d %s", value, rec.Code, rec.Body)
			}
		}
	}
}

// TestSwitchedOffSummary has a weekly summary that the API has switched off. Its rule
// stays as it is until somebody ticks one of its boxes.
func TestSwitchedOffSummary(t *testing.T) {
	a := open(t)
	h := handlers(a)
	if _, err := a.ChangeSettings(t.Context(), 1, map[string]json.RawMessage{fieldWeekly: json.RawMessage("false")}); err != nil {
		t.Fatal(err)
	}
	form := load(t, h)
	if on, _ := ticked(form, "email.weekly_summary"); on {
		t.Error("the page shows a summary that nobody gets")
	}
	form.Set(fieldMailTo, "you@example.org")
	ask(h.Save, "PATCH", "/settings", form)
	if n := a.now(t).Notify; n.WeeklySummary.Value || !n.Rules[7].Email || n.MailTo.Value == "" {
		t.Errorf("another change has touched the summary: %+v", n)
	}
	form.Set(fieldVersion, "3")
	form["phone.weekly_summary"] = []string{"false", "true"}
	ask(h.Save, "PATCH", "/settings", form)
	if n := a.now(t).Notify; !n.WeeklySummary.Value || !n.Rules[7].Phone || n.Rules[7].Email {
		t.Errorf("a tick does not switch it on: %+v", n)
	}
}

func TestTest(t *testing.T) {
	a := open(t)
	h := handlers(a)
	send := func(channel string) *httptest.ResponseRecorder {
		return ask(h.notify.Test, "POST", "/settings/notifications/test", url.Values{fieldChannel: {channel}, fieldTopic: {"https://ntfy.sh/not-saved"}})
	}
	for name, tt := range map[string]struct {
		channel notify.Channel
		status  notify.Status
		detail  string
		want    string
	}{
		"sent":       {notify.Ntfy, notify.Sent, "ntfy.sh has accepted the message.", `text-ok" role="status">✓ 21:24 · ntfy.sh has accepted the message.`},
		"failed":     {notify.Email, notify.Failed, "smtp.example.org did not answer within 15 seconds.", `text-bad" role="status">✗ 21:24 · smtp.example.org did not answer`},
		"partly":     {notify.Extra, notify.PartlySent, "gotify has accepted the message. telegram refuses the token.", `text-warn" role="status">✗ 21:24 · gotify has accepted`},
		"not set up": {notify.Ntfy, notify.NotConfigured, "Set the address first.", `settings-result" role="status">Set the address first.`},
	} {
		a.tested, a.result = nil, notify.Result{Status: tt.status, Detail: tt.detail}
		rec := send(string(tt.channel))
		// Only the line with the result: a form with everything would undo what somebody
		// types in the meantime.
		start := `<hx-partial hx-target="#settings-notify-` + string(tt.channel) + `-test" hx-swap="outerMorph"><p id="settings-notify-` + string(tt.channel) + `-test"`
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.HasPrefix(body, start) || !strings.Contains(body, tt.want) || strings.Contains(body, "<form") {
			t.Errorf("%s: %d %s", name, rec.Code, body)
		}
		if !slices.Equal(a.tested, []notify.Channel{tt.channel}) {
			t.Errorf("%s: tested %v", name, a.tested)
		}
	}
	a.err = errors.New("the settings cannot be read")
	if rec := send("ntfy"); rec.Code != http.StatusInternalServerError || !strings.HasPrefix(rec.Body.String(), `<hx-partial hx-target="#settings-notify-error"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(ask(h.notify.Page, "GET", "/settings/notifications", nil).Body.String(), `id="settings-notify-ntfy-test"`) {
		t.Error("the page has no place for the result")
	}
}

// The page shows the last message of each channel that is set up, also after something was saved.
func TestLastMessages(t *testing.T) {
	a := open(t, "TAPESHELF_NTFY_URL=https://ntfy.example.org/ts-7f3a")
	h := handlers(a)
	yesterday := golden.Now.AddDate(0, 0, -1)
	a.last = []notices.Last{
		{Result: notify.Result{Channel: notify.Ntfy, Status: notify.Failed, Detail: "ntfy.sh did not answer within 15 seconds."}, At: yesterday, Title: "Insert T008", Retries: true},
		{Result: notify.Result{Channel: notify.Email, Status: notify.Sent, Detail: "It was sent."}, At: yesterday, Title: "To nobody"},
	}
	for name, body := range map[string]string{
		"the page": ask(h.notify.Page, "GET", "/settings/notifications", nil).Body.String(),
		"a change": ask(h.Save, "PATCH", "/settings", url.Values{fieldForm: {notifyID}, "version": {"1"}, fieldFrom: {"22:00"}}).Body.String(),
	} {
		if want := `text-bad" role="status">✗ Dec 17, 21:24 · “Insert T008”: ntfy.sh did not answer within 15 seconds. tapeshelf tries it again by itself.</p>`; !strings.Contains(body, want) || strings.Contains(body, "To nobody") {
			t.Errorf("%s does not have %q only: %s", name, want, body)
		}
	}
}

func TestMailServer(t *testing.T) {
	for _, tt := range []struct{ address, server, user string }{
		{"", "", ""},
		{"smtps://me@smtp.example.org:465", "smtp.example.org:465", "me"},
		{"smtps://me%40example.org@smtp.example.org", "smtp.example.org", "me@example.org"},
		{"smtp://smtp.example.org:587", "smtp.example.org:587", ""},
		{"smtp://smtp.example.org", "smtp://smtp.example.org", ""},
		{"smtps://smtp.example.org:2465", "smtps://smtp.example.org:2465", ""},
		{"smtp://me@[::1]:25", "[::1]:25", "me"},
		{"smtps://[::1]", "[::1]", ""},
	} {
		server, user := mailServer(tt.address)
		if server != tt.server || user != tt.user {
			t.Errorf("%s is %q and %q, want %q and %q", tt.address, server, user, tt.server, tt.user)
		}
		if got := mailURL(server, user); got != tt.address {
			t.Errorf("%q and %q make %s, want %s", server, user, got, tt.address)
		}
	}
}

func TestQuietHours(t *testing.T) {
	for _, tt := range []struct{ from, to, note string }{
		{"23:00", "07:00", "Tape changes wait for the morning; problems are sent anyway."},
		{"13:00", "15:30", "Tape changes wait until 15:30; problems are sent anyway."},
		{"00:00", "06:00", "Tape changes wait until 06:00; problems are sent anyway."},
		{"00:00", "00:00", "The same time twice means no quiet hours."},
	} {
		if got := quietNote(tt.from, tt.to); got != tt.note {
			t.Errorf("%s to %s: %q", tt.from, tt.to, got)
		}
	}
	vm := newTimes(fieldTo, "", config.Setting[string]{Value: "15:30"}, nil, nil)
	if i := slices.IndexFunc(vm.Options, func(o OptionVM) bool { return o.Selected }); len(vm.Options) != 25 || vm.Options[i].Value != "15:30" || vm.Options[i-1].Value != "15:00" {
		t.Errorf("a time that is no full hour: %+v", vm.Options)
	}
}

// TestNotificationVariables compares the list on the page with the variables that exist.
func TestNotificationVariables(t *testing.T) {
	var shown struct{ Environment map[string]string }
	if err := yaml.Unmarshal([]byte(copy.SettingsNotifyCompose), &shown); err != nil {
		t.Fatal(err)
	}
	var want []string
	n := open(t).now(t).Notify
	for _, s := range []config.Setting[string]{n.NtfyURL.Setting, n.SMTPURL.Setting, n.MailTo.Setting, n.QuietFrom, n.QuietTo} {
		want = append(want, s.EnvVar)
	}
	// The services are in a file, because their addresses have tokens in them.
	want = append(want, n.WeeklySummary.EnvVar, n.ExtraURLs.EnvVar+"_FILE", "TAPESHELF_NTFY_TOKEN_FILE", copy.SettingsNotifyPasswordFile)
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(shown.Environment)); !slices.Equal(got, want) {
		t.Errorf("the page lists %v, want %v", got, want)
	}
	var env []string
	for name, value := range shown.Environment {
		if !slices.Contains(config.Variables(), name) {
			t.Errorf("there is no variable %s", name)
		}
		if !strings.HasSuffix(name, "_FILE") {
			env = append(env, name+"="+value)
		}
	}
	if _, err := config.Load(append(env, "TAPESHELF_DATA_DIR="+t.TempDir())); err != nil {
		t.Errorf("the example does not work: %v", err)
	}
}
