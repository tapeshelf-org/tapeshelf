package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/overview"
)

// The page has three forms: everyday use, the first day after the setup, and a banner
// for a new drive.
func overviewScreens(s *site) {
	h := overview.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /{$}", access.Read, h.Page)
	s.mux.HandleFunc("POST /setup/checklist/hide", access.Manage, h.HideChecklist)
	s.mux.HandleFunc("POST /drives/{id}/dismiss", access.Admin, h.DismissDrive)
}
