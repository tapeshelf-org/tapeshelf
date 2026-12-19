package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var tripsBuilders = map[string]builder{
	"Trips": {"GET", routes.Trips(), "GET /trips"},

	"Trip":       {"PATCH", routes.Trip(2), "PATCH /trips/{id}"},
	"TripPack":   {"POST", routes.TripPack(2), "POST /trips/{id}/pack"},
	"TripArrive": {"POST", routes.TripArrive(2), "POST /trips/{id}/arrive"},

	"Places": {"POST", routes.Places(), "POST /places"},
	"Place":  {"PATCH", routes.Place("a b/c"), "PATCH /places/{id}"},
}
