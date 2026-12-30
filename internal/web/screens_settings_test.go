package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

var settingsBuilders = map[string]builder{
	"Settings": {"GET", routes.Settings(), "GET /settings"},

	"SettingsDrives": {"GET", routes.SettingsDrives(), "GET /settings/drives"},
	"SettingsDrive":  {"GET", strings.Split(routes.SettingsDrive("a b/c"), "#")[0], "GET /settings/drives"}, // a server never gets the rest

	"SettingsBuffer": {"GET", routes.SettingsBuffer(), "GET /settings/buffer"},
	"BufferCheck":    {"POST", routes.BufferCheck(), "POST /storage/buffer/check"},
	"BufferAnswer":   {"POST", routes.BufferAnswer("/storage/a b", "not_now"), "POST /storage/buffer/answer"},

	"SettingsNotify": {"GET", routes.SettingsNotify(), "GET /settings/notifications"},

	"SettingsChange":     {"PATCH", routes.SettingsChange(), "PATCH /settings"},
	"SettingsNotifyTest": {"POST", routes.SettingsNotifyTest(), "POST /settings/notifications/test"},
	"Drive":              {"PATCH", routes.Drive("HU 1/2"), "PATCH /drives/{id}"}, "DriveCheck": {"POST", routes.DriveCheck("HU 1/2"), "POST /drives/{id}/check"},
	"KnockAccept":        {"POST", routes.KnockAccept("a b/c"), "POST /drive-agents/knocking/{id}/accept"},
	"DriveAgentPowerOff": {"POST", routes.DriveAgentPowerOff("a b/c"), "POST /drive-agents/{token}/poweroff"},

	"SettingsAccess": {"GET", routes.SettingsAccess(), "GET /settings/access"},
	"Tokens":         {"POST", routes.Tokens(), "POST /tokens"},
	"Token":          {"DELETE", routes.Token("a b/c"), "DELETE /tokens/{id}"},

	"SettingsCatalog": {"GET", routes.SettingsCatalog(), "GET /settings/catalog"},

	"CatalogBackup": {"POST", routes.CatalogBackup(), "POST /catalog/backup"},

	"CatalogBackupFile": {"GET", routes.CatalogBackupFile("a b/c"), "GET /settings/catalog/backups/{name}"},
}

// A backup says more than any page, so reading it needs more than other links do.
func TestWhoMayDownloadABackup(t *testing.T) {
	mux := demoRoutes()
	for scope, want := range map[access.Scope]int{
		access.Read: http.StatusForbidden, access.Queue: http.StatusForbidden, access.Manage: http.StatusForbidden,
		access.Admin: http.StatusConflict, // the demo has no files
	} {
		if got := askAs(access.Caller{Scope: scope}, mux, "GET", routes.CatalogBackupFile("a")).Code; got != want {
			t.Errorf("%s: status %d, want %d", scope, got, want)
		}
	}
}
