package web

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

var jobsBuilders = map[string]builder{
	"Jobs":       {"GET", routes.Jobs(), "GET /jobs"},
	"JobHistory": {"GET", routes.JobHistory(""), "GET /jobs/history"},
	"QueueJob":   {"POST", routes.QueueJob(), "POST /jobs"},
	"Job":        {"DELETE", routes.Job(57), "DELETE /jobs/{id}"},
	"JobPause":   {"POST", routes.JobPause(57), "POST /jobs/{id}/pause"},
	"JobResume":  {"POST", routes.JobResume(57), "POST /jobs/{id}/resume"},
	"JobCancel":  {"POST", routes.JobCancel(57), "POST /jobs/{id}/cancel"},
	"JobMove":    {"POST", routes.JobMove(57), "POST /jobs/{id}/move"},
	"JobRunNow":  {"POST", routes.JobRunNow(57), "POST /jobs/{id}/run-now"},

	"JobLog":        {"GET", routes.JobLog(57), "GET /jobs/{id}/log"},
	"JobInsertTape": {"GET", routes.JobInsertTape(57), "GET /jobs/{id}/insert-tape"},
	"JobSkip":       {"POST", routes.JobSkip(57), "POST /jobs/{id}/skip"},
	"JobSnooze":     {"POST", routes.JobSnooze(57), "POST /jobs/{id}/snooze"},
	"JobSnoozeFor":  {"POST", routes.JobSnoozeFor(57, time.Hour), "POST /jobs/{id}/snooze"},
	"DriveEject":    {"POST", routes.DriveEject("a b/c"), "POST /drives/{id}/eject"},
	"DriveKeep":     {"POST", routes.DriveKeep("a b/c"), "POST /drives/{id}/keep"},
	"DriveClean":    {"POST", routes.DriveClean("a b/c"), "POST /drives/{id}/clean"},

	"Problems":           {"GET", routes.Problems(), "GET /problems"},
	"ProblemResolve":     {"POST", routes.ProblemResolve(4), "POST /problems/{id}/resolve"},
	"ScanConfirmDeleted": {"POST", routes.ScanConfirmDeleted(), "POST /scan/confirm-deleted"},
}
