package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/trips"
)

func tripScreens(s *site) {
	h := trips.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /trips", access.Read, h.Page)
	s.mux.HandleFunc("PATCH /trips/{id}", access.Manage, h.EditTrip)
	s.mux.HandleFunc("POST /trips/{id}/pack", access.Manage, h.Pack)
	s.mux.HandleFunc("POST /trips/{id}/arrive", access.Manage, h.Arrive)
	s.mux.HandleFunc("POST /places", access.Manage, h.AddPlace)
	s.mux.HandleFunc("PATCH /places/{id}", access.Manage, h.EditPlace)
	s.mux.HandleFunc("DELETE /places/{id}", access.Manage, h.DeletePlace)
}
