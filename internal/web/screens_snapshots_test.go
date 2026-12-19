package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var snapshotsBuilders = map[string]builder{
	"Snapshots": {"GET", routes.Snapshots("a b/c"), "GET /collections/{id}/snapshots"},

	"CollectionSnapshot": {"POST", routes.CollectionSnapshot("a b/c"), "POST /collections/{id}/snapshot"},
}
