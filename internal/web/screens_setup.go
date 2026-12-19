package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/setup"
)

func setupScreens(s *site) {
	s.mux.HandleFunc("GET /setup", access.Read, s.soon.Setup(layout.StepDrive, copy.Setup))

	s.mux.HandleFunc("GET /setup/storage", access.Read, s.soon.Setup(layout.StepStorage, copy.SetupStorage))

	s.mux.HandleFunc("GET /setup/data", access.Read, s.soon.Setup(layout.StepData, copy.SetupData))

	s.mux.HandleFunc("GET /setup/data/folders", access.Read, s.soon.Setup(layout.StepData, copy.SetupFolders))

	if a, ok := appFor[setup.App](s); ok {
		s.mux.HandleFunc("GET /setup/plan", access.Read, setup.New(s.render, s.live, a).PlanPage)
	} else {
		s.mux.HandleFunc("GET /setup/plan", access.Read, s.soon.Setup(layout.StepPlan, copy.SetupPlan))
	}
	s.mux.Later("PUT /plan", access.Manage)
	s.mux.Later("POST /plan/reset", access.Manage)

	s.mux.HandleFunc("GET /setup/first-tape", access.Read, s.soon.Setup(layout.StepFirstTape, copy.SetupFirstTape))
}
