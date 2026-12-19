package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var tripsBuilders = map[string]builder{
	"Trips": {"GET", routes.Trips(), "GET /trips"},
}
