package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/photos"
)

func photoScreens(s *site) {
	// Nothing makes previews yet, so only the sample data has some.
	if a, ok := appFor[photos.App](s); ok {
		h := photos.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/photos", access.Read, h.Page)
		s.mux.HandleFunc("GET /collections/{id}/photos/months", access.Read, h.Months)
		s.mux.HandleFunc("GET /collections/{id}/photos/files", access.Read, h.Files)
		s.mux.HandleFunc("GET /previews/{id}", access.Read, h.Preview)
	} else {
		s.mux.HandleFunc("GET /collections/{id}/photos", access.Read, s.soon.Section(layout.Collections, copy.Photos))
	}

	s.mux.Later("DELETE /collections/{id}/previews", access.Manage)
	s.mux.Later("POST /collections/{id}/previews/load", access.Queue)
}
