package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/setup"
)

func setupScreens(s *site) {
	if a, ok := appFor[setup.DriveApp](s); ok {
		h := setup.NewDrive(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /setup", access.Read, h.Page)
		s.mux.HandleFunc("POST /drives/{id}/test", access.Admin, h.Test)
	}

	if a, ok := appFor[setup.StorageApp](s); ok {
		h := setup.NewStorage(s.render, s.live, a)
		s.mux.HandleFunc("GET /setup/storage", access.Read, h.Page)
		s.mux.HandleFunc("POST /storage/mounts/check", access.Admin, h.Check)
	}

	s.mux.HandleFunc("GET /setup/data", access.Read, s.soon.Setup(layout.StepData, copy.SetupData))

	s.mux.HandleFunc("GET /setup/data/folders", access.Read, s.soon.Setup(layout.StepData, copy.SetupFolders))

	if a, ok := appFor[setup.App](s); ok {
		s.mux.HandleFunc("GET /setup/plan", access.Read, setup.New(s.render, s.live, a).PlanPage)
	} else {
		s.mux.HandleFunc("GET /setup/plan", access.Read, s.soon.Setup(layout.StepPlan, copy.SetupPlan))
	}
	s.mux.Later("PUT /plan", access.Manage)
	s.mux.Later("POST /plan/reset", access.Manage)

	// app.App has no plan yet, and cannot say which number the next tape gets. The two
	// buttons at the end only lead to Overview until it can end the setup.
	if a, ok := appFor[setup.FirstTapeApp](s); ok {
		s.mux.HandleFunc("GET /setup/first-tape", access.Read, setup.NewFirstTape(s.render, s.live, a).Page)
	} else {
		s.mux.HandleFunc("GET /setup/first-tape", access.Read, s.soon.Setup(layout.StepFirstTape, copy.SetupFirstTape))
	}
}
