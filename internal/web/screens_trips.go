package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func tripScreens(s *site) {
	s.mux.HandleFunc("GET /trips", access.Read, s.soon.Section(layout.Tapes, copy.Trips))
}
