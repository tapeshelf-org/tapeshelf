package settings

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func open(t *testing.T, st *store.Store, environ ...string) *Service {
	t.Helper()
	cfg, err := config.Load(append(environ, "TAPESHELF_DATA_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s *Service) config.Settings {
	t.Helper()
	settings, err := s.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func rows(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	list, err := st.Read().ListSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]string{}
	for _, row := range list {
		result[row.Key] = row.Value
	}
	return result
}

func TestUpdateStoresValuesAndResetsThem(t *testing.T) {
	st := storetest.New(t)
	s := open(t, st)
	err := s.Update(t.Context(), Changes{
		"numbering.prefix":    "K",
		"numbering.digits":    4,
		"catalog.keep_xattrs": json.RawMessage(`true`),
		"catalog.backup_dir":  "/storage/b/",
		"notify.rules":        []config.NotifyRule{{Event: config.EventProblem}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A new service reads what the first one stored.
	s = open(t, st)
	got := get(t, s)
	if want := (config.Setting[string]{Value: "K", Source: config.FromUI, EnvVar: "TAPESHELF_TAPE_PREFIX"}); got.Numbering.Prefix != want {
		t.Errorf("Prefix = %+v, want %+v", got.Numbering.Prefix, want)
	}
	if got.Numbering.Digits.Value != 4 || !got.Catalog.KeepXattrs.Value || got.Catalog.BackupDir.Value != "/storage/b" {
		t.Errorf("settings = %+v, want the changes", got)
	}
	if rule := got.Notify.Rules[1]; rule != (config.NotifyRule{Event: config.EventProblem}) {
		t.Errorf("rule = %+v, want no channels for a problem", rule)
	}
	if got.Catalog.BackupKeep.Source != config.FromDefault {
		t.Errorf("BackupKeep = %+v, want the default", got.Catalog.BackupKeep)
	}

	err = s.Update(t.Context(), Changes{"numbering.prefix": nil, "numbering.digits": json.RawMessage("null")})
	if err != nil {
		t.Fatal(err)
	}
	got = get(t, s)
	if got.Numbering.Prefix.Value != "T" || got.Numbering.Prefix.Source != config.FromDefault || got.Numbering.Digits.Value != 3 {
		t.Errorf("Numbering = %+v, want the defaults", got.Numbering)
	}
	if !got.Catalog.KeepXattrs.Value {
		t.Error("resetting two settings changed a third one")
	}
}

func TestUpdateOfALockedSettingChangesNothing(t *testing.T) {
	st := storetest.New(t)
	if err := open(t, st).Update(t.Context(), Changes{"notify.ntfy_url": "https://ntfy.sh/old"}); err != nil {
		t.Fatal(err)
	}
	before := rows(t, st)

	s := open(t, st, "TAPESHELF_NTFY_URL=https://ntfy.sh/ts-7f3a")
	for _, value := range []any{"https://ntfy.sh/new", nil} {
		err := s.Update(t.Context(), Changes{"notify.ntfy_url": value, "numbering.digits": 4})
		var locked *config.LockedError
		if !errors.As(err, &locked) || *locked != (config.LockedError{Field: "notify.ntfy_url", EnvVar: "TAPESHELF_NTFY_URL"}) {
			t.Errorf("Update = %v, want a LockedError", err)
		}
		// The example in docs/api.md.
		if want := "notify.ntfy_url is set by TAPESHELF_NTFY_URL and cannot be changed here."; err == nil || err.Error() != want {
			t.Errorf("Update = %v, want %q", err, want)
		}
		if after := rows(t, st); !maps.Equal(before, after) {
			t.Errorf("the database has %v, want %v as before", after, before)
		}
	}

	// The value from the user interface is back when the variable is gone.
	if got := get(t, s).Notify.NtfyURL; got.Value != "https://ntfy.sh/ts-7f3a" || got.Source != config.FromEnv {
		t.Errorf("with the variable: %+v", got)
	}
	if got := get(t, open(t, st)).Notify.NtfyURL; got.Value != "https://ntfy.sh/old" || got.Source != config.FromUI {
		t.Errorf("without the variable: %+v", got)
	}
}

func TestUpdateReportsEveryProblemAndStoresNothing(t *testing.T) {
	st := storetest.New(t)
	err := open(t, st).Update(t.Context(), Changes{
		"numbering.prefix":  "K",
		"numbering.digits":  99,
		"numbering.unknown": 1,
		"checks.every":      nil,
		"catalog.backup":    json.RawMessage(`{`),
	})
	if err == nil {
		t.Fatal("Update = nil, want an error")
	}
	for _, name := range []string{"numbering.digits", "numbering.unknown", "checks.every", "catalog.backup"} {
		if !strings.Contains(err.Error(), name+" ") {
			t.Errorf("Update = %v, want an error that names %s", err, name)
		}
	}
	if got := rows(t, st); len(got) != 0 {
		t.Errorf("the database has %v, want nothing", got)
	}
}

// Each value is valid alone, but together they would stop the next start.
func TestUpdateRefusesValuesThatDoNotGoTogether(t *testing.T) {
	st := storetest.New(t)
	s := open(t, st)
	update := func(changes Changes) bool {
		err := s.Update(t.Context(), changes)
		if _, ok := errors.AsType[*config.InvalidError](err); err != nil && !ok {
			t.Errorf("Update(%v) = %v, want an InvalidError", changes, err)
		}
		return err == nil
	}
	if update(Changes{"access.proxy_only": true, "numbering.digits": 4}) {
		t.Error("proxy_only can be true without a proxy")
	}
	if got := rows(t, st); len(got) != 0 {
		t.Errorf("the refused change is in the database: %v", got)
	}
	if !update(Changes{"access.proxy_only": true, "access.trusted_proxy": "172.20.0.5"}) {
		t.Error("proxy_only cannot be true with a proxy")
	}
	if update(Changes{"access.trusted_proxy": nil}) {
		t.Error("the proxy can be removed while proxy_only is true")
	}
	if !update(Changes{"access.trusted_proxy": nil, "access.proxy_only": nil}) {
		t.Error("both cannot be reset")
	}
}

func TestSecretsCannotBeStoredOrReturned(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := storetest.New(t)
	s := open(t, st, "TAPESHELF_NTFY_TOKEN_FILE="+file, "TAPESHELF_SMTP_PASSWORD_FILE="+file)
	for name, value := range map[string]any{
		"notify.ntfy_url":      "https://me:hunter2@ntfy.sh/topic",
		"notify.smtp_url":      "smtps://me:hunter2@smtp.example.org:465",
		"notify.extra_urls":    []string{"gotify://host/hunter2"},
		"notify.ntfy_token":    "hunter2",
		"notify.smtp_password": "hunter2",
		"notify.mail_to":       s.cfg.Secrets.SMTPPassword,
	} {
		err := s.Update(t.Context(), Changes{name: value})
		var invalid *config.InvalidError
		if !errors.As(err, &invalid) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("Update(%s) = %v, want an InvalidError without the value", name, err)
		}
	}
	if got := rows(t, st); len(got) != 0 {
		t.Errorf("the database has %v, want nothing", got)
	}
	content, err := json.Marshal(get(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "hunter2") {
		t.Errorf("the settings contain the secret: %s", content)
	}
}

func TestInvalidStoredValue(t *testing.T) {
	st := storetest.New(t)
	err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return errors.Join(
			q.SetSetting(t.Context(), gen.SetSettingParams{Key: "numbering.digits", Value: "99"}),
			q.SetSetting(t.Context(), gen.SetSettingParams{Key: "something.else", Value: "x"}))
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), cfg, st); err == nil || !strings.Contains(err.Error(), "TAPESHELF_TAPE_DIGITS") {
		t.Errorf("Open = %v, want an error that names TAPESHELF_TAPE_DIGITS", err)
	}
	// The error says that the variable helps.
	if got := get(t, open(t, st, "TAPESHELF_TAPE_DIGITS=4")).Numbering.Digits.Value; got != 4 {
		t.Errorf("Digits = %d, want 4", got)
	}
}
