package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/migration"
)

// The real application can do everything on these pages, so they need no placeholder.
var _ migration.App = (*app.App)(nil)

func migrationScreens(s *site) {
	if a, ok := appFor[migration.App](s); ok {
		h := migration.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /migration", access.Read, h.Drive)
		s.mux.HandleFunc("POST /migration/apply", access.Admin, h.Apply)
		s.mux.HandleFunc("GET /migration/collections", access.Read, h.Tapes)
		s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, h.Move)
		s.mux.HandleFunc("POST /migration/collections/{id}/start", access.Queue, h.Start)
		s.mux.HandleFunc("POST /jobs/{id}/replace", access.Admin, h.Replace)
		s.mux.HandleFunc("POST /tapes/{id}/retire", access.Manage, h.Retire)
	}
}
