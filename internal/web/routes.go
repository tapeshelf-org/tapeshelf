package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/web/devcatalogue"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/devdrive"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/files"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/itemchoice"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/labels"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/migration"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/overview"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/photos"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/recovery"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/snapshots"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/summaries"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecase"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecopy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/trips"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/static"
)

// App is what all pages need together. app.App has it, and the sample data of demo mode.
type App interface {
	sse.App
	StillAllowed(ctx context.Context) error
	// Ready decides which routes work before the setup has ended.
	Ready(ctx context.Context, pattern string) error

	collections.ChooserApp
	collections.ScanApp
	collections.LeftOutApp
	collections.SettingsApp
	collections.App
	collections.ChangesApp
	itemchoice.App
	files.RestoreApp
	jobs.App
	labels.App
	migration.App
	overview.App
	photos.App
	recovery.App
	recovery.CatalogApp
	elsewhere.KnocksApp
	settings.DrivesApp
	settings.BufferApp
	settings.NotifyApp
	settings.AccessApp
	settings.CatalogApp
	settings.SaveApp
	setup.App
	setup.DriveApp
	setup.StorageApp
	setup.DataApp
	setup.FirstTapeApp
	setup.RecoveryApp
	snapshots.App
	summaries.App
	tapes.App
	tapecase.App
	tapecopy.App
	trips.App
}

// site is a user interface while its routes are registered: the one of app.App, or a
// scenario of demo mode. Every file screens_<area>.go adds its pages to it.
type site struct {
	app    App
	now    func() time.Time
	mux    *Mux
	render render.Renderer
	live   *sse.Live
	// chooser is the dialog that several pages have.
	chooser *collections.Chooser
}

// screens are the functions that register the pages.
var screens = []func(*site){
	chooserScreens, setupScreens, overviewScreens, collectionScreens, tapeScreens, jobScreens, fileScreens, photoScreens, summaryScreens, snapshotScreens,
	tripScreens, labelScreens, settingsScreens, recoveryScreens, migrationScreens,
}

// Routes returns the handler for the user interface. Every route has a URL builder in
// the package routes.
//
// bus is the one on which everything publishes its changes.
//
// sim is the simulated drive of TAPESHELF_DEV=1. Without it, which is nil, the
// routes for developers do not exist.
func Routes(log *slog.Logger, a *app.App, bus *events.Bus, sim *simulator.Simulator) *Mux {
	s := newSite(log, a, bus, time.Now, false)
	if sim != nil {
		s.catalogue(bus, nil)

		drive := devdrive.New(s.render, s.live, a, sim)
		s.mux.HandleFunc("GET /dev/drive", access.Read, drive.Page)
		s.mux.HandleFunc("POST /dev/drive/drives", access.Admin, drive.AddDrive)
		s.mux.HandleFunc("POST /dev/drive/tapes", access.Admin, drive.AddTape)
		s.mux.HandleFunc("POST /dev/drive/insert", access.Admin, drive.Insert)
		s.mux.HandleFunc("POST /dev/drive/take-out", access.Admin, drive.TakeOut)
		s.mux.HandleFunc("POST /dev/drive/eject", access.Admin, drive.Eject)
		s.mux.HandleFunc("POST /dev/drive/test", access.Admin, drive.Test)
		s.mux.HandleFunc("POST /dev/drive/fail-drive", access.Admin, drive.FailDrive)
		s.mux.HandleFunc("POST /dev/drive/fail-tape", access.Admin, drive.FailTape)
	}
	return s.mux
}

// Demo holds what demo mode has in place of the real application.
type Demo struct {
	App App
	Now func() time.Time
	// Still says that nothing ever changes, so the pages have no event stream; see sse.Live.Still.
	// It does not go with Catalogue, whose samples change.
	Still bool
	// Catalogue adds /dev/ui, and /dev/screens with these mockups.
	Catalogue bool
	Screens   []devcatalogue.ScreenSection
}

// DemoRoutes returns the same pages as Routes, with sample data. Only the package
// demo calls it.
func DemoRoutes(log *slog.Logger, d Demo) *Mux {
	bus := events.New()
	s := newSite(log, d.App, bus, d.Now, d.Still)
	if d.Catalogue {
		s.catalogue(bus, d.Screens)
	}
	return s.mux
}

// newSite registers the pages. still says that nothing changes; see sse.Live.Still.
func newSite(log *slog.Logger, a App, bus *events.Bus, now func() time.Time, still bool) *site {
	rd := render.New(log)
	live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
	s := &site{app: a, now: now, mux: newMux(rd), render: rd, live: live}
	s.mux.ready = a.Ready
	s.mux.failPage = func(w http.ResponseWriter, r *http.Request, err error) { live.Page(r).Fail(w, 0, err) }

	// Open, because the page that refuses a request needs them too. They are the
	// same in every installation.
	s.mux.HandleFunc("GET /static/{version}/{path...}", access.None, static.Serve)

	if still {
		live.Still()
	} else {
		s.mux.HandleFunc("GET /events", access.Read, live.Events)
	}
	s.mux.HandleFunc("GET /frag/{name}", access.Read, live.ServeFragment)
	for _, add := range screens {
		add(s)
	}
	return s
}

// catalogue adds the routes of /dev/ui, and /dev/screens if there are screens: only demo
// mode has the pages of the mockups.
func (s *site) catalogue(bus *events.Bus, screens []devcatalogue.ScreenSection) {
	ui := devcatalogue.New(s.render, s.live, bus)
	s.mux.HandleFunc("GET /dev/ui", access.Read, ui.Page)
	s.mux.HandleFunc("POST /dev/ui/{id}/{verb}", access.Admin, ui.Act)
	s.mux.HandleFunc("DELETE /dev/ui/{id}", access.Admin, ui.Remove)
	s.mux.HandleFunc("PUT /dev/ui/queue", access.Admin, ui.Order)
	s.mux.HandleFunc("GET /dev/ui/dialog", access.Read, ui.Dialog)
	s.mux.HandleFunc("GET /dev/ui/folders", access.Read, ui.Folders)
	s.mux.HandleFunc("GET /dev/ui/chosen", access.Read, ui.Chosen)
	if screens != nil {
		s.mux.HandleFunc("GET /dev/screens", access.Read, ui.ScreenList(screens))
	}
}
