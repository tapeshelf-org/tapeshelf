package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var filesBuilders = map[string]builder{
	"Files": {"GET", routes.Files(), "GET /files"},

	"CollectionFiles": {"GET", routes.CollectionFiles("a b/c"), "GET /collections/{id}/files"},

	"TapeFiles": {"GET", routes.TapeFiles("a b/c"), "GET /tapes/{id}/files"},

	"Restore": {"GET", routes.Restore(), "GET /restore"},
}
