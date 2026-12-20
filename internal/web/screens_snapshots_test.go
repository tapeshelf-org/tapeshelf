package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var snapshotsBuilders = map[string]builder{
	"Snapshots":       {"GET", routes.Snapshots("a b/c"), "GET /collections/{id}/snapshots"},
	"SnapshotsAsOf":   {"GET", routes.SnapshotsAsOf("a b/c", "2026-09-30T00:00:00Z"), "GET /collections/{id}/snapshots"},
	"SnapshotsFolder": {"GET", routes.SnapshotsFolder("a b/c", "2026-09-30T00:00:00Z", "/storage/a b"), "GET /collections/{id}/snapshots"},

	"SnapshotsRestore":   {"GET", routes.SnapshotsRestore("a b/c"), "GET /collections/{id}/snapshots/restore"},
	"SnapshotsRestoreOf": {"GET", routes.SnapshotsRestoreOf("a b/c", "2026-09-30T00:00:00Z", "/storage/a b"), "GET /collections/{id}/snapshots/restore"},

	"CollectionSnapshot": {"POST", routes.CollectionSnapshot("a b/c"), "POST /collections/{id}/snapshot"},
	"SnapshotCopy":       {"POST", routes.SnapshotCopy("a b/c"), "POST /collections/{id}/snapshot/copy"},
}
