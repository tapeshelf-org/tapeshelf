package routes

import "net/url"

// The pages of the settings.

func Settings() string { return "/settings" }

func SettingsDrives() string { return "/settings/drives" }

func SettingsNotify() string { return "/settings/notifications" }

// SettingsChange takes changes from all pages of the settings.
func SettingsChange() string { return "/settings" }

func SettingsNotifyTest() string { return "/settings/notifications/test" }

// Drive is one drive, by its serial number. It takes a change of the role.
func Drive(serial string) string { return drive(serial) }

func SettingsAccess() string { return "/settings/access" }

func SettingsCatalog() string { return "/settings/catalog" }

// Tokens takes a new token for the API.
func Tokens() string { return "/tokens" }

func Token(id string) string { return Tokens() + "/" + url.PathEscape(id) }

// CatalogBackup starts a backup of the catalog.
func CatalogBackup() string { return "/catalog/backup" }
