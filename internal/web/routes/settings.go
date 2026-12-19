package routes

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
