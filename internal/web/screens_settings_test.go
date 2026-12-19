package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var settingsBuilders = map[string]builder{
	"Settings": {"GET", routes.Settings(), "GET /settings"},

	"SettingsDrives": {"GET", routes.SettingsDrives(), "GET /settings/drives"},

	"SettingsNotify": {"GET", routes.SettingsNotify(), "GET /settings/notifications"},

	"SettingsChange":     {"PATCH", routes.SettingsChange(), "PATCH /settings"},
	"SettingsNotifyTest": {"POST", routes.SettingsNotifyTest(), "POST /settings/notifications/test"},
	"Drive":              {"PATCH", routes.Drive("HU 1/2"), "PATCH /drives/{id}"},

	"SettingsAccess": {"GET", routes.SettingsAccess(), "GET /settings/access"},

	"SettingsCatalog": {"GET", routes.SettingsCatalog(), "GET /settings/catalog"},
}
