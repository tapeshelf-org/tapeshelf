package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

// /settings is the first of the pages.
func settingsScreens(s *site) {
	s.mux.HandleFunc("GET /settings", access.Read, s.soon.Section(layout.Settings, copy.Settings))

	s.mux.HandleFunc("GET /settings/drives", access.Read, s.soon.Section(layout.Settings, copy.SettingsDrives))

	s.mux.HandleFunc("GET /settings/notifications", access.Read, s.soon.Section(layout.Settings, copy.SettingsNotify))

	s.mux.HandleFunc("GET /settings/access", access.Read, s.soon.Section(layout.Settings, copy.SettingsAccess))

	s.mux.HandleFunc("GET /settings/catalog", access.Read, s.soon.Section(layout.Settings, copy.SettingsCatalog))
}
