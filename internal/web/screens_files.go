package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/files"
)

func fileScreens(s *site) {
	h := files.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /files", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/files", access.Read, h.Page)
	s.mux.HandleFunc("GET /files/tape", access.Read, h.Tape)
	s.mux.HandleFunc("GET /tapes/{id}/files", access.Read, h.Tape)

	restore := files.NewRestore(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /restore", access.Read, restore.Page)
	s.mux.HandleFunc("GET /restore/plan", access.Read, restore.Plan)
	s.mux.HandleFunc("POST /jobs", access.Queue, restore.Queue)
}
