// Package routes builds the URLs of the user interface. Templates and handlers
// take every URL from here and never put one together themselves.
//
// A builder belongs to a route in internal/web, and a test there fails when it does
// not. Each area has its own file here, as in screens_<area>.go there.
package routes

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// Events is the event stream of a page with these fragments.
func Events(fragments ...string) string {
	var names []string
	for _, name := range fragments {
		names = append(names, url.QueryEscape(name))
	}
	return "/events?show=" + strings.Join(names, ",")
}

// Fragment is a part of a page, such as "jobs-queue". See the package sse.
func Fragment(name string) string { return "/frag/" + url.PathEscape(name) }

// DevUI is the component catalogue. The route exists only with TAPESHELF_DEV=1.
func DevUI() string { return "/dev/ui" }

// DevScreens lists the mockups with their pages. The route exists only in demo mode with
// TAPESHELF_DEV=1.
func DevScreens() string { return "/dev/screens" }

// The demo on that page. DevUIAction is something that the entry id can do.

func DevUIQueue() string                 { return DevUI() + "/queue" }
func DevUIDialog() string                { return DevUI() + "/dialog" }
func DevUIChosen() string                { return DevUI() + "/chosen" }
func DevUIEntry(id string) string        { return DevUI() + "/" + url.PathEscape(id) }
func DevUIAction(id, verb string) string { return DevUIEntry(id) + "/" + url.PathEscape(verb) }

// DevUIFolders are the folders in one of the demo, without the first ones.
func DevUIFolders(in string, from int) string {
	return DevUI() + "/folders?" + url.Values{"in": {in}, "from": {strconv.Itoa(from)}}.Encode()
}

// DevDrive is the page with the simulated drive. The functions after it are its
// actions. The routes exist only with TAPESHELF_DEV=1.
func DevDrive() string          { return "/dev/drive" }
func DevDriveAdd() string       { return "/dev/drive/drives" }
func DevDriveTapes() string     { return "/dev/drive/tapes" }
func DevDriveInsert() string    { return "/dev/drive/insert" }
func DevDriveTakeOut() string   { return "/dev/drive/take-out" }
func DevDriveEject() string     { return "/dev/drive/eject" }
func DevDriveTest() string      { return "/dev/drive/test" }
func DevDriveFailDrive() string { return "/dev/drive/fail-drive" }
func DevDriveFailTape() string  { return "/dev/drive/fail-tape" }

// DevDriveOf is the same page for another simulated drive.
func DevDriveOf(serial string) string {
	return DevDrive() + "?" + url.Values{"drive": {serial}}.Encode()
}

// Static is the URL of a file in internal/web/static, such as "app.css".
func Static(path string) string {
	u := url.URL{Path: "/static/" + static.Version + "/" + path}
	return u.EscapedPath()
}
