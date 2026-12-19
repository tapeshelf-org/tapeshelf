package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var setupBuilders = map[string]builder{
	"Setup": {"GET", routes.Setup(), "GET /setup"},

	"DriveTest": {"POST", routes.DriveTest("a/b c"), "POST /drives/{id}/test"},

	"SetupStorage": {"GET", routes.SetupStorage(), "GET /setup/storage"},
	"StorageCheck": {"POST", routes.StorageCheck(), "POST /storage/mounts/check"},

	"SetupData": {"GET", routes.SetupData(), "GET /setup/data"},

	"SetupFolders":      {"GET", routes.SetupFolders(), "GET /setup/data/folders"},
	"SetupFoldersWith":  {"GET", routes.SetupFoldersWith(routes.FoldersView{Collection: routes.FoldersToNew, Folder: "/storage/b c"}), "GET /setup/data/folders"},
	"SetupFolderTree":   {"GET", routes.SetupFolderTree("/storage/b c", 200), "GET /setup/data/folders/tree"},
	"SetupFolderChosen": {"GET", routes.SetupFolderChosen(), "GET /setup/data/folders/chosen"},
	"SuggestionAccept":  {"POST", routes.SuggestionAccept("a/b c"), "POST /setup/suggestions/{id}/accept"},
	"Scan":              {"POST", routes.Scan(), "POST /scan"},
	"ScanCancel":        {"POST", routes.ScanCancel(), "POST /scan/cancel"},

	"SetupPlan": {"GET", routes.SetupPlan(), "GET /setup/plan"},

	"SetupFirstTape": {"GET", routes.SetupFirstTape(), "GET /setup/first-tape"},
	"SetupComplete":  {"POST", routes.SetupComplete(), "POST /setup/complete"},

	"Plan":          {"PUT", routes.Plan(), "PUT /plan"},
	"PlanReset":     {"POST", routes.PlanReset(), "POST /plan/reset"},
	"HideChecklist": {"POST", routes.HideChecklist(), "POST /setup/checklist/hide"},
}
