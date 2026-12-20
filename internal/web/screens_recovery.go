package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/recovery"
)

// The real application can do everything on the pages about one tape.
var (
	_ recovery.App        = (*app.App)(nil)
	_ recovery.CatalogApp = (*app.App)(nil)
)

func recoveryScreens(s *site) {
	if a, ok := appFor[recovery.App](s); ok {
		h := recovery.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /tapes/{id}/lost", access.Read, h.LostPage)
		s.mux.HandleFunc("GET /tapes/{id}/lost/files", access.Read, h.Files)
		s.mux.HandleFunc("POST /tapes/{id}/lost", access.Manage, h.Mark)
		s.mux.HandleFunc("POST /tapes/{id}/found", access.Manage, h.Find)
		s.mux.HandleFunc("POST /tapes/{id}/keep", access.Manage, h.Keep)
		s.mux.HandleFunc("GET /tapes/{id}/unreadable", access.Read, h.Unreadable)
		s.mux.HandleFunc("GET /tapes/{id}/missing", access.Read, h.Missing)
		s.mux.HandleFunc("GET /tapes/{id}/rebuild", access.Read, h.RebuildPage)
		s.mux.HandleFunc("POST /tapes/{id}/rebuild", access.Queue, h.Rebuild)
	}

	if a, ok := appFor[recovery.CatalogApp](s); ok {
		h := recovery.NewCatalog(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /recovery", access.Read, h.Page)
		s.mux.HandleFunc("POST /recovery/read-tape", access.Admin, h.ReadTape)
		s.mux.HandleFunc("POST /recovery/skip-tape", access.Admin, h.SkipTape)
		s.mux.HandleFunc("POST /recovery/start-fresh", access.Admin, h.StartFresh)
	}
}
