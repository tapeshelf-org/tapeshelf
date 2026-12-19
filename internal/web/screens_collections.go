package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
)

func collectionScreens(s *site) {
	if a, ok := appFor[collections.App](s); ok {
		h := collections.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections", access.Read, h.Page)
		s.mux.HandleFunc("POST /collections/{id}/folders", access.Manage, h.AddFolder)
		s.mux.HandleFunc("PUT /storage/exclusions", access.Manage, h.LeaveOut)

		s.mux.HandleFunc("GET /collections/new", access.Read, h.NewPage)
		s.mux.HandleFunc("POST /collections", access.Manage, h.Create)
		s.mux.HandleFunc("POST /collections/preview", access.Read, h.Preview)
	} else {
		s.mux.HandleFunc("GET /collections", access.Read, s.soon.Section(layout.Collections, copy.Collections))
		s.mux.HandleFunc("GET /collections/new", access.Read, s.soon.Section(layout.Collections, copy.CollectionNew))
	}

	s.mux.HandleFunc("GET /collections/{id}/settings", access.Read, s.soon.Section(layout.Collections, copy.CollectionSettings))
	s.mux.HandleFunc("GET /collections/{id}/items", access.Read, s.soon.Section(layout.Collections, copy.CollectionChoose))

	s.mux.Later("POST /collections/{id}/archive", access.Queue)

	s.mux.HandleFunc("GET /changes", access.Read, s.soon.Section(layout.Overview, copy.Changes))
}
