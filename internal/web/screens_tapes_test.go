package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var tapesBuilders = map[string]builder{
	"Tapes": {"GET", routes.Tapes(), "GET /tapes"},

	"Tape": {"GET", routes.Tape("a b/c"), "GET /tapes/{id}"},

	"TapeCopy": {"GET", routes.TapeCopy("a b/c"), "GET /tapes/{id}/copy"},
}
