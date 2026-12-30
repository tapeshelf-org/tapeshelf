// Package settings has the pages of the settings, and the page Drives with the one about the buffer, whose
// forms are settings too. The pages of the settings are tabs: Frame gives each of them
// its title and the bar with all of them, and Lock shows a value that comes from
// compose.yml. Each page has a handler of its own, because the application can do
// everything for one page long before it can for another.
package settings

import (
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// Tab is one of the pages.
type Tab int

const (
	Notifications Tab = iota
	Access
	Catalog
)

// pages has the name and the address of every Tab.
var pages = []ui.Link{
	Notifications: {Label: copy.SettingsNotify, Href: routes.SettingsNotify()},
	Access:        {Label: copy.SettingsAccess, Href: routes.SettingsAccess()},
	Catalog:       {Label: copy.SettingsCatalog, Href: routes.SettingsCatalog()},
}

// FrameVM is what Frame shows around a page. newFrame builds it.
type FrameVM struct {
	Shell layout.ShellVM
	Tabs  []ui.Tab
	Sub   string // the sentence below the title
}

// newFrame ends the page, like live.Shell: get all fragments before.
func newFrame(live *sse.Page, current Tab) FrameVM {
	vm := FrameVM{Shell: live.Shell(copy.SettingsTitle(pages[current].Label), layout.Settings)}
	for i, page := range pages {
		vm.Tabs = append(vm.Tabs, ui.Tab{Link: page, Current: Tab(i) == current})
	}
	return vm
}

// LockVM says which variable sets a value, so that nobody can change it here.
type LockVM struct{ EnvVar string }
