package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecase"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecopy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
)

// The real application can do everything on these pages, so they need no placeholder.
var (
	_ tapes.App    = (*app.App)(nil)
	_ tapecase.App = (*app.App)(nil)
	_ tapecopy.App = (*app.App)(nil)
)

func tapeScreens(s *site) {
	if a, ok := appFor[tapes.App](s); ok {
		h := tapes.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /tapes", access.Read, h.Page)
		s.mux.HandleFunc("PATCH /tapes/{id}", access.Manage, h.Edit)
		s.mux.HandleFunc("GET /tapes/{id}/give-up", access.Manage, h.AskGiveUp)
		s.mux.HandleFunc("POST /tapes/{id}/give-up", access.Manage, h.GiveUp)
		s.mux.HandleFunc("POST /tapes/{id}/retire", access.Manage, h.Retire)
	}

	// The codes on the cases lead here, so this address must never change. The details of
	// a tape in the list have an address of their own, /tapes?tape=T007.
	if a, ok := appFor[tapecase.App](s); ok {
		h := tapecase.New(s.render, a, s.now)
		s.mux.HandleFunc("GET /tapes/{id}", access.Read, h.Page)
		s.mux.HandleFunc("POST /tapes/{id}/arrive", access.Manage, h.Arrive)
	}

	if a, ok := appFor[tapecopy.App](s); ok {
		h := tapecopy.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /tapes/{id}/copy", access.Read, h.Page)
	}
}
