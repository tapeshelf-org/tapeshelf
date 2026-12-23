package browser

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// sharedBackups is the sample data with the folder for the backups in the share of the films,
// until somebody leaves it out.
type sharedBackups struct {
	*fixture.App

	mu    sync.Mutex
	paths []string
}

const backupsInAShare = "/storage/movies/tapeshelf"

func (a *sharedBackups) Storage(ctx context.Context) (app.Storage, error) {
	s, err := a.App.Storage(ctx)
	for i, m := range s.Mounts {
		s.Mounts[i].Source = "storage-server.example:/share/of the whole household/" + m.Path // so the columns are narrow
	}
	s.Backups, _ = a.BackupPlaces(ctx)
	return s, err
}

func (a *sharedBackups) BackupPlaces(context.Context) ([]app.BackupPlace, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if slices.Contains(a.paths, backupsInAShare) {
		return nil, nil
	}
	return []app.BackupPlace{{Folder: backupsInAShare, Another: true}}, nil
}

func (a *sharedBackups) SetExclusions(ctx context.Context, change app.ExclusionsChange) (*app.Exclusions, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.paths = change.Paths
	return a.App.Exclusions(ctx)
}

// TestStorageStep reads the table with long sources in a window of 1100 px, where no word of the access breaks, and
// leaves out the folder for the backups that a share shows once more.
func TestStorageStep(t *testing.T) {
	t.Parallel()
	a := &sharedBackups{App: fixture.Open(fixture.FreshInstall)}
	pages := web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()})
	server := serve(t, behindGate(t, pages))
	p := openSized(t, server+routes.SetupStorage(), 1100, 900)
	const lines = `[...document.querySelectorAll("#setup-storage-mounts tbody td:nth-child(4)")].map(e => {
		const r = document.createRange(); r.selectNodeContents(e);
		return Math.round(r.getBoundingClientRect().height / parseFloat(getComputedStyle(e).lineHeight)); }).join(" ")`
	if got := value[string](p, lines); got != "1 1 1 1 1 1 1" {
		t.Errorf("the access of the mounts has %s lines, want one each", got)
	}

	const button = `#setup-storage-notes [aria-label="Leave out, ` + backupsInAShare + `"]`
	p.waitUntil("the page says where the backups are", `document.querySelector("#setup-storage-notes").textContent.includes("`+backupsInAShare+` has the backups of the catalog")`)
	p.click(button)
	p.waitUntil("the advice is gone", `!document.querySelector("#setup-storage-notes").textContent.includes("has the backups")`)
	a.leftOut(t)

	// Settings has the same button, inside the form. What somebody types there stays, and is not saved.
	p = openSized(t, server+routes.SettingsCatalog(), 1100, 900)
	p.waitUntil("Settings says where the backups are", `document.querySelector("#settings-backup-on-tape").textContent.includes("`+backupsInAShare+` has the backups of the catalog")`)
	p.click(`#settings-catalog [name="catalog.backup_dir"]`)
	p.run(`document.querySelector('#settings-catalog [name="catalog.backup_dir"]').select()`)
	p.press("/storage/elsewhere")
	p.click(`#settings-backup-on-tape [aria-label="Leave out, ` + backupsInAShare + `"]`)
	p.waitUntil("the note is gone", `!document.querySelector("#settings-backup-on-tape").textContent.includes("has the backups")`)
	if got := value[string](p, `document.querySelector('#settings-catalog [name="catalog.backup_dir"]').value`); got != "/storage/elsewhere" {
		t.Errorf("the folder in the form is %q now", got)
	}
	a.leftOut(t)
}

// leftOut wants the folder to be left out, and takes it off the list again.
func (a *sharedBackups) leftOut(t *testing.T) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Contains(a.paths, backupsInAShare) {
		t.Errorf("left out are %v", a.paths)
	}
	a.paths = nil
}
