package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var snapshotsBuilders = map[string]builder{
	"Snapshots":     {"GET", routes.Snapshots("a b/c"), "GET /collections/{id}/snapshots"},
	"SnapshotsAsOf": {"GET", routes.SnapshotsAsOf("a b/c", "2026-09-30T00:00:00Z"), "GET /collections/{id}/snapshots"},

	"CollectionSnapshot": {"POST", routes.CollectionSnapshot("a b/c"), "POST /collections/{id}/snapshot"},
}
