package browser

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestTheJobOnCollections looks at the card of a collection while a real job writes its tape.
// The list does not come with the progress, but the job inside the card does, so its
// percentage moves.
func TestTheJobOnCollections(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1_000_000})
	must(err)
	drive.SlowWrites(1000)
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 40_000_000})
	must(err)
	must(drive.Insert(blank))

	n := newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil })
	folders := []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}
	_, err = n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, folders)
	must(err)
	must(os.WriteFile(filepath.Join(n.root, "work", "film.mkv"), make([]byte, 20_000_000), 0o600))
	n.write()

	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.Collections())
	const card = "#collections-list-films"
	p.waitUntil("the scan has found the film", shows(card, "20 MB · ")+` && !document.querySelector("#collections-scan .meter")`)
	_, err = n.app.ArchiveCollection(access.With(t.Context(), accesstest.Owner), "films", true)
	must(err)
	n.work()
	percent := `Number(document.querySelector("` + card + `")?.textContent.match(/Writing now · (\d+)%/)?.[1] ?? -1)`
	p.waitUntil("the card says how far the job is", percent+" > 0")
	first := value[int](p, percent)
	p.waitUntil("the percentage moves", percent+" > "+format.Count(first))
	drive.SlowWrites(1)
	p.waitUntil("the job has ended", `!document.querySelector("`+card+`").textContent.includes("Writing now")`+" && "+shows(card, "T001"))
}
