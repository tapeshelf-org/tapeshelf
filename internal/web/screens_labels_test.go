package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var labelsBuilders = map[string]builder{
	"Labels": {"GET", routes.Labels(), "GET /labels"},
}
