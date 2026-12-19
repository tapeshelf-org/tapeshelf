package web

import (
	"log/slog"
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/devcatalogue"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/placeholder"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// Routes returns the handler for the whole application. Every route is
// registered in this file, and has a URL builder in the package routes. The routes
// for developers exist only if dev is true.
func Routes(log *slog.Logger, versions Versions, dev bool) *http.ServeMux {
	rd := render.New(log)
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /api/v1/version", versions.serve)
	mux.HandleFunc("GET /static/{version}/{path...}", static.Serve)

	soon := placeholder.New(rd)
	mux.HandleFunc("GET /{$}", soon.Section(layout.Overview, copy.Overview))
	mux.HandleFunc("GET /collections", soon.Section(layout.Collections, copy.Collections))
	mux.HandleFunc("GET /tapes", soon.Section(layout.Tapes, copy.Tapes))
	mux.HandleFunc("GET /files", soon.Section(layout.Files, copy.Files))
	mux.HandleFunc("GET /jobs", soon.Section(layout.Jobs, copy.Jobs))
	mux.HandleFunc("GET /settings", soon.Section(layout.Settings, copy.Settings))
	mux.HandleFunc("GET /setup", soon.Setup)

	if dev {
		mux.HandleFunc("GET /dev/ui", devcatalogue.New(rd).Page)
	}
	return mux
}
