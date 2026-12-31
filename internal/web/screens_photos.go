package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/photos"
)

func photoScreens(s *site) {
	h := photos.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /collections/{id}/photos", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/photos/months", access.Read, h.Months)
	s.mux.HandleFunc("GET /collections/{id}/photos/files", access.Read, h.Files)
	s.mux.HandleFunc("GET /previews/{id}", access.Read, h.Preview)

	s.mux.HandleFunc("GET /collections/{id}/previews/delete", access.Manage, h.AskDelete)
	s.mux.HandleFunc("DELETE /collections/{id}/previews", access.Manage, h.Delete)
	s.mux.HandleFunc("POST /collections/{id}/previews/load", access.Queue, h.Load)
}
