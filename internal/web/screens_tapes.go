package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/tapecase"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/tapecopy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/tapes"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ tapecase.App = (*app.App)(nil)

func tapeScreens(s *site) {
	if a, ok := appFor[tapes.App](s); ok {
		h := tapes.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /tapes", access.Read, h.Page)
		s.mux.HandleFunc("PATCH /tapes/{id}", access.Manage, h.Edit)
	} else {
		s.mux.HandleFunc("GET /tapes", access.Read, s.soon.Section(layout.Tapes, copy.Tapes))
	}
	s.mux.Later("PUT /inventory/blank-tapes", access.Manage)
	s.mux.Later("POST /tapes/{id}/check", access.Queue)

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
	} else {
		s.mux.HandleFunc("GET /tapes/{id}/copy", access.Read, s.soon.Section(layout.Tapes, copy.TapeCopy))
	}
	s.mux.Later("POST /tapes/{id}/copy", access.Queue)
}
