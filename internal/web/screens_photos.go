package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/photos"
)

var _ photos.App = (*app.App)(nil)

func photoScreens(s *site) {
	a, ok := appFor[photos.App](s)
	if !ok {
		return
	}
	h := photos.New(s.render, s.live, a, s.now)
	s.mux.HandleFunc("GET /collections/{id}/photos", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/photos/months", access.Read, h.Months)
	s.mux.HandleFunc("GET /collections/{id}/photos/files", access.Read, h.Files)
	s.mux.HandleFunc("GET /previews/{id}", access.Read, h.Preview)

	s.mux.HandleFunc("GET /collections/{id}/previews/delete", access.Manage, h.AskDelete)
	s.mux.HandleFunc("DELETE /collections/{id}/previews", access.Manage, h.Delete)
	s.mux.HandleFunc("POST /collections/{id}/previews/load", access.Queue, h.Load)
}
