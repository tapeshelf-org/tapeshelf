package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/overview"
)

// The page has three forms: everyday use, the first day after the setup, and a banner
// for a new drive.
func overviewScreens(s *site) {
	if a, ok := appFor[overview.App](s); ok {
		h := overview.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /{$}", access.Read, h.Page)
		s.mux.HandleFunc("POST /setup/checklist/hide", access.Manage, h.HideChecklist)
	} else {
		s.mux.HandleFunc("GET /{$}", access.Read, s.soon.Section(layout.Overview, copy.Overview))
	}
	s.mux.Later("POST /drives/{id}/adopt", access.Admin)
	s.mux.Later("POST /drives/{id}/dismiss", access.Admin)
}
