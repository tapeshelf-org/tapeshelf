package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func labelScreens(s *site) {
	s.mux.HandleFunc("GET /labels", access.Read, s.soon.Section(layout.Tapes, copy.Labels))
}
