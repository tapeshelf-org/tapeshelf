package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecase"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapecopy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
)

func tapeScreens(s *site) {
	list := tapes.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /tapes", access.Read, list.Page)
	s.mux.HandleFunc("PATCH /tapes/{id}", access.Manage, list.Edit)
	s.mux.HandleFunc("GET /tapes/{id}/give-up", access.Manage, list.AskGiveUp)
	s.mux.HandleFunc("POST /tapes/{id}/give-up", access.Manage, list.GiveUp)
	s.mux.HandleFunc("POST /tapes/{id}/retire", access.Manage, list.Retire)

	// The codes on the cases lead here, so this address must never change. The details of
	// a tape in the list have an address of their own, /tapes?tape=T007.
	onCase := tapecase.New(s.render, s.app, s.now)
	s.mux.HandleFunc("GET /tapes/{id}", access.Read, onCase.Page)
	s.mux.HandleFunc("POST /tapes/{id}/arrive", access.Manage, onCase.Arrive)

	copies := tapecopy.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /tapes/{id}/copy", access.Read, copies.Page)
}
