// Package settings has the pages of the settings. They are tabs: Frame gives every page
// its title and the bar with all of them, and Lock shows a value that comes from
// compose.yml. Each page has a handler of its own, because the application can do
// everything for one page long before it can for another.
package settings

import (
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// Tab is one of the pages.
type Tab int

const (
	Drives Tab = iota
	Notifications
	Access
	Catalog
)

// pages has the name and the address of every Tab.
var pages = []ui.Link{
	Drives:        {Label: copy.SettingsDrives, Href: routes.SettingsDrives()},
	Notifications: {Label: copy.SettingsNotify, Href: routes.SettingsNotify()},
	Access:        {Label: copy.SettingsAccess, Href: routes.SettingsAccess()},
	Catalog:       {Label: copy.SettingsCatalog, Href: routes.SettingsCatalog()},
}

// FrameVM is what Frame shows around a page. newFrame builds it.
type FrameVM struct {
	Shell layout.ShellVM
	Tabs  []ui.Tab
	// Below the title there is a sentence, or a fragment that keeps itself current.
	Sub    string
	Status templ.Component
	Action ui.BtnProps // at the end of the line; without a label there is none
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

// Soon answers for a page that is not built yet, or that needs something which the
// application cannot do yet. It has the tabs, so that the other pages can be found.
func Soon(rd render.Renderer, live *sse.Live, tab Tab) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rd.OK(w, r, soon(newFrame(live.Page(r), tab)))
	}
}
