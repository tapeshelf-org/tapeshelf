package browser

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// withUnassigned is the real application with the only method that the pages about
// collections wait for.
type withUnassigned struct{ *app.App }

func (withUnassigned) UnassignedFolders(context.Context) ([]app.UnassignedFolder, error) {
	return nil, nil
}

// collectionsSite has no collection and a storage folder with the folder "work", whose
// path it returns.
func collectionsSite(t *testing.T) (h http.Handler, work string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work = filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{})
	files := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	a.UseStorage(files, nil)
	collections := collection.New(st, bus, files)
	a.UseCollections(collections)
	a.UseScanner(scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Arrange: collections.Arrange, Files: files, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	}))
	return behindGate(t, web.DemoRoutes(log, web.Demo{App: withUnassigned{a}, Now: time.Now})), work
}

// TestNewCollection fills in the form with the mouse and the keyboard. What was typed
// survives a change of the kind, which shows other fields without a request, and an error.
func TestNewCollection(t *testing.T) {
	t.Parallel()
	site, work := collectionsSite(t)
	p := open(t, serve(t, site)+routes.CollectionNew())
	p.expect("/collections: status 400")
	shown := func(field string) string {
		return `document.querySelector('[name="` + field + `"]').checkVisibility()`
	}

	p.click(`[name="kind"][value="snapshot"]`)
	p.waitUntil("the fields of a snapshot", shown("snapshot.pre_command")+` && !`+shown("photos.keep_local"))
	p.click(`[name="snapshot.pre_command"]`)
	p.press("make dump")
	p.click(`[name="kind"][value="photos"]`)
	p.waitUntil("the fields of photos", shown("photos.keep_local")+` && !`+shown("snapshot.pre_command"))
	p.click(`[name="kind"][value="snapshot"]`)

	// A folder that was typed gets a line, and the field is empty for the next one.
	p.click("#collections-new-more > summary")
	p.click("#collections-new-more input.mono")
	p.press(work)
	p.click("#collections-new-more button")
	p.waitUntil("the folder has a line and the field is empty",
		`document.querySelector('[name="folder"]:checked')?.value === "`+work+`" && document.querySelector("#collections-new-more input.mono").value === ""`)

	// Enter sends the form, which has no name yet.
	p.click(`#collections-new-name`)
	p.press("\r")
	p.waitUntil("the error is next to the name",
		`document.querySelector("#collections-new-name-error")?.textContent === "Name is required." && document.activeElement.id === "collections-new-name"`)
	if got := value[string](p, `document.querySelector('[name="snapshot.pre_command"]').value`); got != "make dump" {
		t.Errorf("after the error, the command is %q", got)
	}

	p.press("Work\r")
	if err := p.tab.Settle(); err != nil { // the answer leads to another page
		t.Fatal(err)
	}
	p.waitUntil("the list has the collection",
		`location.pathname === "/collections" && document.querySelector("#collections-list-work h2")?.textContent.includes("Work")`)
}
