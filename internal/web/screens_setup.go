package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/setup"
)

func setupScreens(s *site) {
	setup.AddRecovery(s.live, s.app)

	drive := setup.NewDrive(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /setup", access.Read, drive.Page)
	s.mux.HandleFunc("POST /drives/{id}/test", access.Admin, drive.Test)

	storage := setup.NewStorage(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /setup/storage", access.Read, storage.Page)
	s.mux.HandleFunc("POST /storage/mounts/check", access.Admin, storage.Check)

	data := setup.NewData(s.render, s.live, s.app, s.chooser, s.now)
	s.mux.HandleFunc("GET /setup/data", access.Read, data.Page)
	s.mux.HandleFunc("POST /scan", access.Queue, data.StartScan)
	s.mux.HandleFunc("POST /scan/cancel", access.Queue, data.CancelScan)
	s.mux.HandleFunc("POST /setup/suggestions/{id}/accept", access.Manage, data.Accept)
	s.mux.HandleFunc("DELETE /setup/suggestions/{id}/accept", access.Manage, data.Undo)

	plan := setup.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /setup/plan", access.Read, plan.PlanPage)
	s.mux.HandleFunc("PUT /plan", access.Manage, plan.ChangePlan)
	s.mux.HandleFunc("POST /plan/reset", access.Manage, plan.ResetPlan)
	s.mux.HandleFunc("PUT /inventory/blank-tapes", access.Manage, plan.SetBlankTapes) // for Tapes, too

	first := setup.NewFirstTape(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /setup/first-tape", access.Read, first.Page)
	s.mux.HandleFunc("POST /setup/complete", access.Admin, first.Complete)
}
