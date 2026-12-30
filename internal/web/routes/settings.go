package routes

import "net/url"

// The page Drives and the pages of the settings.

// Drives is the page with the drives, the computers that have them, and their configuration.
func Drives() string { return "/drives" }

// DriveCard is the card of a drive on that page.
func DriveCard(serial string) string {
	return Drives() + "#settings-drives-list-" + url.PathEscape(serial)
}

// Buffer is the page about the buffer for slow folders.
func Buffer() string { return Drives() + "/buffer" }

// Settings is the first page of the settings, the one about the notifications.
func Settings() string { return "/settings" }

func SettingsNotify() string { return "/settings/notifications" }

// SettingsChange takes changes from all pages of the settings.
func SettingsChange() string { return "/settings" }

func SettingsNotifyTest() string { return "/settings/notifications/test" }

// Drive is one drive, by its serial number. It takes a change of the role.
func Drive(serial string) string { return drive(serial) }

// DriveCheck lets a drive read the tapes that others have written.
func DriveCheck(serial string) string { return drive(serial) + "/check" }

// DriveAgentPowerOff switches off the computer that is connected with a token of this name.
func DriveAgentPowerOff(token string) string {
	return "/drive-agents/" + url.PathEscape(token) + "/poweroff"
}

// KnockAccept accepts a computer with a drive that has tried to connect, by the id of what the page has shown.
func KnockAccept(id string) string {
	return "/drive-agents/knocking/" + url.PathEscape(id) + "/accept"
}

// BufferCheck looks at the staging folder again and measures its disk.
func BufferCheck() string { return "/storage/buffer/check" }

// BufferAnswer says what the user wants to hear about a source: "not_now", "never", or "" to be
// asked again.
func BufferAnswer(source, answer string) string {
	return "/storage/buffer/answer?" + url.Values{"answer": {answer}, "source": {source}}.Encode()
}

func SettingsAccess() string { return "/settings/access" }

func SettingsCatalog() string { return "/settings/catalog" }

// Tokens takes a new token for the API.
func Tokens() string { return "/tokens" }

func Token(id string) string { return Tokens() + "/" + url.PathEscape(id) }

// CatalogBackup starts a backup of the catalog.
func CatalogBackup() string { return "/catalog/backup" }

// CatalogBackupFile downloads a backup of the catalog. It is below the page that has the link, // where an error leads back to it.
func CatalogBackupFile(name string) string {
	return "/settings/catalog/backups/" + url.PathEscape(name)
}
