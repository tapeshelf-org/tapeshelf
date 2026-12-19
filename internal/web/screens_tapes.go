package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func tapeScreens(s *site) {
	s.mux.HandleFunc("GET /tapes", access.Read, s.soon.Section(layout.Tapes, copy.Tapes))

	s.mux.HandleFunc("GET /tapes/{id}", access.Read, s.soon.Section(layout.Tapes, copy.Tapes))

	s.mux.HandleFunc("GET /tapes/{id}/copy", access.Read, s.soon.Section(layout.Tapes, copy.TapeCopy))
}
