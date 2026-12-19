package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var photosBuilders = map[string]builder{
	"Photos": {"GET", routes.Photos("a b/c"), "GET /collections/{id}/photos"},
}
