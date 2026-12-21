package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/setup"
)

// The real application can do everything on these pages, so they need no placeholder.
var (
	_ setup.App          = (*app.App)(nil)
	_ setup.FirstTapeApp = (*app.App)(nil)
	_ setup.RecoveryApp  = (*app.App)(nil)
)

func setupScreens(s *site) {
	if a, ok := appFor[setup.RecoveryApp](s); ok {
		setup.AddRecovery(s.live, a)
	}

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
		s.mux.HandleFunc("POST /setup/suggestions/{id}/accept", access.Manage, h.Accept)
		s.mux.HandleFunc("DELETE /setup/suggestions/{id}/accept", access.Manage, h.Undo)
	}

	if a, ok := appFor[setup.App](s); ok {
		h := setup.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /setup/plan", access.Read, h.PlanPage)
		s.mux.HandleFunc("PUT /plan", access.Manage, h.ChangePlan)
		s.mux.HandleFunc("POST /plan/reset", access.Manage, h.ResetPlan)
		s.mux.HandleFunc("PUT /inventory/blank-tapes", access.Manage, h.SetBlankTapes) // for Tapes, too
	}

	if a, ok := appFor[setup.FirstTapeApp](s); ok {
		h := setup.NewFirstTape(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /setup/first-tape", access.Read, h.Page)
		s.mux.HandleFunc("POST /setup/complete", access.Admin, h.Complete)
	}
}
