package web

import (
	"net/url"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

var migrationBuilders = map[string]builder{
	"Migration":       {"GET", routes.Migration(), "GET /migration"},
	"MigrationChosen": {"GET", routes.MigrationChosen(url.Values{"choice-a b": {"c&d"}}), "GET /migration"},
	"MigrationTo":     {"GET", routes.MigrationTo(7), "GET /migration"},
	"MigrationApply":  {"POST", routes.MigrationApply(), "POST /migration/apply"},

	"MigrationPlan":       {"GET", routes.MigrationPlan(), "GET /migration/collections"},
	"MigrationPlanChosen": {"GET", routes.MigrationPlanChosen(url.Values{"move": {"a b", "c&d"}}), "GET /migration/collections"},
	"MigrationStart":      {"POST", routes.MigrationStart("a b/c"), "POST /migration/collections/{id}/start"},

	"MigrationVerify":        {"GET", routes.MigrationVerify("a b/c"), "GET /migration/collections/{id}"},
	"MigrationVerifyKeeping": {"GET", routes.MigrationVerifyKeeping("a b/c", false), "GET /migration/collections/{id}"},
	"JobReplace":             {"POST", routes.JobReplace(57), "POST /jobs/{id}/replace"},
	"JobReplaceKeeping":      {"POST", routes.JobReplaceKeeping(57, false), "POST /jobs/{id}/replace"},
	"JobReplaceLeaving":      {"POST", routes.JobReplaceLeaving(57, false, 3, true), "POST /jobs/{id}/replace"},
	"TapeStickers":           {"GET", routes.TapeStickers("a b", "c&d"), "GET /labels"},
}
