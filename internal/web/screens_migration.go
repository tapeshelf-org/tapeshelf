package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/migration"
)

func migrationScreens(s *site) {
	h := migration.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /migration", access.Read, h.Drive)
	s.mux.HandleFunc("POST /migration/apply", access.Admin, h.Apply)
	s.mux.HandleFunc("GET /migration/collections", access.Read, h.Tapes)
	s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, h.Move)
	s.mux.HandleFunc("POST /migration/collections/{id}/start", access.Queue, h.Start)
	s.mux.HandleFunc("POST /jobs/{id}/replace", access.Admin, h.Replace)
}
