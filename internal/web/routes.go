package web

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/devcatalogue"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/devdrive"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/jobs"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/placeholder"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// Routes returns the handler for the user interface. Every route of it is
// registered in this file, and has a URL builder in the package routes.
//
// bus is the one on which everything publishes its changes.
//
// sim is the simulated drive of TAPESHELF_DEV=1. Without it, which is nil, the
// routes for developers do not exist.
func Routes(log *slog.Logger, a *app.App, bus *events.Bus, sim *simulator.Simulator) *Mux {
	rd := render.New(log)
	mux := newMux(rd)
	live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
	mux.failPage = func(w http.ResponseWriter, r *http.Request, err error) { live.Page(r).Fail(w, 0, err) }

	// Open, because the page that refuses a request needs them too. They are the
	// same in every installation.
	mux.HandleFunc("GET /static/{version}/{path...}", access.None, static.Serve)

	mux.HandleFunc("GET /events", access.Read, live.Events)

	soon := placeholder.New(rd, live)
	mux.HandleFunc("GET /{$}", access.Read, soon.Section(layout.Overview, copy.Overview))
	mux.HandleFunc("GET /collections", access.Read, soon.Section(layout.Collections, copy.Collections))
	mux.HandleFunc("GET /tapes", access.Read, soon.Section(layout.Tapes, copy.Tapes))
	mux.HandleFunc("GET /files", access.Read, soon.Section(layout.Files, copy.Files))

	job := jobs.New(rd, live, a, time.Now)
	mux.HandleFunc("GET /jobs", access.Read, job.Page)
	mux.HandleFunc("GET /jobs/history", access.Read, job.History)
	mux.HandleFunc("POST /jobs/{id}/pause", access.Queue, job.Pause)
	mux.HandleFunc("POST /jobs/{id}/resume", access.Queue, job.Resume)
	mux.HandleFunc("POST /jobs/{id}/cancel", access.Queue, job.Cancel)
	mux.HandleFunc("POST /jobs/{id}/run-now", access.Queue, job.RunNow)
	mux.HandleFunc("POST /jobs/{id}/move", access.Queue, job.Move)
	mux.HandleFunc("DELETE /jobs/{id}", access.Queue, job.Remove)

	mux.HandleFunc("GET /settings", access.Read, soon.Section(layout.Settings, copy.Settings))
	mux.HandleFunc("GET /setup", access.Read, soon.Setup)

	if sim != nil {
		ui := devcatalogue.New(rd, live, bus)
		mux.HandleFunc("GET /dev/ui", access.Read, ui.Page)
		mux.HandleFunc("POST /dev/ui/{id}/{verb}", access.Admin, ui.Act)
		mux.HandleFunc("DELETE /dev/ui/{id}", access.Admin, ui.Remove)
		mux.HandleFunc("PUT /dev/ui/queue", access.Admin, ui.Order)

		drive := devdrive.New(rd, live, a, sim)
		mux.HandleFunc("GET /dev/drive", access.Read, drive.Page)
		mux.HandleFunc("POST /dev/drive/tapes", access.Admin, drive.AddTape)
		mux.HandleFunc("POST /dev/drive/insert", access.Admin, drive.Insert)
		mux.HandleFunc("POST /dev/drive/take-out", access.Admin, drive.TakeOut)
		mux.HandleFunc("POST /dev/drive/eject", access.Admin, drive.Eject)
		mux.HandleFunc("POST /dev/drive/test", access.Admin, drive.Test)
		mux.HandleFunc("POST /dev/drive/fail-drive", access.Admin, drive.FailDrive)
		mux.HandleFunc("POST /dev/drive/fail-tape", access.Admin, drive.FailTape)
	}

	// After everything that registers fragments.
	for _, area := range live.Areas() {
		mux.HandleFunc("GET /"+area+"/frag/{name}", access.Read, live.ServeFragment)
	}
	return mux
}
