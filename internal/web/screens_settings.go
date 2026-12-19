package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/settings"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ settings.NotifyApp = (*app.App)(nil)

// /settings is the first of the pages, and takes the changes of all of them.
func settingsScreens(s *site) {
	if a, ok := appFor[settings.DrivesApp](s); ok {
		h := settings.NewDrives(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /settings", access.Read, h.Page)
		s.mux.HandleFunc("GET /settings/drives", access.Read, h.Page)
	} else {
		s.mux.HandleFunc("GET /settings", access.Read, settings.Soon(s.render, s.live, settings.Drives))
		s.mux.HandleFunc("GET /settings/drives", access.Read, settings.Soon(s.render, s.live, settings.Drives))
	}
	s.mux.Later("PATCH /drives/{id}", access.Admin)

	if a, ok := appFor[settings.NotifyApp](s); ok {
		h := settings.NewNotify(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /settings/notifications", access.Read, h.Page)
		s.mux.HandleFunc("PATCH /settings", access.Admin, h.Save)
		s.mux.HandleFunc("POST /settings/notifications/test", access.Admin, h.Test)
	}

	s.mux.HandleFunc("GET /settings/access", access.Read, settings.Soon(s.render, s.live, settings.Access))

	s.mux.HandleFunc("GET /settings/catalog", access.Read, settings.Soon(s.render, s.live, settings.Catalog))
}
