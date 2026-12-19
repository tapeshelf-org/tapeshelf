package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/overview"
)

var _ overview.App = (*app.App)(nil)

// The page has three forms: everyday use, the first day after the setup, and a banner
// for a new drive.
func overviewScreens(s *site) {
	if a, ok := appFor[overview.App](s); ok {
		h := overview.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /{$}", access.Read, h.Page)
		s.mux.HandleFunc("POST /setup/checklist/hide", access.Manage, h.HideChecklist)
	}
	s.mux.Later("POST /drives/{id}/adopt", access.Admin)
	s.mux.Later("POST /drives/{id}/dismiss", access.Admin)
}
