package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func photoScreens(s *site) {
	s.mux.HandleFunc("GET /collections/{id}/photos", access.Read, s.soon.Section(layout.Collections, copy.Photos))
}
