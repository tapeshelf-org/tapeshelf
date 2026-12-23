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
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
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
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, m := range s.Mounts {
		s.Mounts[i].Source = "storage-server.example:/share/of the whole household/" + m.Path // so the columns are narrow
		if m.Path == "/storage/movies" && !slices.Contains(a.paths, backupsInAShare) {
			s.Mounts[i].BackupsAt = backupsInAShare
		}
	}
	storage.Advise(s.Mounts, s.Limits)
	return s, err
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
	p := openSized(t, serve(t, behindGate(t, pages))+routes.SetupStorage(), 1100, 900)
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Contains(a.paths, backupsInAShare) {
		t.Errorf("left out are %v", a.paths)
	}
}
