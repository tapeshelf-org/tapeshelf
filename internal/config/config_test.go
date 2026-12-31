package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// mustParse returns the configuration from valid variables, without looking for
// the data directory.
func mustParse(t *testing.T, environ ...string) *Config {
	t.Helper()
	c, problems := parse(environ)
	if err := errors.Join(problems...); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestProcessSettings(t *testing.T) {
	type values struct {
		listen, data, storage, staging Setting[string]
		dev, demo                      Setting[bool]
		devDrive, hosts, drive         Setting[string]
		demoTraffic, demoAddress       Setting[string]
		previews, devGeneration        Setting[int]
	}
	get := func(c *Config) values {
		return values{c.Listen, c.DataDir, c.StorageDir, c.StagingDir, c.Dev, c.Demo, c.DevDriveDir, c.Hosts, c.DriveDevice, c.DemoTrafficDir, c.DemoAddressHeader, c.PreviewWorkers, c.DevDriveGeneration}
	}

	want := values{
		Setting[string]{":8420", FromDefault, "TAPESHELF_LISTEN"},
		Setting[string]{"/data", FromDefault, "TAPESHELF_DATA_DIR"},
		Setting[string]{"/storage", FromDefault, "TAPESHELF_STORAGE_DIR"},
		Setting[string]{"/staging", FromDefault, "TAPESHELF_STAGING_DIR"},
		Setting[bool]{false, FromDefault, "TAPESHELF_DEV"},
		Setting[bool]{false, FromDefault, "TAPESHELF_DEMO"},
		Setting[string]{"/data/dev-drive", FromDefault, "TAPESHELF_DEV_DRIVE_DIR"},
		Setting[string]{"", FromDefault, "TAPESHELF_HOSTS"},
		Setting[string]{"", FromDefault, "TAPESHELF_DRIVE_DEVICE"},
		Setting[string]{"", FromDefault, "TAPESHELF_DEMO_TRAFFIC_DIR"},
		Setting[string]{"", FromDefault, "TAPESHELF_DEMO_ADDRESS_HEADER"},
		Setting[int]{2, FromDefault, "TAPESHELF_PREVIEW_WORKERS"},
		Setting[int]{5, FromDefault, "TAPESHELF_DEV_DRIVE_GENERATION"},
	}
	if got := get(mustParse(t, "PATH=/bin", "TAPESHELF_LISTEN=", "TAPESHELF_DEV= ")); got != want {
		t.Errorf("defaults = %+v\nwant %+v", got, want)
	}

	want = values{
		Setting[string]{"127.0.0.1:9000", FromEnv, "TAPESHELF_LISTEN"},
		Setting[string]{"/srv/data", FromEnv, "TAPESHELF_DATA_DIR"},
		Setting[string]{"/mnt/nas", FromEnv, "TAPESHELF_STORAGE_DIR"},
		Setting[string]{"/srv/staging", FromEnv, "TAPESHELF_STAGING_DIR"},
		Setting[bool]{true, FromEnv, "TAPESHELF_DEV"},
		Setting[bool]{true, FromEnv, "TAPESHELF_DEMO"},
		Setting[string]{"/srv/data/dev-drive", FromDefault, "TAPESHELF_DEV_DRIVE_DIR"},
		Setting[string]{"nas.example.org,tapes", FromEnv, "TAPESHELF_HOSTS"},
		Setting[string]{"/dev/sg1", FromEnv, "TAPESHELF_DRIVE_DEVICE"},
		Setting[string]{"/traffic", FromEnv, "TAPESHELF_DEMO_TRAFFIC_DIR"},
		Setting[string]{"Fly-Client-IP", FromEnv, "TAPESHELF_DEMO_ADDRESS_HEADER"},
		Setting[int]{4, FromEnv, "TAPESHELF_PREVIEW_WORKERS"},
		Setting[int]{9, FromEnv, "TAPESHELF_DEV_DRIVE_GENERATION"},
	}
	got := get(mustParse(t, "TAPESHELF_LISTEN=127.0.0.1:9000", "TAPESHELF_DATA_DIR=/srv/data/",
		"TAPESHELF_STORAGE_DIR=/mnt/nas", "TAPESHELF_STAGING_DIR=/srv/staging", "TAPESHELF_DEV=1",
		"TAPESHELF_DEMO=1", "TAPESHELF_DEMO_TRAFFIC_DIR=/traffic", "TAPESHELF_DEMO_ADDRESS_HEADER=Fly-Client-IP", "TAPESHELF_HOSTS=NAS.example.org, tapes", "TAPESHELF_DRIVE_DEVICE=/dev/sg1", "TAPESHELF_PREVIEW_WORKERS=4", "TAPESHELF_DEV_DRIVE_GENERATION=9"))
	if got != want {
		t.Errorf("from the environment = %+v\nwant %+v", got, want)
	}

	if got := mustParse(t, "TAPESHELF_DRIVE_DEVICE=auto").DriveDevice.Value; got != AnyDrive {
		t.Errorf("DriveDevice = %q, want %q", got, AnyDrive)
	}

	c := mustParse(t, "TAPESHELF_DEV_DRIVE_DIR=/tmp/drive/")
	if got, want := c.DevDriveDir, (Setting[string]{"/tmp/drive", FromEnv, "TAPESHELF_DEV_DRIVE_DIR"}); got != want {
		t.Errorf("DevDriveDir = %+v, want %+v", got, want)
	}
}

// settingCases has one entry for each field of Settings, as JSON.
var settingCases = []struct {
	name, envVar, def string
	env, fromEnv      string // text of the variable and the value that it gives
	ui                string // empty when the user interface cannot set the field
}{
	{"access.trusted_proxy", "TAPESHELF_TRUSTED_PROXY", `""`, "172.20.0.5", `"172.20.0.5"`, `"fd00::1"`},
	{"access.user_header", "TAPESHELF_USER_HEADER", `"Remote-User"`, "X-User", `"X-User"`, `"X-Name"`},
	{"access.proxy_only", "TAPESHELF_PROXY_ONLY", `true`, "true", `true`, `false`},
	{"notify.ntfy_url", "TAPESHELF_NTFY_URL", `""`, "https://ntfy.example.org/ts-7f3a", `"https://ntfy.example.org/ts-7f3a"`, `"http://nas:8080/tapes"`},
	{"notify.smtp_url", "TAPESHELF_SMTP_URL", `""`, "smtps://me@smtp.example.org:465", `"smtps://me@smtp.example.org:465"`, `"smtp://mail.lan"`},
	{"notify.mail_to", "TAPESHELF_MAIL_TO", `""`, "you@example.org", `"you@example.org"`, `"me@example.org"`},
	{"notify.extra_urls", "TAPESHELF_NOTIFY_URLS", `[]`, "pushover://shoutrrr:tok@user, gotify://host/tok", `["pushover://…","gotify://…"]`, ""},
	{"notify.quiet_from", "TAPESHELF_QUIET_FROM", `"23:00"`, "22:30", `"22:30"`, `"21:00"`},
	{"notify.quiet_to", "TAPESHELF_QUIET_TO", `"07:00"`, "8:00", `"08:00"`, `"06:15"`},
	{"notify.weekly_summary", "TAPESHELF_WEEKLY_SUMMARY", `true`, "true", `true`, `false`},
	{"numbering.prefix", "TAPESHELF_TAPE_PREFIX", `"T"`, "K", `"K"`, `"AB"`},
	{"numbering.digits", "TAPESHELF_TAPE_DIGITS", `3`, "3", `3`, `4`},
	{"numbering.copy_scheme", "TAPESHELF_COPY_SCHEME", `"plus_100"`, "plus_100", `"plus_100"`, `"next_free"`},
	{"catalog.backup_dir", "TAPESHELF_BACKUP_DIR", `"/storage/backup/tapeshelf"`, "/backup", `"/backup"`, `"/storage/b"`},
	{"catalog.backup_keep", "TAPESHELF_BACKUP_KEEP", `30`, "7", `7`, `14`},
	{"catalog.keep_owner", "TAPESHELF_KEEP_OWNER", `true`, "0", `false`, `false`},
	{"catalog.keep_mime", "TAPESHELF_KEEP_MIME", `true`, "false", `false`, `false`},
	{"catalog.keep_xattrs", "TAPESHELF_KEEP_XATTRS", `false`, "1", `true`, `true`},
	{"checks.every_months", "TAPESHELF_CHECK_EVERY_MONTHS", `12`, "6", `6`, `24`},
	{"scan.at", "TAPESHELF_SCAN_AT", `"03:00"`, "5:30", `"05:30"`, `"off"`},
	{"drives.eject_after_minutes", "TAPESHELF_EJECT_AFTER_MINUTES", `0`, "30", `30`, `1440`},
	{"drives.poweroff_after_minutes", "TAPESHELF_POWEROFF_AFTER_MINUTES", `0`, "60", `60`, `1440`},
	{"writing.buffer_mb", "TAPESHELF_BUFFER_MB", `2000`, "1000", `1000`, `4000`},
	{"writing.stage_below_mb_s", "TAPESHELF_STAGE_BELOW_MB_S", `-1`, "0", `0`, `100`},
	{"writing.staging_gb", "TAPESHELF_STAGING_GB", `100`, "250", `250`, `20000`},
	{"writing.stage_always", "TAPESHELF_STAGE_ALWAYS", `[]`, "/storage/tv/, /storage/movies,/storage/tv", `["/storage/movies","/storage/tv"]`, `["/storage/a, b"]`},
	{"writing.sync_every_gb", "TAPESHELF_SYNC_EVERY_GB", `10`, "20", `20`, `30`},
	{"writing.spool_start", "TAPESHELF_SPOOL_START", `"in_time"`, "complete", `"complete"`, `"in_time"`},
	{"web.base_url", "TAPESHELF_BASE_URL", `""`, "https://Tapes.example.org/", `"https://tapes.example.org"`, `"http://192.168.1.5:8420"`},
}

// flatten returns the JSON form of each Setting by its path in s, such as
// "numbering.digits".
func flatten(t *testing.T, s Settings) map[string]string {
	t.Helper()
	content, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if version := `{"version":0,`; !strings.HasPrefix(string(content), version) {
		t.Fatalf("the settings are %s, want the version first", content)
	} else {
		content = []byte("{" + string(content[len(version):]))
	}
	var groups map[string]map[string]json.RawMessage
	if err := json.Unmarshal(content, &groups); err != nil {
		t.Fatal(err)
	}
	flat := map[string]string{}
	for group, fields := range groups {
		for name, value := range fields {
			flat[group+"."+name] = string(value)
		}
	}
	return flat
}

func settingJSON(value string, source Source, envVar string) string {
	return `{"value":` + value + `,"source":"` + string(source) + `","env_var":"` + envVar + `"}`
}

func TestPrecedenceOfEverySetting(t *testing.T) {
	for _, tt := range settingCases {
		t.Run(tt.name, func(t *testing.T) {
			unset, set := mustParse(t), mustParse(t, tt.envVar+"="+tt.env)
			if tt.name == "access.proxy_only" {
				const proxy = "TAPESHELF_TRUSTED_PROXY=172.20.0.5" // must be there if this is set
				unset, set = mustParse(t, proxy), mustParse(t, proxy, tt.envVar+"="+tt.env)
			}
			get := func(c *Config, stored map[string]string) string {
				t.Helper()
				s, err := c.WithUI(stored)
				if err != nil {
					t.Fatal(err)
				}
				return flatten(t, s)[tt.name]
			}
			check := func(what, got, want string) {
				t.Helper()
				if got != want {
					t.Errorf("%s: %s\nwant %s", what, got, want)
				}
			}
			setting := func(value string, source Source) string {
				json := settingJSON(value, source, tt.envVar)
				// An address says also whether there is one.
				if slices.Contains([]string{"notify.ntfy_url", "notify.smtp_url", "notify.mail_to"}, tt.name) {
					json = strings.TrimSuffix(json, "}") + `,"set":` + strconv.FormatBool(value != `""`) + "}"
				}
				return json
			}
			byDefault := setting(tt.def, FromDefault)
			byEnv := setting(tt.fromEnv, FromEnv)
			check("nothing set", get(unset, nil), byDefault)
			check("environment", get(set, nil), byEnv)

			if tt.ui == "" {
				var invalid *InvalidError
				if _, err := unset.CheckUI(tt.name, []byte(`["generic://host"]`)); !errors.As(err, &invalid) || invalid.Field != tt.name {
					t.Errorf("CheckUI = %v, want an InvalidError", err)
				}
				planted := map[string]string{tt.name: `["generic://host"]`}
				check("planted in the catalog", get(unset, planted), byDefault)
			} else {
				value, err := unset.CheckUI(tt.name, []byte(tt.ui))
				if err != nil {
					t.Fatal(err)
				}
				stored := map[string]string{tt.name: value}
				check("user interface", get(unset, stored), setting(tt.ui, FromUI))
				check("both", get(set, stored), byEnv)
			}

			_, err := set.CheckUI(tt.name, []byte(tt.def))
			var locked *LockedError
			if !errors.As(err, &locked) || *locked != (LockedError{tt.name, tt.envVar}) {
				t.Errorf("CheckUI with %s set = %v, want a LockedError", tt.envVar, err)
			}
			if err := set.CheckReset(tt.name); !errors.As(err, &locked) {
				t.Errorf("CheckReset with %s set = %v, want a LockedError", tt.envVar, err)
			}
		})
	}
}

// A field that is in the Settings struct but not declared in fields.go, or that
// has no case above, fails here.
func TestEverySettingIsDeclared(t *testing.T) {
	var fields, declared, tested []string
	for name := range flatten(t, mustParse(t).settings) {
		fields = append(fields, name)
	}
	for _, f := range mustParse(t).settingsFields() {
		declared = append(declared, f.name)
	}
	for _, tt := range settingCases {
		tested = append(tested, tt.name)
	}
	tested = append(tested, "notify.rules") // has its own test
	for _, names := range [][]string{fields, declared, tested} {
		slices.Sort(names)
	}
	if !slices.Equal(fields, declared) {
		t.Errorf("the struct has   %v\nfields.go has %v", fields, declared)
	}
	if !slices.Equal(fields, tested) {
		t.Errorf("the struct has   %v\nsettingCases has %v", fields, tested)
	}

	names := Variables()
	slices.Sort(names)
	if unique := slices.Compact(slices.Clone(names)); len(unique) != len(names) {
		t.Errorf("a variable is declared twice: %v", names)
	}
	for _, name := range names {
		if !strings.HasPrefix(name, prefix) {
			t.Errorf("%s does not start with %s", name, prefix)
		}
	}
}

// Defaults do not pass through the checks at run time.
func TestDefaultsAreValid(t *testing.T) {
	c := mustParse(t)
	for name, setting := range flatten(t, c.settings) {
		var s struct{ Value json.RawMessage }
		if name == "notify.rules" {
			s.Value = json.RawMessage(setting)
		} else if err := json.Unmarshal([]byte(setting), &s); err != nil {
			t.Fatal(err)
		}
		if name == "notify.extra_urls" {
			continue
		}
		if stored, err := c.CheckUI(name, s.Value); err != nil || stored != string(s.Value) {
			t.Errorf("CheckUI(%s, %s) = %s, %v", name, s.Value, stored, err)
		}
	}
}

// Settings with which the owner would believe to be protected, or would be locked
// out.
func TestAccessSettingsMustGoTogether(t *testing.T) {
	for _, tt := range []struct {
		environ []string
		stored  map[string]string
		field   string // of the error
	}{
		{},
		{environ: []string{"TAPESHELF_PROXY_ONLY=false"}},
		{environ: []string{"TAPESHELF_TRUSTED_PROXY=172.20.0.5", "TAPESHELF_PROXY_ONLY=true"}},
		{environ: []string{"TAPESHELF_PROXY_ONLY=true"}, stored: map[string]string{"access.trusted_proxy": `"172.20.0.5"`}},
		{environ: []string{"TAPESHELF_TRUSTED_PROXY=172.20.0.5"}, stored: map[string]string{"access.proxy_only": `true`}},
		{environ: []string{"TAPESHELF_PROXY_ONLY=true"}, field: "access.proxy_only"},
		{stored: map[string]string{"access.proxy_only": `true`}, field: "access.proxy_only"},
		{environ: []string{"TAPESHELF_PROXY_ONLY=true"}, stored: map[string]string{"access.trusted_proxy": `""`}, field: "access.proxy_only"},
		{environ: []string{"TAPESHELF_TRUSTED_PROXY=0.0.0.0/0"}, field: "access.trusted_proxy"},
		{environ: []string{"TAPESHELF_TRUSTED_PROXY=::/0"}, field: "access.trusted_proxy"},
		{environ: []string{"TAPESHELF_TRUSTED_PROXY=::ffff:0.0.0.0/96"}, field: "access.trusted_proxy"},
	} {
		_, err := mustParse(t, tt.environ...).WithUI(tt.stored)
		if tt.field == "" {
			if err != nil {
				t.Errorf("%v and %v: %v", tt.environ, tt.stored, err)
			}
			continue
		}
		if invalid, ok := errors.AsType[*InvalidError](err); !ok || invalid.Field != tt.field || !strings.Contains(err.Error(), "TAPESHELF_TRUSTED_PROXY") {
			t.Errorf("%v and %v: %v, want an InvalidError for %s that names TAPESHELF_TRUSTED_PROXY", tt.environ, tt.stored, err, tt.field)
		}
	}
}

// docs/product.md asks for the address of the proxy alone. A network still works, as it
// did, from the environment and from the user interface; the start and Settings › Access
// warn about it.
func TestAProxyNetworkIsAcceptedButNamed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		proxy   string
		network bool
	}{
		{"", false},
		{"172.20.0.5", false},
		{"172.20.0.5/32", false},
		{"::ffff:172.20.0.5", false},
		{"::ffff:172.20.0.5/128", false},
		{"fd00::1", false},
		{"fd00::1/128", false},
		{"172.20.0.4/31", true},
		{"172.20.0.0/24", true},
		{"172.20.0.7/16", true},
		{"::ffff:172.20.0.0/120", true},
		{"fd00::/64", true},
	} {
		fromEnv, err := mustParse(t, "TAPESHELF_TRUSTED_PROXY="+tt.proxy).WithUI(nil)
		if err != nil {
			t.Errorf("%s from the environment: %v", tt.proxy, err)
			continue
		}
		stored, err := mustParse(t).WithUI(map[string]string{"access.trusted_proxy": `"` + tt.proxy + `"`})
		if err != nil {
			t.Errorf("%s from the user interface: %v", tt.proxy, err)
			continue
		}
		for _, s := range []Settings{fromEnv, stored} {
			if got := s.Access.TrustsNetwork(); got != tt.network {
				t.Errorf("%s from %s: TrustsNetwork() = %t, want %t", tt.proxy, s.Access.TrustedProxy.Source, got, tt.network)
			}
		}
	}
}

