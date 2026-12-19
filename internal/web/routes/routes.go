// Package routes builds the URLs of the user interface. Templates and handlers
// take every URL from here and never put one together themselves.
//
// A builder belongs to a route in internal/web/routes.go, and a test there fails
// when it does not.
package routes

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// The entries of the sidebar.

func Overview() string    { return "/" }
func Collections() string { return "/collections" }
func Tapes() string       { return "/tapes" }
func Files() string       { return "/files" }
func Jobs() string        { return "/jobs" }
func Settings() string    { return "/settings" }

// JobHistory is the list of finished jobs. after is the cursor of a page, or empty for
// the newest ones.
func JobHistory(after string) string {
	if after == "" {
		return "/jobs/history"
	}
	return "/jobs/history?after=" + url.QueryEscape(after)
}

// Job is one job. The functions after it are what the buttons do with it.
func Job(id int64) string       { return "/jobs/" + strconv.FormatInt(id, 10) }
func JobPause(id int64) string  { return Job(id) + "/pause" }
func JobResume(id int64) string { return Job(id) + "/resume" }
func JobCancel(id int64) string { return Job(id) + "/cancel" }
func JobMove(id int64) string   { return Job(id) + "/move" }
func JobRunNow(id int64) string { return Job(id) + "/run-now" }

// Setup is the start of the wizard for a fresh install.
func Setup() string { return "/setup" }

// Events is the event stream of a page with these fragments.
func Events(fragments ...string) string {
	var names []string
	for _, name := range fragments {
		names = append(names, url.QueryEscape(name))
	}
	return "/events?show=" + strings.Join(names, ",")
}

// Fragment is a part of a page, such as "jobs-queue" under /jobs. See the package
// sse.
func Fragment(name string) string {
	area, _, _ := strings.Cut(name, "-")
	return "/" + url.PathEscape(area) + "/frag/" + url.PathEscape(name)
}

// DevUI is the component catalogue. The route exists only with TAPESHELF_DEV=1.
func DevUI() string { return "/dev/ui" }

// The demo on that page. DevUIAction is something that the entry id can do.

func DevUIQueue() string                 { return DevUI() + "/queue" }
func DevUIEntry(id string) string        { return DevUI() + "/" + url.PathEscape(id) }
func DevUIAction(id, verb string) string { return DevUIEntry(id) + "/" + url.PathEscape(verb) }

// DevDrive is the page with the simulated drive. The functions after it are its
// actions. The routes exist only with TAPESHELF_DEV=1.
func DevDrive() string          { return "/dev/drive" }
func DevDriveTapes() string     { return "/dev/drive/tapes" }
func DevDriveInsert() string    { return "/dev/drive/insert" }
func DevDriveTakeOut() string   { return "/dev/drive/take-out" }
func DevDriveEject() string     { return "/dev/drive/eject" }
func DevDriveTest() string      { return "/dev/drive/test" }
func DevDriveFailDrive() string { return "/dev/drive/fail-drive" }
func DevDriveFailTape() string  { return "/dev/drive/fail-tape" }

// Static is the URL of a file in internal/web/static, such as "app.css".
func Static(path string) string {
	u := url.URL{Path: "/static/" + static.Version + "/" + path}
	return u.EscapedPath()
}
