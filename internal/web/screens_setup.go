package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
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

	if a, ok := appFor[setup.DataApp](s); ok {
		h := setup.NewData(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /setup/data", access.Read, h.Page)
		s.mux.HandleFunc("GET /setup/data/folders", access.Read, h.Folders)
		s.mux.HandleFunc("GET /setup/data/folders/tree", access.Read, h.FolderTree)
		s.mux.HandleFunc("GET /setup/data/folders/chosen", access.Read, h.FolderChosen)
		s.mux.HandleFunc("POST /scan", access.Queue, h.StartScan)
		s.mux.HandleFunc("POST /scan/cancel", access.Queue, h.CancelScan)

		// The pages about collections have these two as well, but app.App cannot do
		// everything that those need. Where they exist, their handlers answer.
		if _, all := s.app.(collections.App); !all {
			s.mux.HandleFunc("PUT /storage/exclusions", access.Manage, h.LeaveOut)
			s.mux.HandleFunc("POST /collections", access.Manage, h.Create)
		}
	}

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
