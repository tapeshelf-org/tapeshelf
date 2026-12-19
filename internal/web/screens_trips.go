package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/trips"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ trips.App = (*app.App)(nil)

func tripScreens(s *site) {
	if a, ok := appFor[trips.App](s); ok {
		h := trips.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /trips", access.Read, h.Page)
		s.mux.HandleFunc("PATCH /trips/{id}", access.Manage, h.EditTrip)
		s.mux.HandleFunc("POST /trips/{id}/pack", access.Manage, h.Pack)
		s.mux.HandleFunc("POST /trips/{id}/arrive", access.Manage, h.Arrive)
		s.mux.HandleFunc("POST /places", access.Manage, h.AddPlace)
		s.mux.HandleFunc("PATCH /places/{id}", access.Manage, h.EditPlace)
		s.mux.HandleFunc("DELETE /places/{id}", access.Manage, h.DeletePlace)
	}
}