func TestBackupDirFollowsTheStorageDir(t *testing.T) {
	c := mustParse(t, "TAPESHELF_STORAGE_DIR=/mnt/nas")
	want := Setting[string]{"/mnt/nas/backup/tapeshelf", FromDefault, "TAPESHELF_BACKUP_DIR"}
	if got := c.settings.Catalog.BackupDir; got != want {
		t.Errorf("BackupDir = %+v, want %+v", got, want)
	}
}

func TestNotifyRules(t *testing.T) {
	c := mustParse(t)
	stored, err := c.CheckUI("notify.rules", []byte(`[{"event":"job_finished","email":true,"min_job_seconds":60}]`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.WithUI(map[string]string{"notify.rules": stored})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(defaultRules)
	want[2] = NotifyRule{Event: EventJobFinished, Email: true, MinJobSeconds: 60}
	if !slices.Equal(s.Notify.Rules, want) {
		t.Errorf("rules = %+v\nwant %+v", s.Notify.Rules, want)
	}

	for _, invalid := range []string{
		`{}`, `null`, `[1]`, `[{"event":"unknown"}]`, `[{"event":"problem","sms":true}]`,
		`[{"event":"problem"},{"event":"problem"}]`, `[{"event":"job_finished","min_job_seconds":-1}]`,
	} {
		if _, err := c.CheckUI("notify.rules", []byte(invalid)); err == nil {
			t.Errorf("CheckUI accepts the rules %s", invalid)
		}
	}
}

// A caller that changes what it got must not change the configuration.
func TestSettingsShareNoMemory(t *testing.T) {
	c := mustParse(t, "TAPESHELF_NOTIFY_URLS=gotify://host/tok")
	first, _ := c.WithUI(nil)
	first.Notify.Rules[0].Phone = false
	first.Notify.ExtraURLs.Value[0] = "changed"
	if second, _ := c.WithUI(nil); !second.Notify.Rules[0].Phone || second.Notify.ExtraURLs.Value[0] == "changed" {
		t.Error("the second result has the changes made to the first one")
	}
}

// Malformed values all contain "hunter2", which must never show up in an error.
func TestMalformedValuesNameTheVariableAndHideTheValue(t *testing.T) {
	tests := []struct{ envVar, value string }{
		{"TAPESHELF_LISTEN", "hunter2"},
		{"TAPESHELF_LISTEN", "hunter2:http"},
		{"TAPESHELF_LISTEN", "hunter2:99999"},
		{"TAPESHELF_HOSTS", "http://hunter2"},
		{"TAPESHELF_HOSTS", "nas,hunter2:8420"},
		{"TAPESHELF_HOSTS", "nas,,hunter2"},
		{"TAPESHELF_HOSTS", "*.hunter2"},
		{"TAPESHELF_DATA_DIR", "./hunter2"},
		{"TAPESHELF_STORAGE_DIR", "hunter2"},
		{"TAPESHELF_STAGING_DIR", "hunter2"},
		{"TAPESHELF_DRIVE_DEVICE", "hunter2"},
		{"TAPESHELF_PREVIEW_WORKERS", "0"},
		{"TAPESHELF_DRIVE_DEVICE", "auto,hunter2"},
		{"TAPESHELF_DEV", "hunter2"},
		{"TAPESHELF_DEMO", "hunter2"},
		{"TAPESHELF_DEMO_TRAFFIC_DIR", "hunter2"},
		{"TAPESHELF_DEMO_ADDRESS_HEADER", "hunter2: x"},
		{"TAPESHELF_DEV_DRIVE_DIR", "hunter2"},
		{"TAPESHELF_DEV_DRIVE_GENERATION", "4"},
		{"TAPESHELF_TRUSTED_PROXY", "hunter2"},
		{"TAPESHELF_TRUSTED_PROXY", "172.20.0.0/hunter2"},
		{"TAPESHELF_USER_HEADER", "hunter2: x"},
		{"TAPESHELF_PROXY_ONLY", "hunter2"},
		{"TAPESHELF_NTFY_URL", "ntfy.sh/hunter2"},
		{"TAPESHELF_NTFY_URL", "https://hunter2"},
		{"TAPESHELF_NTFY_URL", "https://:hunter2@ntfy.sh/topic"},
		{"TAPESHELF_NTFY_URL", "https://ntfy.sh/topic?auth=hunter2"},
		{"TAPESHELF_NTFY_URL", "https://ntfy.sh/topic#hunter2"},
		{"TAPESHELF_NTFY_URL", "https://me:hunter2/x@ntfy.sh/topic"}, // url.Parse quotes the password as a port
		{"TAPESHELF_SMTP_URL", "smtp.example.org:hunter2"},
		{"TAPESHELF_SMTP_URL", "smtps://me:hunter2@smtp.example.org:465"},
		{"TAPESHELF_SMTP_URL", "smtps://me:hunter2/x@smtp.example.org:465"},
		{"TAPESHELF_SMTP_URL", "smtps://me:hunter2%zz@smtp.example.org:465"},
		{"TAPESHELF_SMTP_URL", "smtps://smtp.example.org/?password=hunter2"},
		{"TAPESHELF_MAIL_TO", "hunter2"},
		{"TAPESHELF_MAIL_TO", "Me <hunter2@example.org>"},
		{"TAPESHELF_MAIL_TO", "a@example.org, hunter2@example.org"},
		{"TAPESHELF_NOTIFY_URLS", "hunter2"},
		{"TAPESHELF_NOTIFY_URLS", "gotify://host/tok, hunter2"},
		{"TAPESHELF_NOTIFY_URLS", "telegram://hunter2:x/y@telegram"},
		{"TAPESHELF_NOTIFY_URLS_FILE", "gotify://host/hunter2"},
		{"TAPESHELF_NOTIFY_URLS_FILE", "/nowhere/hunter2"},
		{"TAPESHELF_NTFY_TOKEN_FILE", "tk_hunter2"},
		{"TAPESHELF_NTFY_TOKEN_FILE", "/nowhere/hunter2"},
		{"TAPESHELF_SMTP_PASSWORD_FILE", "hunter2"},
		{"TAPESHELF_QUIET_FROM", "hunter2"},
		{"TAPESHELF_QUIET_TO", "24:00"},
		{"TAPESHELF_WEEKLY_SUMMARY", "hunter2"},
		{"TAPESHELF_TAPE_PREFIX", "hunter2"},
		{"TAPESHELF_TAPE_PREFIX", "ABC"},
		{"TAPESHELF_TAPE_DIGITS", "hunter2"},
		{"TAPESHELF_TAPE_DIGITS", "2"},
		{"TAPESHELF_TAPE_DIGITS", "5"},
		{"TAPESHELF_COPY_SCHEME", "hunter2"},
		{"TAPESHELF_BACKUP_DIR", "hunter2"},
		{"TAPESHELF_BACKUP_KEEP", "0"},
		{"TAPESHELF_KEEP_OWNER", "hunter2"},
		{"TAPESHELF_KEEP_MIME", "hunter2"},
		{"TAPESHELF_KEEP_XATTRS", "hunter2"},
		{"TAPESHELF_CHECK_EVERY_MONTHS", "0"},
		{"TAPESHELF_SCAN_AT", "hunter2"},
		{"TAPESHELF_SCAN_AT", "Off"},
		{"TAPESHELF_EJECT_AFTER_MINUTES", "4"},
		{"TAPESHELF_EJECT_AFTER_MINUTES", "1441"},
		{"TAPESHELF_EJECT_AFTER_MINUTES", "off"},
		{"TAPESHELF_POWEROFF_AFTER_MINUTES", "9"},
		{"TAPESHELF_POWEROFF_AFTER_MINUTES", "1441"},
		{"TAPESHELF_BUFFER_MB", "2GB"},
		{"TAPESHELF_BUFFER_MB", "63"},
		{"TAPESHELF_STAGE_BELOW_MB_S", "-2"},
		{"TAPESHELF_STAGING_GB", "0"},
		{"TAPESHELF_STAGING_GB", "20001"},
		{"TAPESHELF_STAGE_ALWAYS", "hunter2"},
		{"TAPESHELF_STAGE_ALWAYS", "/storage/movies,,/storage/hunter2"},
		{"TAPESHELF_SYNC_EVERY_GB", "0"},
		{"TAPESHELF_SPOOL_START", "hunter2"},
		{"TAPESHELF_BASE_URL", "hunter2"},
		{"TAPESHELF_BASE_URL", "ftp://hunter2"},
		{"TAPESHELF_BASE_URL", "https://me:hunter2@nas"},
		{"TAPESHELF_BASE_URL", "https://nas/hunter2"},
		{"TAPESHELF_BASE_URL", "https://nas?hunter2"},
		{"TAPESHELF_BASE_URL", "https://nas:hunter2"},
		{"TAPESHELF_BASE_URL", "https://hunter2,nas"},
		{"TAPESHELF_BASE_URL", "https://"},
		{"TAPESHELF_AGENT_SERVER", "hunter2"},
		{"TAPESHELF_AGENT_SERVER", "ftp://hunter2"},
		{"TAPESHELF_AGENT_SERVER", "https://me:hunter2@nas"},
		{"TAPESHELF_AGENT_SERVER", "https://nas?hunter2"},
		// The main program has no use for it, and the computer is likely the wrong one.
		{"TAPESHELF_AGENT_SERVER", "https://nas/hunter2"},
		{"TAPESHELF_AGENT_TOKEN_FILE", "/nowhere/hunter2"},
		{"TAPESHELF_AGENT_SPOOL_DIR", "hunter2"},
		{"TAPESHELF_AGENT_POWEROFF_DIR", "hunter2"},
		{"TAPESHELF_AGENT_SPOOL_GB", "0"},
		{"TAPESHELF_AGENT_SPOOL_GB", "200GB"},
		{"TAPESHELF_HUNTER", "hunter2"},
	}
	untested := Variables()
	for _, tt := range tests {
		t.Run(tt.envVar+"="+tt.value, func(t *testing.T) {
			environ := []string{tt.envVar + "=" + tt.value}
			if tt.envVar != "TAPESHELF_DATA_DIR" {
				environ = append(environ, "TAPESHELF_DATA_DIR="+t.TempDir())
			}
			_, err := Load(environ)
			if err == nil {
				t.Fatal("Load = nil, want an error")
			}
			if strings.Count(err.Error(), "\n") != 1 || !strings.Contains(err.Error(), "\n"+tt.envVar+" ") {
				t.Errorf("Load = %v\nwant one problem, with %s", err, tt.envVar)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error contains the value: %v", err)
			}
		})
		untested = slices.DeleteFunc(untested, func(name string) bool { return name == tt.envVar })
	}
	if len(untested) > 0 {
		t.Errorf("no malformed value for %v", untested)
	}
}

func TestInvalidUIValuesHideTheValue(t *testing.T) {
	c := mustParse(t)
	for name, value := range map[string]string{
		"notify.smtp_url":   `"smtps://me:hunter2@smtp.example.org"`,
		"notify.ntfy_url":   `"https://me:hunter2@ntfy.sh/topic"`,
		"notify.extra_urls": `["gotify://host/hunter2"]`,
		"numbering.digits":  `"hunter2"`,
		"numbering.prefix":  `{"hunter2":1}`,
		"access.proxy_only": `"hunter2"`,
		"notify.rules":      `[{"event":"hunter2"}]`,
		"no.such.setting":   `"hunter2"`,
	} {
		_, err := c.CheckUI(name, []byte(value))
		var invalid *InvalidError
		if !errors.As(err, &invalid) || invalid.Field != name {
			t.Errorf("CheckUI(%s) = %v, want an InvalidError", name, err)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error contains the value: %v", err)
		}
	}
}

func TestLoadReportsAllProblemsAtOnce(t *testing.T) {
	_, err := Load([]string{
		"TAPESHELF_DATA_DIR=" + filepath.Join(t.TempDir(), "missing"),
		"TAPESHELF_DEV=maybe",
		"TAPESHELF_NTFY_TOKEN=hunter2",
		"TAPESHELF_NTFYURL=",
		"tapeshelf_listen=ignored",
	})
	if err == nil {
		t.Fatal("Load = nil, want an error")
	}
	lines := strings.Split(err.Error(), "\n")
	want := []string{
		"the configuration has problems:",
		"TAPESHELF_DEV must be true or false",
		"TAPESHELF_NTFYURL is not a variable",
		"TAPESHELF_NTFY_TOKEN is not a variable that tapeshelf knows; put the secret into a file and name the file in TAPESHELF_NTFY_TOKEN_FILE",
		"TAPESHELF_DATA_DIR must be an existing directory",
	}
	if len(lines) != len(want) {
		t.Fatalf("Load = %v\nwant %d lines", err, len(want))
	}
	for i := range want {
		if !strings.HasPrefix(lines[i], want[i]) {
			t.Errorf("line %d = %q, want %q", i+1, lines[i], want[i])
		}
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error contains a value: %v", err)
	}
}

func secretFileWith(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSecretsAreReadFromFiles(t *testing.T) {
	c := mustParse(t,
		"TAPESHELF_NTFY_TOKEN_FILE="+secretFileWith(t, " tk_hunter2\n"),
		"TAPESHELF_SMTP_PASSWORD_FILE="+secretFileWith(t, "correct horse\r\n"),
		"TAPESHELF_NOTIFY_URLS_FILE="+secretFileWith(t, "gotify://host/tok\npushover://shoutrrr:tok@user\n"))
	if got := c.Secrets.NtfyToken.Reveal(); got != "tk_hunter2" {
		t.Errorf("NtfyToken = %q", got)
	}
	if got := c.Secrets.SMTPPassword.Reveal(); got != "correct horse" {
		t.Errorf("SMTPPassword = %q", got)
	}
	want := Setting[[]string]{[]string{"gotify://…", "pushover://…"}, FromEnv, "TAPESHELF_NOTIFY_URLS_FILE"}
	if got := c.settings.Notify.ExtraURLs; !reflect.DeepEqual(got, want) {
		t.Errorf("ExtraURLs = %+v, want %+v", got, want)
	}

	for _, content := range []string{"", " \n", "two\nlines"} {
		if _, problems := parse([]string{"TAPESHELF_NTFY_TOKEN_FILE=" + secretFileWith(t, content)}); len(problems) != 1 {
			t.Errorf("a file with %q gives the problems %v, want one", content, problems)
		}
	}
	both := []string{"TAPESHELF_NOTIFY_URLS=gotify://host/a", "TAPESHELF_NOTIFY_URLS_FILE=" + secretFileWith(t, "gotify://host/b")}
	if _, problems := parse(both); len(problems) != 1 {
		t.Errorf("both variables for the URLs give the problems %v, want one", problems)
	}
}

// TestSecretOfAnotherUser is the token of a drive agent that somebody has stored without sudo.
func TestSecretOfAnotherUser(t *testing.T) {
	for uid, want := range map[int]string{0: "has to belong to root", 1000: "the user with the number 1000"} {
		if got := ownerOfSecret(uid); !strings.Contains(got, want) {
			t.Errorf("for the user %d: %q, want %q in it", uid, got, want)
		}
	}
	path := secretFileWith(t, "ts_hunter2")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if file, err := os.Open(path); err == nil {
		_ = file.Close()
		t.Skip("this user may read every file")
	}
	_, err := LoadAgent([]string{"TAPESHELF_AGENT_SERVER=https://tapes.example.org", "TAPESHELF_AGENT_TOKEN_FILE=" + path})
	if err == nil || !strings.Contains(err.Error(), "permission denied. "+ownerOfSecret(os.Geteuid())) || strings.Contains(err.Error(), path) {
		t.Errorf("a token that cannot be read gives %v", err)
	}
}

// TestSecretsBelongToRoot reads every command of the documents that stores a secret. The container of the
// drive agent has no right to read the files of others, so the shell that writes the file has to run as
// root. The tier "image" does what the documents say.
func TestSecretsBelongToRoot(t *testing.T) {
	stores := regexp.MustCompile(`mkdir .*\bsecrets\b|> ?secrets/`)
	found := map[string]int{}
	for _, pattern := range []string{"docs/*.md", "docs/user/*.md", "compose*.yml"} {
		files, err := filepath.Glob(filepath.Join("..", "..", pattern))
		if err != nil || files == nil {
			t.Fatalf("%s: no files, %v", pattern, err)
		}
		for _, file := range files {
			content, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for line := range strings.Lines(string(content)) {
				if !stores.MatchString(line) {
					continue
				}
				found[filepath.Base(file)]++
				if !strings.HasPrefix(strings.TrimLeft(line, "# "), "sudo ") {
					t.Errorf("%s stores a secret without sudo: %s", file, line)
				}
			}
		}
	}
	if found["install.md"] != 4 || found["compose.agent.yml"] != 2 {
		t.Errorf("found these commands: %v", found)
	}
}

func TestServiceURLs(t *testing.T) {
	list := "telegram://tok@telegram?chats=@a,@b, gotify://host/tok,\n\ngeneric+https://ha.lan/hook\n"
	urls, services, err := serviceURLs(list)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"telegram://tok@telegram?chats=@a,@b", "gotify://host/tok", "generic+https://ha.lan/hook"}; !slices.Equal(urls, want) {
		t.Errorf("urls = %q\nwant %q", urls, want)
	}
	if want := []string{"telegram://…", "gotify://…", "generic+https://…"}; !slices.Equal(services, want) {
		t.Errorf("services = %q\nwant %q", services, want)
	}
}

// docs/install.md has the list of all variables, and every one of them is there once.
// compose.yml has those that somebody may want to set in the container. Nothing else in
// the documents and the mockups names a variable that does not exist.
func TestVariablesMatchTheDocuments(t *testing.T) {
	root := filepath.Join("..", "..")
	read := func(path ...string) string {
		content, err := os.ReadFile(filepath.Join(append([]string{root}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	names := func(pattern, text string) (all []string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
			all = append(all, m[1])
		}
		slices.Sort(all)
		return all
	}
	known := slices.Sorted(slices.Values(Variables()))

	install := read("docs", "install.md")
	if listed := names("(?m)^\\| `(TAPESHELF_[A-Z0-9_]+)` \\|", install); !slices.Equal(listed, known) {
		t.Errorf("the table of docs/install.md lists\n%v\nand tapeshelf knows\n%v", listed, known)
	}
	// These two are for other programs: the zone of all times, and certificates.
	for _, name := range []string{"TZ", "SSL_CERT_DIR"} {
		if !strings.Contains(install, "\n| `"+name+"` |") {
			t.Errorf("the table of docs/install.md does not list %s", name)
		}
	}

	notForCompose := map[string]string{
		"TAPESHELF_LISTEN":      "the left side of ports is the one to change",
		"TAPESHELF_DATA_DIR":    "the left side of the volume is the one to change",
		"TAPESHELF_STORAGE_DIR": "the same",
		"TAPESHELF_STAGING_DIR": "the same",
		"TAPESHELF_NOTIFY_URLS": "TAPESHELF_NOTIFY_URLS_FILE is there, because the URLs have tokens in them",
		"TAPESHELF_DEV":         "for developers", "TAPESHELF_DEV_DRIVE_DIR": "for developers", "TAPESHELF_DEV_DRIVE_GENERATION": "for developers",
		"TAPESHELF_DEMO": "nobody installs the sample data", "TAPESHELF_DEMO_TRAFFIC_DIR": "for the public demo", "TAPESHELF_DEMO_ADDRESS_HEADER": "for the public demo",
		// compose.agent.yml has these.
		"TAPESHELF_AGENT_SERVER": "for the agent", "TAPESHELF_AGENT_TOKEN_FILE": "for the agent", "TAPESHELF_AGENT_SPOOL_DIR": "for the agent", "TAPESHELF_AGENT_SPOOL_GB": "for the agent",
		"TAPESHELF_AGENT_POWEROFF_DIR": "for the agent",
	}
	compose := read("compose.yml")
	var want []string
	for _, name := range known {
		if notForCompose[name] == "" {
			want = append(want, name)
		}
	}
	if shown := names("(?m)^ +(?:# )?(TAPESHELF_[A-Z0-9_]+): ", compose); !slices.Equal(shown, want) {
		t.Errorf("compose.yml has\n%v\nand should have\n%v", shown, want)
	}

	files := map[string]string{"compose.yml": compose, "docs/install.md": install, "README.md": read("README.md")}
	for _, pattern := range []string{"design/screens/*.html", "docs/*.md"} {
		paths, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil || len(paths) == 0 {
			t.Fatalf("no files %s: %v", pattern, err)
		}
		for _, path := range paths {
			name, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatal(err)
			}
			files[name] = read(name)
		}
	}
	// The program does not read these; docs/release-checklist.md runs the tests with them.
	forTests := []string{"TAPESHELF_TEST_IMAGE", "TAPESHELF_HW_FILL"}
	for file, text := range files {
		for _, name := range names("(TAPESHELF_[A-Z0-9_]*[A-Z0-9])", text) {
			// A document may speak of TAPESHELF_DEV… or of the variables TAPESHELF_*.
			if !slices.Contains(known, name) && !slices.Contains(forTests, name) {
				t.Errorf("%s names %s, which does not exist", file, name)
			}
		}
	}
}

// Whoever takes the # away from a line of compose.yml gets a value that works.
func TestComposeValues(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, m := range regexp.MustCompile(`(?m)^ +# (TAPESHELF_[A-Z0-9_]+: .*)$`).FindAllStringSubmatch(string(content), -1) {
		lines = append(lines, m[1])
	}
	var values map[string]string
	if err := yaml.Unmarshal([]byte(strings.Join(lines, "\n")), &values); err != nil || len(values) < 20 {
		t.Fatalf("%d variables, %v", len(values), err)
	}
	environ := []string{"TAPESHELF_DATA_DIR=" + t.TempDir()}
	for name, value := range values {
		if strings.HasSuffix(name, "_FILE") {
			if !strings.HasPrefix(value, "/run/secrets/") {
				t.Errorf("%s is %s, which is no Docker secret", name, value)
			}
			value = secretFileWith(t, "gotify://host/token")
		}
		environ = append(environ, name+"="+value)
	}
	if _, err := Load(environ); err != nil {
		t.Error(err)
	}
}

func TestTheAgent(t *testing.T) {
	t.Parallel()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("ts_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// No data directory, and the drives of the computer by default.
	c, err := LoadAgent([]string{"TAPESHELF_AGENT_SERVER=https://nas.example.org/tapes/", "TAPESHELF_AGENT_TOKEN_FILE=" + token})
	if err != nil {
		t.Fatal(err)
	}
	type values struct {
		server, dir, device, off Setting[string]
		size                     Setting[int]
	}
	want := values{
		Setting[string]{"https://nas.example.org/tapes", FromEnv, "TAPESHELF_AGENT_SERVER"},
		Setting[string]{"/spool", FromDefault, "TAPESHELF_AGENT_SPOOL_DIR"},
		Setting[string]{AnyDrive, FromDefault, "TAPESHELF_DRIVE_DEVICE"},
		Setting[string]{"", FromDefault, "TAPESHELF_AGENT_POWEROFF_DIR"}, // never by itself
		Setting[int]{200, FromDefault, "TAPESHELF_AGENT_SPOOL_GB"},
	}
	if got := (values{c.Agent.Server, c.Agent.SpoolDir, c.DriveDevice, c.Agent.PowerOffDir, c.Agent.SpoolGB}); got != want {
		t.Errorf("LoadAgent = %+v\nwant %+v", got, want)
	}
	if got := c.Secrets.AgentToken.Reveal(); got != "ts_secret" {
		t.Errorf("token = %q", got)
	}

	c, err = LoadAgent([]string{"TAPESHELF_AGENT_SERVER=http://192.168.1.5:8420", "TAPESHELF_AGENT_TOKEN_FILE=" + token,
		"TAPESHELF_AGENT_SPOOL_DIR=/mnt/fast/", "TAPESHELF_AGENT_SPOOL_GB=1500", "TAPESHELF_DRIVE_DEVICE=/dev/sg3", "TAPESHELF_AGENT_POWEROFF_DIR=/poweroff"})
	if err != nil {
		t.Fatal(err)
	}
	want = values{
		Setting[string]{"http://192.168.1.5:8420", FromEnv, "TAPESHELF_AGENT_SERVER"},
		Setting[string]{"/mnt/fast", FromEnv, "TAPESHELF_AGENT_SPOOL_DIR"},
		Setting[string]{"/dev/sg3", FromEnv, "TAPESHELF_DRIVE_DEVICE"},
		Setting[string]{"/poweroff", FromEnv, "TAPESHELF_AGENT_POWEROFF_DIR"},
		Setting[int]{1500, FromEnv, "TAPESHELF_AGENT_SPOOL_GB"},
	}
	if got := (values{c.Agent.Server, c.Agent.SpoolDir, c.DriveDevice, c.Agent.PowerOffDir, c.Agent.SpoolGB}); got != want {
		t.Errorf("LoadAgent = %+v\nwant %+v", got, want)
	}

	_, err = LoadAgent(nil)
	if err == nil || !strings.Contains(err.Error(), "TAPESHELF_AGENT_SERVER must") || !strings.Contains(err.Error(), "TAPESHELF_AGENT_TOKEN_FILE must") {
		t.Errorf("LoadAgent without the two = %v", err)
	}
}

// TestForReaders: on ntfy.sh the topic works as a password, so somebody who may not change the
// settings sees where messages go, and not more.
func TestForReaders(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		ntfy, smtp, mailTo string
		want               [3]string
	}{
		{"https://ntfy.example.org/ts-7f3a", "smtps://me%40example.org@smtp.example.org:465", "you@example.org",
			[3]string{"https://ntfy.example.org/…", "smtps://…@smtp.example.org:465", "…@example.org"}},
		{"http://ntfy.lan:8080/tapes/", "smtp://smtp.example.org", "tapes+home@mail.example.org",
			[3]string{"http://ntfy.lan:8080/…", "smtp://smtp.example.org", "…@mail.example.org"}},
		{"", "", "", [3]string{}},
	} {
		c := mustParse(t, "TAPESHELF_NTFY_URL="+tt.ntfy, "TAPESHELF_SMTP_URL="+tt.smtp, "TAPESHELF_MAIL_TO="+tt.mailTo, "TAPESHELF_QUIET_TO=06:30")
		whole := c.settings
		shown := whole.ForReaders()
		n := shown.Notify
		if got := [3]string{n.NtfyURL.Value, n.SMTPURL.Value, n.MailTo.Value}; got != tt.want {
			t.Errorf("%s: shown are %q, want %q", tt.ntfy, got, tt.want)
		}
		if whole.Notify.NtfyURL.Value != tt.ntfy || n.QuietTo.Value != "06:30" || n.NtfyURL.Source != whole.Notify.NtfyURL.Source || n.MailTo.EnvVar != "TAPESHELF_MAIL_TO" {
			t.Errorf("%s: the settings are %+v, and in part %+v", tt.ntfy, whole.Notify, n)
		}
		encoded, err := json.Marshal(n.NtfyURL)
		set := `,"set":` + strconv.FormatBool(tt.ntfy != "") + "}"
		if err != nil || !strings.HasSuffix(string(encoded), set) {
			t.Errorf("%s: the JSON is %s, want %s at the end", tt.ntfy, encoded, set)
		}
	}
}
