package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var setupBuilders = map[string]builder{
	"Setup": {"GET", routes.Setup(), "GET /setup"},

	"SetupStorage": {"GET", routes.SetupStorage(), "GET /setup/storage"},

	"SetupData": {"GET", routes.SetupData(), "GET /setup/data"},

	"SetupFolders": {"GET", routes.SetupFolders(), "GET /setup/data/folders"},

	"SetupPlan": {"GET", routes.SetupPlan(), "GET /setup/plan"},

	"SetupFirstTape": {"GET", routes.SetupFirstTape(), "GET /setup/first-tape"},
}
