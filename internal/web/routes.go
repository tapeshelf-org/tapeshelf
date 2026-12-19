package web

import (
	"log/slog"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/devcatalogue"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/devdrive"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/placeholder"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// Routes returns the handler for the user interface. Every route of it is
// registered in this file, and has a URL builder in the package routes.
//
// sim is the simulated drive of TAPESHELF_DEV=1. Without it, which is nil, the
// routes for developers do not exist.
func Routes(log *slog.Logger, a *app.App, sim *simulator.Simulator) *Mux {
	rd := render.New(log)
	mux := newMux()

	mux.HandleFunc("GET /static/{version}/{path...}", static.Serve)

	soon := placeholder.New(rd)
	mux.HandleFunc("GET /{$}", soon.Section(layout.Overview, copy.Overview))
	mux.HandleFunc("GET /collections", soon.Section(layout.Collections, copy.Collections))
	mux.HandleFunc("GET /tapes", soon.Section(layout.Tapes, copy.Tapes))
	mux.HandleFunc("GET /files", soon.Section(layout.Files, copy.Files))
	mux.HandleFunc("GET /jobs", soon.Section(layout.Jobs, copy.Jobs))
	mux.HandleFunc("GET /settings", soon.Section(layout.Settings, copy.Settings))
	mux.HandleFunc("GET /setup", soon.Setup)

	if sim != nil {
		mux.HandleFunc("GET /dev/ui", devcatalogue.New(rd).Page)

		drive := devdrive.New(rd, a, sim)
		mux.HandleFunc("GET /dev/drive", drive.Page)
		mux.HandleFunc("POST /dev/drive/tapes", drive.AddTape)
		mux.HandleFunc("POST /dev/drive/insert", drive.Insert)
		mux.HandleFunc("POST /dev/drive/take-out", drive.TakeOut)
		mux.HandleFunc("POST /dev/drive/eject", drive.Eject)
		mux.HandleFunc("POST /dev/drive/fail-drive", drive.FailDrive)
		mux.HandleFunc("POST /dev/drive/fail-tape", drive.FailTape)
	}
	return mux
}
