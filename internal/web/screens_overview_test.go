package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var overviewBuilders = map[string]builder{
	"Overview": {"GET", routes.Overview(), "GET /{$}"},
}
