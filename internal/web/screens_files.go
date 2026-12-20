package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/files"
)

// The real application can do everything on these pages, so they need no placeholder.
var _ files.RestoreApp = (*app.App)(nil)

func fileScreens(s *site) {
	a, ok := appFor[files.RestoreApp](s)
	if !ok {
		return
	}
	h := files.New(s.render, s.live, a, s.now)
	s.mux.HandleFunc("GET /files", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/files", access.Read, h.Page)
	s.mux.HandleFunc("GET /files/tape", access.Read, h.Tape)
	s.mux.HandleFunc("GET /tapes/{id}/files", access.Read, h.Tape)

	restore := files.NewRestore(s.render, s.live, a, s.now)
	s.mux.HandleFunc("GET /restore", access.Read, restore.Page)
	s.mux.HandleFunc("GET /restore/plan", access.Read, restore.Plan)
	s.mux.HandleFunc("POST /jobs", access.Queue, restore.Queue)
}
