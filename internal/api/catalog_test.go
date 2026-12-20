package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

const catalogURL, backupURL, backupsURL = "/api/v1/catalog", "/api/v1/catalog/backup", "/api/v1/catalog/backups/"

// useCatalog gives the API backups in a folder. The caller runs them.
func (c *client) useCatalog(st *store.Store, bus *events.Bus, folder string) *backup.Backups {
	c.t.Helper()
	dir := c.t.TempDir()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + dir, "TAPESHELF_BACKUP_DIR=" + folder, "TAPESHELF_BACKUP_KEEP=7"})
	if err != nil {
		c.t.Fatal(err)
	}
	backups, err := backup.Open(c.t.Context(), backup.Config{
		Log: slog.New(slog.DiscardHandler), Store: st, Bus: bus, DataDir: dir,
		Settings: func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) },
	})
	if err != nil {
		c.t.Fatal(err)
	}
	c.api.app.UseCatalog(catalog.New(st), backups)
	return backups
}

func (c *client) catalog(method, url string, status int) CatalogStatus {
	c.t.Helper()
	rec := c.call(method, url, "")
	var s CatalogStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || rec.Code != status {
		c.t.Fatalf("%s %s = %d %s, want %d", method, url, rec.Code, rec.Body, status)
	}
	return s
}

func TestCatalogBackup(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		folder := t.TempDir()
		catalogtest.Fill(t, w.store, 500)
		backups := w.useCatalog(w.store, w.bus, folder)
		size, err := w.store.Size(t.Context())
		w.must(err)
		next, err := json.Marshal(time.Now().UTC().Truncate(time.Second).Add(5 * time.Minute))
		w.must(err)
		rec := w.call("GET", catalogURL, "")
		want := fmt.Sprintf(`{"size_bytes":%d,"collections":1,"items":%d,"files":500,"gone_files":0,"backup":{"dir":%q,"keep":7,"running":false,`+
			`"next_at":%s,"last_at":null,"failed_at":null,"problem":"","on_data_disk":true,"files":[]},"previews":null,"preview_progress":null}`,
			size, w.catalog("GET", catalogURL, 200).Items, folder, next)
		if rec.Code != 200 || rec.Body.String() != want {
			t.Errorf("GET = %d %s\nwant %s", rec.Code, rec.Body, want)
		}

		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); backups.Run(ctx) }()
		defer func() { stop(); <-done }()
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		w.catalog("POST", backupURL, 202)
		var sent CatalogStatus
		w.must(json.Unmarshal([]byte(stream.until("catalog.backed_up").data), &sent))
		got := w.catalog("GET", catalogURL, 200)
		if b := got.Backup; b.Running || b.LastAt == nil || b.Problem != "" || len(b.Files) != 1 || b.Files[0].SizeBytes == 0 || !b.Files[0].MadeAt.Equal(*b.LastAt) {
			t.Fatalf("after the backup: %+v", b)
		}
		if len(sent.Backup.Files) != 1 || sent.Backup.Files[0] != got.Backup.Files[0] || sent.Backup.Running {
			t.Errorf("the event has %+v", sent)
		}

		// The same file, whole and in parts. No other file comes out, however the name is written.
		one := got.Backup.Files[0]
		stored, err := os.ReadFile(filepath.Join(folder, one.Name))
		w.must(err)
		file := w.call("GET", backupsURL+one.Name, "")
		if file.Code != 200 || !bytes.Equal(file.Body.Bytes(), stored) {
			t.Errorf("the download is %d with %d bytes, want %d bytes", file.Code, file.Body.Len(), len(stored))
		}
		for name, want := range map[string]string{
			"Content-Type": "application/zstd", "Content-Length": fmt.Sprint(one.SizeBytes), "Cache-Control": "no-store",
			"X-Content-Type-Options": "nosniff", "Content-Disposition": "attachment; filename=" + one.Name,
		} {
			if got := file.Header().Get(name); got != want {
				t.Errorf("%s is %q, want %q", name, got, want)
			}
		}
		if part := w.call("GET", backupsURL+one.Name, "", "Range", "bytes=100-", "If-Range", file.Header().Get("ETag")); part.Code != 206 || !bytes.Equal(part.Body.Bytes(), stored[100:]) {
			t.Errorf("the rest is %d with %d bytes", part.Code, part.Body.Len())
		}
		w.must(os.WriteFile(filepath.Join(folder, "private.txt"), []byte("private"), 0o600))
		w.must(os.WriteFile(filepath.Join(filepath.Dir(folder), one.Name), []byte("private"), 0o600))
		for _, name := range []string{"private.txt", "..%2F" + one.Name, "%2e%2e%2f" + one.Name, ".%2F" + one.Name, "%2Fetc%2Fpasswd", one.Name + "%00", "..", "."} {
			r := httptest.NewRequest("GET", backupsURL+name, nil)
			rec := httptest.NewRecorder()
			accesstest.As(accesstest.Owner, w.api).ServeHTTP(rec, r)
			if rec.Code == 200 {
				t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
			}
		}
	})
}

func TestCatalogBackupThatFails(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		backups := w.useCatalog(w.store, w.bus, filepath.Join(t.TempDir(), "missing"))
		// It begins only with Run, so the answer does not depend on how fast it is.
		if s := w.catalog("POST", backupURL, 202); !s.Backup.Running || s.Backup.Files != nil {
			t.Errorf("POST answers %+v", s.Backup)
		}
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); backups.Run(ctx) }()
		time.Sleep(time.Second)
		jobtest.Settle()
		stop()
		<-done
		s := w.catalog("GET", catalogURL, 200)
		if s.Backup.Running || s.Backup.FailedAt == nil || !strings.Contains(s.Backup.Problem, "does not exist") {
			t.Errorf("without the folder: %+v", s.Backup)
		}
		w.caller = withScope(access.Manage)
		w.wantError(403, "forbidden_scope", "POST", backupURL, "")
	})
}

func TestPreviewsInTheCatalogStatus(t *testing.T) {
	t.Parallel()
	for want, status := range map[string]app.CatalogStatus{
		`null null`: {},
		`[] {"state":"idle","files":0,"done":0,"waits_for_job":null}`: {Previews: []preview.Usage{}, PreviewProgress: &preview.Status{State: preview.Idle}},
		`[{"collection":"photos","size_bytes":7,"summary_pictures_bytes":9}] {"state":"making","files":100,"done":31,"waits_for_job":57}`: {
			Previews: []preview.Usage{{Collection: "photos", Bytes: 7, EntryBytes: 9}}, PreviewProgress: &preview.Status{State: preview.Making, Files: 100, Done: 31, WaitsForJob: 57},
		},
	} {
		s := toCatalogStatus(status)
		usage, err := json.Marshal(s.Previews)
		progress, err2 := json.Marshal(s.PreviewProgress)
		if got := string(usage) + " " + string(progress); got != want || err != nil || err2 != nil {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
