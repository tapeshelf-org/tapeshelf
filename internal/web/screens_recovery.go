package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/recovery"
)

func recoveryScreens(s *site) {
	tape := recovery.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /tapes/{id}/lost", access.Read, tape.LostPage)
	s.mux.HandleFunc("GET /tapes/{id}/lost/files", access.Read, tape.Files)
	s.mux.HandleFunc("POST /tapes/{id}/lost", access.Manage, tape.Mark)
	s.mux.HandleFunc("POST /tapes/{id}/found", access.Manage, tape.Find)
	s.mux.HandleFunc("POST /tapes/{id}/keep", access.Manage, tape.Keep)
	s.mux.HandleFunc("GET /tapes/{id}/unreadable", access.Read, tape.Unreadable)
	s.mux.HandleFunc("GET /tapes/{id}/missing", access.Read, tape.Missing)
	s.mux.HandleFunc("GET /tapes/{id}/rebuild", access.Read, tape.RebuildPage)
	s.mux.HandleFunc("POST /tapes/{id}/rebuild", access.Queue, tape.Rebuild)

	catalog := recovery.NewCatalog(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /recovery", access.Read, catalog.Page)
	s.mux.HandleFunc("POST /recovery/read-tape", access.Admin, catalog.ReadTape)
	s.mux.HandleFunc("POST /recovery/skip-tape", access.Admin, catalog.SkipTape)
	s.mux.HandleFunc("POST /recovery/start-fresh", access.Admin, catalog.StartFresh)
}
