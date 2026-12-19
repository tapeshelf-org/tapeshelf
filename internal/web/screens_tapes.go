package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/tapecase"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ tapecase.App = (*app.App)(nil)

func tapeScreens(s *site) {
	s.mux.HandleFunc("GET /tapes", access.Read, s.soon.Section(layout.Tapes, copy.Tapes))

	// The codes on the cases lead here, so this address must never change. When the
	// Tapes screen shows one tape here, a case still needs what this page does.
	if a, ok := appFor[tapecase.App](s); ok {
		h := tapecase.New(s.render, a, s.now)
		s.mux.HandleFunc("GET /tapes/{id}", access.Read, h.Page)
		s.mux.HandleFunc("POST /tapes/{id}/arrive", access.Manage, h.Arrive)
	}

	s.mux.HandleFunc("GET /tapes/{id}/copy", access.Read, s.soon.Section(layout.Tapes, copy.TapeCopy))

	s.mux.Later("POST /tapes/{id}/check", access.Queue)
}
