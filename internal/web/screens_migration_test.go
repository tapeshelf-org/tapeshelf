package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var migrationBuilders = map[string]builder{
	"Migration": {"GET", routes.Migration(), "GET /migration"},

	"MigrationPlan": {"GET", routes.MigrationPlan(), "GET /migration/collections"},

	"MigrationVerify": {"GET", routes.MigrationVerify("a b/c"), "GET /migration/collections/{id}"},
}
