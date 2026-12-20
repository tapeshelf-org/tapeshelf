package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var labelsBuilders = map[string]builder{
	"Labels":          {"GET", routes.Labels(), "GET /labels"},
	"LabelLayout":     {"PUT", routes.LabelLayout("case"), "PUT /labels/layouts/{kind}"},
	"LabelCaseForm":   {"PUT", routes.LabelCaseForm(), "PUT /labels/case-form"},
	"LabelsPDF":       {"POST", routes.LabelsPDF(), "POST /labels/pdf"},
	"LabelsTestPrint": {"POST", routes.LabelsTestPrint(), "POST /labels/test-print"},
}
