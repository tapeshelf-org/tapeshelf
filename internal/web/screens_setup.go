package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func setupScreens(s *site) {
	s.mux.HandleFunc("GET /setup", access.Read, s.soon.Setup(layout.StepDrive, copy.Setup))

	s.mux.HandleFunc("GET /setup/storage", access.Read, s.soon.Setup(layout.StepStorage, copy.SetupStorage))

	s.mux.HandleFunc("GET /setup/data", access.Read, s.soon.Setup(layout.StepData, copy.SetupData))

	s.mux.HandleFunc("GET /setup/data/folders", access.Read, s.soon.Setup(layout.StepData, copy.SetupFolders))

	s.mux.HandleFunc("GET /setup/plan", access.Read, s.soon.Setup(layout.StepPlan, copy.SetupPlan))

	s.mux.HandleFunc("GET /setup/first-tape", access.Read, s.soon.Setup(layout.StepFirstTape, copy.SetupFirstTape))
}
