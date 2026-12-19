package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func recoveryScreens(s *site) {
	s.mux.HandleFunc("GET /tapes/{id}/lost", access.Read, s.soon.Section(layout.Tapes, copy.TapeLost))

	s.mux.HandleFunc("GET /tapes/{id}/rebuild", access.Read, s.soon.Section(layout.Tapes, copy.TapeRebuild))

	s.mux.HandleFunc("GET /recovery", access.Read, s.soon.Recovery(copy.Recovery))
}
