package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var jobsBuilders = map[string]builder{
	"Jobs":       {"GET", routes.Jobs(), "GET /jobs"},
	"JobHistory": {"GET", routes.JobHistory(""), "GET /jobs/history"},
	"Job":        {"DELETE", routes.Job(57), "DELETE /jobs/{id}"},
	"JobPause":   {"POST", routes.JobPause(57), "POST /jobs/{id}/pause"},
	"JobResume":  {"POST", routes.JobResume(57), "POST /jobs/{id}/resume"},
	"JobCancel":  {"POST", routes.JobCancel(57), "POST /jobs/{id}/cancel"},
	"JobMove":    {"POST", routes.JobMove(57), "POST /jobs/{id}/move"},
	"JobRunNow":  {"POST", routes.JobRunNow(57), "POST /jobs/{id}/run-now"},

	"JobInsertTape": {"GET", routes.JobInsertTape(57), "GET /jobs/{id}/insert-tape"},

	"Problems": {"GET", routes.Problems(), "GET /problems"},
}
