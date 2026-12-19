package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func collectionScreens(s *site) {
	s.mux.HandleFunc("GET /collections", access.Read, s.soon.Section(layout.Collections, copy.Collections))

	s.mux.HandleFunc("GET /collections/new", access.Read, s.soon.Section(layout.Collections, copy.CollectionNew))

	s.mux.HandleFunc("GET /collections/{id}/settings", access.Read, s.soon.Section(layout.Collections, copy.CollectionSettings))

	s.mux.Later("POST /collections/{id}/archive", access.Queue)

	s.mux.HandleFunc("GET /changes", access.Read, s.soon.Section(layout.Overview, copy.Changes))
}
