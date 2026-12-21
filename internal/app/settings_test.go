package app

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// A backup in the data folder is lost together with the catalog, and the staging folder has only
// what tapeshelf deletes. Other changes do not look at the folder.
func TestABackupFolderApart(t *testing.T) {
	root := t.TempDir()
	data, staging, nas := filepath.Join(root, "data"), filepath.Join(root, "staging"), filepath.Join(root, "storage", "backup")
	for _, dir := range []string{data, staging, nas} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(data, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	st := storetest.New(t)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + data, "TAPESHELF_STAGING_DIR=" + staging, "TAPESHELF_STORAGE_DIR=" + filepath.Join(root, "storage")})
	if err != nil {
		t.Fatal(err)
	}
	service, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a := New(slog.New(slog.DiscardHandler), st, nil, nil, Versions{})
	a.UseSettings(service)
	a.UseStorage(storage.New(storage.Config{Root: cfg.StorageDir.Value, Data: data, Staging: staging}), service.Get)

	change := func(name string, value any) error {
		t.Helper()
		before, err := a.Settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.ChangeSettings(t.Context(), before.Version, map[string]json.RawMessage{name: encoded})
		return err
	}
	message := ""
	for _, tt := range []struct {
		name, folder string
		refused      bool
	}{
		{"on the NAS", nas, false},
		{"elsewhere", filepath.Join(root, "elsewhere"), false},
		{"the data folder", data, true},
		{"in the data folder", filepath.Join(data, "backup"), true},
		{"in the data folder through a link", filepath.Join(root, "link", "backup"), true},
		{"in the staging folder", filepath.Join(staging, "backup"), true},
		{"around both", root, true},
	} {
		before, _ := a.Settings(t.Context())
		err := change(backupDir, tt.folder)
		after, _ := a.Settings(t.Context())
		if !tt.refused {
			if err != nil || after.Catalog.BackupDir.Value != tt.folder {
				t.Errorf("%s: %v, and the folder is %s", tt.name, err, after.Catalog.BackupDir.Value)
			}
			continue
		}
		f, ok := errors.AsType[*fault.Error](err)
		if !ok || f.Code != fault.BadRequest || f.Details["field"] != backupDir || after.Version != before.Version {
			t.Errorf("%s: %v, and the version is %d, want a refusal of %s", tt.name, err, after.Version, backupDir)
			continue
		}
		// The answer names the folders of tapeshelf, but does not repeat what was typed.
		if !strings.Contains(f.Message, "the data folder "+data) || !strings.Contains(f.Message, "the staging folder "+staging) || message != "" && f.Message != message {
			t.Errorf("%s: %q", tt.name, f.Message)
		}
		message = f.Message
	}

	// Back to the default, in the storage folder.
	if err := change(backupDir, nil); err != nil {
		t.Errorf("the default: %v", err)
	}
	// Only a change of the folder is checked. A link can change after the folder was stored.
	err = st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: backupDir, Value: `"` + filepath.Join(root, "link", "backup") + `"`})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := change("catalog.backup_keep", 10); err != nil {
		t.Errorf("another setting: %v", err)
	}
}
