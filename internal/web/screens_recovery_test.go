package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var recoveryBuilders = map[string]builder{
	"TapeLost": {"GET", routes.TapeLost("a b/c"), "GET /tapes/{id}/lost"},

	"TapeRebuild": {"GET", routes.TapeRebuild("a b/c"), "GET /tapes/{id}/rebuild"},

	"Recovery": {"GET", routes.Recovery(), "GET /recovery"},
}
