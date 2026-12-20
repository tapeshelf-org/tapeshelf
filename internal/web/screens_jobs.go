package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/jobs"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ jobs.App = (*app.App)(nil)

func jobScreens(s *site) {
	if a, ok := appFor[jobs.App](s); ok {
		job := jobs.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /jobs", access.Read, job.Page)
		s.mux.HandleFunc("GET /jobs/history", access.Read, job.History)
		s.mux.HandleFunc("GET /jobs/{id}/log", access.Read, job.Log)
		s.mux.HandleFunc("POST /jobs/{id}/pause", access.Queue, job.Pause)
		s.mux.HandleFunc("POST /jobs/{id}/resume", access.Queue, job.Resume)
		s.mux.HandleFunc("POST /jobs/{id}/cancel", access.Queue, job.Cancel)
		s.mux.HandleFunc("POST /jobs/{id}/run-now", access.Queue, job.RunNow)
		s.mux.HandleFunc("POST /jobs/{id}/move", access.Queue, job.Move)
		s.mux.HandleFunc("DELETE /jobs/{id}", access.Queue, job.Remove)

		s.mux.HandleFunc("GET /jobs/{id}/insert-tape", access.Read, job.Insert)
		s.mux.HandleFunc("POST /jobs/{id}/skip", access.Queue, job.Skip)
		s.mux.HandleFunc("POST /jobs/{id}/snooze", access.Queue, job.Snooze)
		s.mux.HandleFunc("POST /drives/{id}/eject", access.Queue, job.Eject)
		s.mux.HandleFunc("POST /drives/{id}/keep", access.Queue, job.Keep)
		s.mux.HandleFunc("POST /drives/{id}/clean", access.Queue, job.Clean)

		s.mux.HandleFunc("POST /tapes/{id}/check", access.Queue, job.Check)
		s.mux.HandleFunc("POST /tapes/{id}/copy", access.Queue, job.Copy)
		s.mux.HandleFunc("POST /collections/{id}/snapshot/copy", access.Queue, job.SnapshotCopy)

		s.mux.HandleFunc("GET /problems", access.Read, job.ProblemsPage)
		s.mux.HandleFunc("POST /problems/{id}/resolve", access.Queue, job.Resolve)
		s.mux.HandleFunc("POST /scan/confirm-deleted", access.Manage, job.ConfirmDeleted)
	}
}
