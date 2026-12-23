package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

const settingsURL = "/api/v1/settings"

// newSettingsClient returns a client for an instance with these variables. There is
// no gate, so a change of the sign-in locks nobody out; cmd/tapeshelf tests that.
func newSettingsClient(t *testing.T, st *store.Store, environ ...string) *client {
	t.Helper()
	current := openSettings(t, st, environ...)
	c := newClient(t, app.Versions{})
	log := slog.New(slog.NewTextHandler(c.log, nil))
	a := app.New(log, st, nil, nil, app.Versions{})
	a.UseSetup(setuptest.Done(t, st, events.New()))
	a.UseSettings(current)
	c.api = New(log, a, events.New())
	return c
}

func openSettings(t *testing.T, st *store.Store, environ ...string) *settings.Service {
	t.Helper()
	cfg, err := config.Load(append(environ, "TAPESHELF_DATA_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	return current
}

// groups is the JSON of the settings without the version.
type groups map[string]map[string]json.RawMessage

// settings sends a request whose answer is the settings.
func (c *client) settings(method, body string) (version int64, g groups) {
	c.t.Helper()
	rec := c.call(method, settingsURL, body)
	var all map[string]json.RawMessage
	err := json.Unmarshal(rec.Body.Bytes(), &all)
	if err == nil && rec.Code == 200 {
		err = json.Unmarshal(all["version"], &version)
	}
	delete(all, "version")
	g = groups{}
	for name, content := range all {
		var fields map[string]json.RawMessage
		if json.Unmarshal(content, &fields) == nil {
			g[name] = fields
		}
	}
	if err != nil || rec.Code != 200 {
		c.t.Fatalf("%s %s %s = %d %s, want the settings", method, settingsURL, body, rec.Code, rec.Body)
	}
	return version, g
}

func (g groups) want(t *testing.T, name, value string) {
	t.Helper()
	group, field, _ := strings.Cut(name, ".")
	if got := string(g[group][field]); got != value {
		t.Errorf("%s = %s, want %s", name, got, value)
	}
}

func TestGetSettings(t *testing.T) {
	t.Parallel()
	c := newSettingsClient(t, storetest.New(t), "TAPESHELF_NTFY_URL=https://ntfy.example.org/ts-7f3a", "TAPESHELF_NOTIFY_URLS=gotify://host/hunter2")
	c.caller = withScope(access.Admin)
	c.want(200, `{"version":1,`+
		`"access":{"trusted_proxy":{"value":"","source":"default","env_var":"TAPESHELF_TRUSTED_PROXY"},`+
		`"user_header":{"value":"Remote-User","source":"default","env_var":"TAPESHELF_USER_HEADER"},`+
		`"proxy_only":{"value":true,"source":"default","env_var":"TAPESHELF_PROXY_ONLY"}},`+
		`"notify":{"ntfy_url":{"value":"https://ntfy.example.org/ts-7f3a","source":"env","env_var":"TAPESHELF_NTFY_URL","set":true},`+
		`"smtp_url":{"value":"","source":"default","env_var":"TAPESHELF_SMTP_URL","set":false},`+
		`"mail_to":{"value":"","source":"default","env_var":"TAPESHELF_MAIL_TO","set":false},`+
		`"extra_urls":{"value":["gotify://…"],"source":"env","env_var":"TAPESHELF_NOTIFY_URLS"},`+
		`"quiet_from":{"value":"23:00","source":"default","env_var":"TAPESHELF_QUIET_FROM"},`+
		`"quiet_to":{"value":"07:00","source":"default","env_var":"TAPESHELF_QUIET_TO"},`+
		`"rules":[{"event":"tape_needed","phone":true,"email":false,"min_job_seconds":0},`+
		`{"event":"problem","phone":true,"email":true,"min_job_seconds":0},`+
		`{"event":"job_finished","phone":true,"email":false,"min_job_seconds":600},`+
		`{"event":"check_or_copy_due","phone":false,"email":true,"min_job_seconds":0},`+
		`{"event":"exporter_failed","phone":false,"email":true,"min_job_seconds":0},`+
		`{"event":"tape_ejected","phone":true,"email":false,"min_job_seconds":0},`+
		`{"event":"buffer_needed","phone":true,"email":false,"min_job_seconds":0},`+
		`{"event":"weekly_summary","phone":false,"email":true,"min_job_seconds":0}],`+
		`"weekly_summary":{"value":true,"source":"default","env_var":"TAPESHELF_WEEKLY_SUMMARY"}},`+
		`"numbering":{"prefix":{"value":"T","source":"default","env_var":"TAPESHELF_TAPE_PREFIX"},`+
		`"digits":{"value":3,"source":"default","env_var":"TAPESHELF_TAPE_DIGITS"},`+
		`"copy_scheme":{"value":"plus_100","source":"default","env_var":"TAPESHELF_COPY_SCHEME"}},`+
		`"catalog":{"backup_dir":{"value":"/storage/backup/tapeshelf","source":"default","env_var":"TAPESHELF_BACKUP_DIR"},`+
		`"backup_keep":{"value":30,"source":"default","env_var":"TAPESHELF_BACKUP_KEEP"},`+
		`"keep_owner":{"value":true,"source":"default","env_var":"TAPESHELF_KEEP_OWNER"},`+
		`"keep_mime":{"value":true,"source":"default","env_var":"TAPESHELF_KEEP_MIME"},`+
		`"keep_xattrs":{"value":false,"source":"default","env_var":"TAPESHELF_KEEP_XATTRS"}},`+
		`"checks":{"every_months":{"value":12,"source":"default","env_var":"TAPESHELF_CHECK_EVERY_MONTHS"}},`+
		`"scan":{"at":{"value":"03:00","source":"default","env_var":"TAPESHELF_SCAN_AT"}},`+
		`"drives":{"eject_after_minutes":{"value":0,"source":"default","env_var":"TAPESHELF_EJECT_AFTER_MINUTES"},`+
		`"poweroff_after_minutes":{"value":0,"source":"default","env_var":"TAPESHELF_POWEROFF_AFTER_MINUTES"}},`+
		`"writing":{"buffer_mb":{"value":2000,"source":"default","env_var":"TAPESHELF_BUFFER_MB"},`+
		`"stage_below_mb_s":{"value":-1,"source":"default","env_var":"TAPESHELF_STAGE_BELOW_MB_S"},`+
		`"staging_gb":{"value":100,"source":"default","env_var":"TAPESHELF_STAGING_GB"},`+
		`"stage_always":{"value":[],"source":"default","env_var":"TAPESHELF_STAGE_ALWAYS"},`+
		`"sync_every_gb":{"value":10,"source":"default","env_var":"TAPESHELF_SYNC_EVERY_GB"},`+
		`"spool_start":{"value":"in_time","source":"default","env_var":"TAPESHELF_SPOOL_START"}},`+
		`"web":{"base_url":{"value":"","source":"default","env_var":"TAPESHELF_BASE_URL"}}}`,
		"GET", settingsURL, "")
}

// TestAddressesBelowAdmin: on ntfy.sh the topic works as a password, and a token with read is
// the kind that a dashboard gets. Only whoever may change the settings sees the addresses
// whole; the others see where messages go.
func TestAddressesBelowAdmin(t *testing.T) {
	t.Parallel()
	c := newSettingsClient(t, storetest.New(t), "TAPESHELF_NTFY_URL=https://ntfy.example.org/ts-7f3a")
	version, _ := c.settings("PATCH", `{"version":1,"notify":{"smtp_url":"smtps://nas-mailer@smtp.example.org:465","mail_to":"household@example.org"}}`)
	for _, scope := range access.Scopes {
		c.caller = withScope(scope)
		got, g := c.settings("GET", "")
		ntfy, smtp, mailTo := `"https://ntfy.example.org/…"`, `"smtps://…@smtp.example.org:465"`, `"…@example.org"`
		if scope == access.Admin {
			ntfy, smtp, mailTo = `"https://ntfy.example.org/ts-7f3a"`, `"smtps://nas-mailer@smtp.example.org:465"`, `"household@example.org"`
		}
		g.want(t, "notify.ntfy_url", `{"value":`+ntfy+`,"source":"env","env_var":"TAPESHELF_NTFY_URL","set":true}`)
		g.want(t, "notify.smtp_url", `{"value":`+smtp+`,"source":"ui","env_var":"TAPESHELF_SMTP_URL","set":true}`)
		g.want(t, "notify.mail_to", `{"value":`+mailTo+`,"source":"ui","env_var":"TAPESHELF_MAIL_TO","set":true}`)
		if got != version {
			t.Errorf("%s: version %d, want %d", scope, got, version)
		}
	}

	// A mail server without a user has nothing to hide, and nothing is no address.
	c.caller = withScope(access.Admin)
	c.settings("PATCH", fmt.Sprintf(`{"version":%d,"notify":{"smtp_url":"smtp://smtp.example.org","mail_to":""}}`, version))
	c.caller = withScope(access.Read)
	_, g := c.settings("GET", "")
	g.want(t, "notify.smtp_url", `{"value":"smtp://smtp.example.org","source":"ui","env_var":"TAPESHELF_SMTP_URL","set":true}`)
	g.want(t, "notify.mail_to", `{"value":"","source":"ui","env_var":"TAPESHELF_MAIL_TO","set":false}`)
}

// Extended attributes can be secret, so they go at once when they are switched off.
func TestSwitchingOffAttributes(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	c := newSettingsClient(t, st)
	c.useCatalog(st, events.New(), t.TempDir())
	c.settings("PATCH", `{"version":1,"catalog":{"keep_xattrs":true}}`)
	catalogtest.Fill(t, st, 100)
	sets := func(want int) {
		t.Helper()
		if got := storetest.Rows(t, st, "attribute_sets"); got != want {
			t.Errorf("the catalog has %d sets of attributes, want %d", got, want)
		}
	}
	sets(2)
	c.settings("PATCH", `{"version":2,"catalog":{"keep_owner":false,"keep_mime":false}}`)
	sets(2)
	c.settings("PATCH", `{"version":3,"catalog":{"keep_xattrs":false}}`)
	sets(0)
	// The others say nothing that the files on the NAS do not say to everybody.
	if files := storetest.Rows(t, st, "files JOIN contents ON contents.id = content_id WHERE owner_id IS NOT NULL AND type_id IS NOT NULL"); files != 100 {
		t.Errorf("%d files have an owner and a type, want 100", files)
	}
}

// One setting of each group, and everything else stays.
func TestChangeSettings(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	c := newSettingsClient(t, st)
	_, want := c.settings("GET", "")
	version := int64(1)
	for _, tt := range []struct{ group, field, value, envVar string }{
		{"access", "trusted_proxy", `"172.20.0.5"`, "TAPESHELF_TRUSTED_PROXY"},
		{"notify", "mail_to", `"you@example.org"`, "TAPESHELF_MAIL_TO"},
		{"numbering", "prefix", `"K"`, "TAPESHELF_TAPE_PREFIX"},
		{"catalog", "keep_mime", `false`, "TAPESHELF_KEEP_MIME"},
		{"checks", "every_months", `6`, "TAPESHELF_CHECK_EVERY_MONTHS"},
		{"scan", "at", `"off"`, "TAPESHELF_SCAN_AT"},
		{"drives", "eject_after_minutes", `30`, "TAPESHELF_EJECT_AFTER_MINUTES"},
		{"drives", "poweroff_after_minutes", `60`, "TAPESHELF_POWEROFF_AFTER_MINUTES"},
		{"writing", "buffer_mb", `1000`, "TAPESHELF_BUFFER_MB"},
		{"web", "base_url", `"https://tapes.example.org"`, "TAPESHELF_BASE_URL"},
	} {
		got, after := c.settings("PATCH", fmt.Sprintf(`{"version":%d,%q:{%q:%s}}`, version, tt.group, tt.field, tt.value))
		if version++; got != version {
			t.Errorf("after the change of %s.%s, the version is %d, want %d", tt.group, tt.field, got, version)
		}
		setting := `{"value":` + tt.value + `,"source":"ui","env_var":"` + tt.envVar + `"}`
		if tt.field == "mail_to" {
			setting = strings.TrimSuffix(setting, "}") + `,"set":true}`
		}
		want[tt.group][tt.field] = json.RawMessage(setting)
		if fmt.Sprintf("%s", after) != fmt.Sprintf("%s", want) {
			t.Errorf("after the change of %s.%s:\n%s\nwant\n%s", tt.group, tt.field, after, want)
		}
	}

	// null returns to the default. The rules are replaced as a whole.
	_, after := c.settings("PATCH", `{"version":11,"numbering":{"prefix":null},"notify":{"mail_to":"","rules":[{"event":"problem","phone":true}]}}`)
	after.want(t, "numbering.prefix", `{"value":"T","source":"default","env_var":"TAPESHELF_TAPE_PREFIX"}`)
	after.want(t, "notify.mail_to", `{"value":"","source":"ui","env_var":"TAPESHELF_MAIL_TO","set":false}`)
	if rules := string(after["notify"]["rules"]); !strings.Contains(rules, `{"event":"problem","phone":true,"email":false,"min_job_seconds":0}`) ||
		!strings.Contains(rules, `{"event":"tape_needed","phone":true,`) {
		t.Errorf("the rules are %s, want the new one and the defaults", rules)
	}

	// Without any setting, nothing changes.
	if version, _ := c.settings("PATCH", `{"version":12}`); version != 12 {
		t.Errorf("a PATCH without settings gives the version %d, want 12", version)
	}

	// A variable hides the value, and it is back when the variable is gone.
	locked := newSettingsClient(t, st, "TAPESHELF_CHECK_EVERY_MONTHS=3")
	_, during := locked.settings("GET", "")
	during.want(t, "checks.every_months", `{"value":3,"source":"env","env_var":"TAPESHELF_CHECK_EVERY_MONTHS"}`)
	_, later := newSettingsClient(t, st).settings("GET", "")
	later.want(t, "checks.every_months", `{"value":6,"source":"ui","env_var":"TAPESHELF_CHECK_EVERY_MONTHS"}`)
}

// A setting that is declared in internal/config must be in both schemas in
// openapi.yaml. The client compares the request and the answer with them. The
// limits there must be those of the checks.
func TestEverySettingIsInTheDocument(t *testing.T) {
	t.Parallel()
	c := newSettingsClient(t, storetest.New(t))
	_, current := c.settings("GET", "")
	current["access"]["trusted_proxy"] = json.RawMessage(`{"value":"172.20.0.5"}`) // proxy_only needs it
	delete(current["notify"], "extra_urls")                                        // has no place in a request
	change := groups{}
	for group, fields := range current {
		change[group] = map[string]json.RawMessage{}
		for name, content := range fields {
			var setting struct{ Value json.RawMessage }
			if json.Unmarshal(content, &setting) != nil { // the rules, which have no source
				setting.Value = content
			}
			change[group][name] = setting.Value
		}
	}
	body, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	version, after := c.settings("PATCH", `{"version":1,`+string(body[1:]))
	schema := c.spec.at(node{c.spec.doc, "#"}, "components", "schemas", "SettingsChange", "properties")
	for group, fields := range after {
		delete(fields, "extra_urls")
		documented := c.spec.at(schema, group, "properties")
		if names := slices.Sorted(maps.Keys(fields)); !slices.Equal(names, documented.keys()) {
			t.Errorf("SettingsChange has %v in %s, want %v", documented.keys(), group, names)
		}
		for name, content := range fields {
			if name != "rules" && !strings.Contains(string(content), `"source":"ui"`) {
				t.Errorf("%s.%s = %s, want the source ui", group, name, content)
			}
			limits, _ := documented.child(name).value.(map[string]any)
			low, isNumber := limits["minimum"].(json.Number)
			high, _ := limits["maximum"].(json.Number)
			if !isNumber {
				continue
			}
			least, _ := low.Int64()
			most, _ := high.Int64()
			for value, valid := range map[int64]bool{least - 1: false, least: true, most: true, most + 1: false} {
				body := fmt.Sprintf(`{"version":%d,%q:{%q:%d}}`, version, group, name, value)
				if valid {
					version, _ = c.settings("PATCH", body)
				} else if details := c.wantError(400, "bad_request", "PATCH", settingsURL, body); details["field"] != group+"."+name {
					t.Errorf("%s: details = %v", body, details)
				}
			}
		}
	}
}

func TestRefusedChangesOfSettings(t *testing.T) {
	t.Parallel()
	c := newSettingsClient(t, storetest.New(t), "TAPESHELF_NTFY_URL=https://ntfy.example.org/ts-7f3a", "TAPESHELF_TAPE_DIGITS=3")
	c.settings("PATCH", `{"version":1,"numbering":{"prefix":"K"}}`)
	before := c.call("GET", settingsURL, "").Body.String()

	// Each body also has a valid change, which must not be stored.
	for change, field := range map[string]string{
		`"numbering":{"prefix":"k"}`:                                  "numbering.prefix",
		`"numbering":{"prefix":"ABC"}`:                                "numbering.prefix",
		`"numbering":{"prefix":""}`:                                   "numbering.prefix",
		`"numbering":{"prefix":5}`:                                    "numbering.prefix",
		`"numbering":{"prefix":{"value":"A"}}`:                        "numbering.prefix",
		`"numbering":{"copy_scheme":"plus_200"}`:                      "numbering.copy_scheme",
		`"notify":{"quiet_from":"24:00"}`:                             "notify.quiet_from",
		`"notify":{"quiet_to":""}`:                                    "notify.quiet_to",
		`"notify":{"mail_to":"hunter2"}`:                              "notify.mail_to",
		`"notify":{"extra_urls":["a://hunter2"]}`:                     "notify.extra_urls",
		`"notify":{"extra_urls":null}`:                                "notify.extra_urls",
		`"notify":{"rules":[{"event":"hunter2"}]}`:                    "notify.rules",
		`"notify":{"smtp_url":"smtps://me:hunter2@smtp.example.org"}`: "notify.smtp_url",
		`"notify":{"ntfy_token":"hunter2"}`:                           "notify.ntfy_token",
		`"catalog":{"backup_dir":"backup"}`:                           "catalog.backup_dir",
		`"catalog":{"keep_mime":"yes"}`:                               "catalog.keep_mime",
		`"writing":{"buffer_mb":1.5}`:                                 "writing.buffer_mb",
		`"writing":{"spool_start":"full"}`:                            "writing.spool_start",
		`"access":{"user_header":""}`:                                 "access.user_header",
		`"access":{"proxy_only":true}`:                                "access.proxy_only", // without a proxy
		`"access":{"trusted_proxy":"0.0.0.0/0"}`:                      "access.trusted_proxy",
		`"catalog":{"digits":4}`:                                      "catalog.digits", // in the wrong group
		`"digits":4`:                                                  "digits",
		`"numbering.prefix":"A"`:                                      "numbering.prefix",
		`"notify":null`:                                               "notify",
		`"notify":{}`:                                                 "notify",
		`"notify":[]`:                                                 "notify",
		`"process":{"listen":":80"}`:                                  "process.listen",
	} {
		body := `{"version":2,"checks":{"every_months":1},` + change + `}`
		details := c.wantError(400, "bad_request", "PATCH", settingsURL, body)
		if details["field"] != field || details["problems"] != nil {
			t.Errorf("%s: details = %v, want only the field %s", change, details, field)
		}
	}
	for _, body := range []string{``, `{}`, `{"checks":{"every_months":1}}`, `{"version":null,"checks":{"every_months":1}}`,
		`{"version":"2","checks":{"every_months":1}}`} {
		if details := c.wantError(400, "bad_request", "PATCH", settingsURL, body); details["field"] != "version" {
			t.Errorf("%s: details = %v, want the field version", body, details)
		}
	}
	for _, body := range []string{`null`, `[]`, `{"version":2,`} {
		c.wantError(400, "bad_request", "PATCH", settingsURL, body)
	}
	if details := c.wantError(409, "conflict", "PATCH", settingsURL, `{"version":1,"checks":{"every_months":1}}`); details["version"] != 2.0 {
		t.Errorf("details = %v, want the version 2", details)
	}

	// The example in docs/api.md. null is a change too.
	for _, value := range []string{`"https://ntfy.sh/new"`, `"https://ntfy.example.org/ts-7f3a"`, `null`} {
		rec := c.call("PATCH", settingsURL, `{"version":2,"checks":{"every_months":1},"notify":{"ntfy_url":`+value+`}}`)
		if want := `{"error":{"code":"locked_by_env","message":"notify.ntfy_url is set by TAPESHELF_NTFY_URL and cannot be changed here.",` +
			`"details":{"env_var":"TAPESHELF_NTFY_URL","field":"notify.ntfy_url"},`; rec.Code != 409 || !strings.HasPrefix(rec.Body.String(), want) {
			t.Errorf("got %d %s, want 409 %s…", rec.Code, rec.Body, want)
		}
	}

	// All wrong settings are named. The lock decides the code.
	details := c.wantError(409, "locked_by_env", "PATCH", settingsURL,
		`{"version":2,"checks":{"every_months":0},"numbering":{"digits":4,"prefix":"A"},"notify":{"sms":"hunter2"}}`)
	got, _ := json.Marshal(details)
	if want := `{"env_var":"TAPESHELF_TAPE_DIGITS","field":"numbering.digits","problems":[` +
		`{"field":"checks.every_months","message":"checks.every_months must be a whole number from 1 to 120."},` +
		`{"field":"notify.sms","message":"notify.sms is not a setting."},` +
		`{"env_var":"TAPESHELF_TAPE_DIGITS","field":"numbering.digits","message":"numbering.digits is set by TAPESHELF_TAPE_DIGITS and cannot be changed here."}]}`; string(got) != want {
		t.Errorf("details = %s\nwant %s", got, want)
	}

	for _, scope := range []access.Scope{access.Read, access.Queue, access.Manage} {
		c.caller = withScope(scope)
		c.wantError(403, "forbidden_scope", "PATCH", settingsURL, `{"version":2,"access":{"proxy_only":false}}`)
	}
	c.caller = withScope(access.Admin) // who sees the settings as they are
	if after := c.call("GET", settingsURL, "").Body.String(); after != before {
		t.Errorf("a refused request has changed the settings:\n%s\nwant\n%s", after, before)
	}
	if strings.Contains(c.log.String(), "hunter2") {
		t.Errorf("the log has a refused value: %s", c.log)
	}
}

// No answer has a secret, wherever it comes from.
func TestSettingsContainNoSecret(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("gotify://host/hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Without the two credentials, the answer is the same.
	var answers []string
	for _, environ := range [][]string{nil, {"TAPESHELF_NTFY_TOKEN_FILE=" + file, "TAPESHELF_SMTP_PASSWORD_FILE=" + file}} {
		c := newSettingsClient(t, storetest.New(t), append(environ, "TAPESHELF_NOTIFY_URLS_FILE="+file)...)
		answers = append(answers, c.call("GET", settingsURL, "").Body.String(),
			c.call("PATCH", settingsURL, `{"version":1}`).Body.String())
		for _, value := range []string{`{"smtp_url":"smtp://me:hunter2@host"}`, `{"ntfy_url":"https://hunter2@ntfy.sh/a"}`, `{"mail_to":"hunter2"}`} {
			if body := c.call("PATCH", settingsURL, `{"version":1,"notify":`+value+`}`).Body.String(); strings.Contains(body, "hunter2") {
				t.Errorf("%s: the answer repeats the value: %s", value, body)
			}
		}
	}
	if len(slices.Compact(answers)) != 1 {
		t.Errorf("the answers say which credentials are set: %q", answers)
	}
	if strings.Contains(answers[0], "hunter2") || strings.Contains(answers[0], file) || !strings.Contains(answers[0], `["gotify://…"]`) {
		t.Errorf("the settings are %s, want only the service", answers[0])
	}
}
