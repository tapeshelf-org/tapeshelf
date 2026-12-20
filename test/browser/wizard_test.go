package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/server"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// freshInstallation is the whole program with a new data folder, and a folder of films on the NAS.
func freshInstallation(t *testing.T, source drives.Source, env ...string) (site string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	long := time.Now().AddDate(-3, 0, 0)
	for n := range 12 {
		film := filepath.Join(root, "films", fmt.Sprintf("Film %02d", n+1))
		changed := long
		if n == 0 {
			changed = time.Now().AddDate(0, -4, 0)
		}
		must(os.MkdirAll(film, 0o755))
		file := filepath.Join(film, "film.mkv")
		must(errors.Join(os.WriteFile(file, make([]byte, 2000+n), 0o644), os.Chtimes(file, changed, changed)))
	}
	return program(t, root, source, nil, env...)
}

// program is the whole program with a new data folder. maker makes the previews, if it is not
// nil.
func program(t *testing.T, root string, source drives.Source, maker preview.Maker, env ...string) (site string) {
	t.Helper()
	data := t.TempDir()
	cfg, err := config.Load(append(env, "TAPESHELF_DATA_DIR="+data, "TAPESHELF_STORAGE_DIR="+root, "TAPESHELF_STAGING_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var previews *server.Previews
	if maker != nil {
		pictures, _, err := store.OpenPreviews(t.Context(), data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pictures.Close() })
		previews = &server.Previews{Store: pictures, Check: func(context.Context) error { return nil }, New: func() preview.Maker { return maker },
			CheckEntries: func(context.Context) error { return nil }, MakeEntry: func(context.Context, *os.File) ([]byte, string, error) { return entryPicture, "", nil }}
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	st := storetest.New(t)
	go func() {
		ended <- server.Run(ctx, server.Options{
			Log: slog.New(slog.NewTextHandler(t.Output(), nil)), Config: cfg, Store: st, Listener: ln, Versions: app.Versions{Tapeshelf: "test"}, Drives: source, Previews: previews,
		})
	}()
	t.Cleanup(func() {
		stop()
		if err := <-ended; err != nil {
			t.Errorf("the server did not stop properly: %v", err)
		}
	})
	return "http://" + ln.Addr().String()
}

func at(path, selector string) string {
	return fmt.Sprintf(`location.pathname === %q && document.querySelector(%q)`, path, selector)
}

// next leaves a step of the setup with the button that leads on.
func (p *page) next(path, selector string) {
	p.t.Helper()
	p.click(`footer a[href="` + path + `"]`)
	p.waitUntil("the page "+path+" is there", at(path, selector))
}

const startTape1 = `[id="setup-first-start:post:/setup/complete:start"]`

// TestTheWholeSetup goes through the wizard of a new installation as a user does, from the
// address of tapeshelf to Overview.
func TestTheWholeSetup(t *testing.T) {
	t.Parallel()
	sim, err := simulator.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"id":"1"}`) }))
	defer ntfy.Close()
	p := open(t, freshInstallation(t, sim.Find, "TAPESHELF_NTFY_URL="+ntfy.URL+"/my-topic"))
	p.waitUntil("Overview leads to the first step", at(routes.Setup(), "#setup-drive-checks")+" && "+shows("#setup-drive-checks", "SIMULATOR"))
	p.next(routes.SetupStorage(), "#setup-storage-mounts")
	p.next(routes.SetupData(), "#setup-data-collections")
	const add = `#setup-data-collections button[hx-action$="/accept"][hx-method="post"]`
	p.waitUntil("a collection is suggested", `document.querySelector('`+add+`')`)
	p.click(add)
	p.waitUntil("it is there", `document.querySelector('#setup-data-collections button[hx-action$="/accept"][hx-method="delete"]')`)
	p.next(routes.SetupPlan(), "#setup-plan")
	p.click(`#setup-plan button[hx-action="/settings/notifications/test"]`)
	p.waitUntil("a test has got to the phone", shows("#setup-plan", "has accepted the message"))
	p.next(routes.SetupFirstTape(), "#setup-first-tape")

	// The first scan was before the collection, so it has not counted its files.
	p.waitUntil("it says what is missing", shows("#setup-first-tape", "no scan has looked into their folders yet"))
	p.click(`#setup-first-tape button[hx-action="/scan"]`)
	p.waitUntil("it asks for a blank tape", shows("#setup-first-start", "when a blank tape is in the drive")+" && "+shows("#setup-first-tape", "Films Vol. 1")+` && document.querySelector('`+startTape1+`').ariaDisabled === "true"`)
	if err := errors.Join(sim.AddTape(simulator.TapeBlank, 5, false), sim.Insert("tape-1")); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the blank tape is there", shows("#setup-first-tape", "Blank tape found")+` && !document.querySelector('`+startTape1+`').ariaDisabled`)
	p.doubleClick(startTape1)
	p.waitUntil("Overview is there", `location.pathname === "/" && `+shows("h1", "Overview"))
	if jobs := value[string](p, `fetch("/api/v1/jobs").then(r => r.json()).then(page => page.items.map(j => j.kind + " " + j.tapes).join())`); jobs != "write T001" {
		t.Errorf("the jobs are %q, want one that writes T001", jobs)
	}

	back(p)
	p.waitUntil("the page before does not offer to start again", at(routes.SetupFirstTape(), "#setup-first-tape")+
		` && !document.querySelector('`+startTape1+`') && document.querySelector('#setup-first-start a[href="/"]')`)
}

// TestSkipTheWholeSetup ends it at once, without a drive, a tape or a collection.
func TestSkipTheWholeSetup(t *testing.T) {
	t.Parallel()
	site := freshInstallation(t, nil)
	p := open(t, site+routes.SetupFirstTape())
	p.waitUntil("nothing can be started", shows("#setup-first-tape", "No drive")+` && document.querySelector('`+startTape1+`').ariaDisabled === "true"`)
	p.click(`[id="setup-first-start:post:/setup/complete"]`)
	p.waitUntil("Overview is there", `location.pathname === "/" && `+shows("h1", "Overview"))
}
