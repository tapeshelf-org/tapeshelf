// Package layout holds the two shells that surround every page: the sidebar for
// everyday use, and the wizard for setup and recovery.
package layout

import (
	"strconv"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// Section is the entry of the sidebar that a page belongs to.
type Section int

const (
	Overview Section = iota + 1
	Collections
	Tapes
	Files
	Jobs
	Drives
	Settings
)

// ShellVM is what Shell shows around a page. sse.Page.Shell returns it.
type ShellVM struct {
	Title      string // for the browser tab, without the name of the application
	Section    Section
	JobBadge   templ.Component // JobBadge
	DriveBadge templ.Component // DriveBadge
	Stream     Stream
}

// SetupVM is what LiveSetupShell shows around a step of the setup, and LiveRecoveryShell
// around the recovery, which has no steps. sse.Page.Setup and sse.Page.Recovery return it.
type SetupVM struct {
	Title  string
	Step   SetupStep
	Stream Stream
	Notice templ.Component // above the step, or nil
}

// JobBadgeID is the name of JobBadge as a fragment.
const JobBadgeID = "shell-job-badge"

// DriveBadgeID is the name of DriveBadge as a fragment.
const DriveBadgeID = "shell-drive-badge"

// Stream is the event stream that keeps a page current.
type Stream struct {
	URL string // empty for a page without one
	// After is the id of the last event before the state of the page was loaded,
	// from events.Bus.LastID. The stream continues there, so that nothing is lost
	// between loading the page and opening the stream.
	After uint64
}

// contentID is the id of the element around a page, for a page that loads itself again.
const contentID = "shell-main"

// contentOf returns contentID for a wizard with a stream. Without one, nothing loads it
// again.
func contentOf(s Stream) string {
	if s.URL == "" {
		return ""
	}
	return contentID
}

// request adds the id to the first request for the stream. htmx sends the same
// header by itself when it connects again. It is not in hx-headers, because the
// upgrade check takes that for a header that all requests of the page need.
func (s Stream) request() string {
	return `{"headers": {"Last-Event-ID": "` + strconv.FormatUint(s.After, 10) + `"}}`
}

// htmxConfig is read by htmx when it starts.
//   - extensions: htmax.min.js contains eleven extensions; only this one is used.
//   - morphIgnore: the first is the default. "open" keeps a <details> or a
//     <dialog> open that the user has opened, because the server never sends it.
//   - sse.reconnectMaxDelay: about 10 seconds between two attempts, not 60, so
//     that a page is soon current again after a long restart.
const htmxConfig = `{"extensions": "sse", "morphIgnore": ["data-htmx-powered", "open"], "sse": {"reconnectMaxDelay": 10000}}`

type sidebarLink struct {
	label, url string
	current    bool
	badge      templ.Component // or nil
}

func sidebarLinks(vm ShellVM) []sidebarLink {
	badges := map[Section]templ.Component{Jobs: vm.JobBadge, Drives: vm.DriveBadge}
	link := func(s Section, label, url string) sidebarLink {
		return sidebarLink{label: label, url: url, current: s == vm.Section, badge: badges[s]}
	}
	return []sidebarLink{
		link(Overview, copy.Overview, routes.Overview()),
		link(Collections, copy.Collections, routes.Collections()),
		link(Tapes, copy.Tapes, routes.Tapes()),
		link(Files, copy.Files, routes.Files()),
		link(Jobs, copy.Jobs, routes.Jobs()),
		link(Drives, copy.Drives, routes.Drives()),
		link(Settings, copy.Settings, routes.Settings()),
	}
}

// SetupStep is a step of the setup wizard.
type SetupStep int

const (
	StepDrive SetupStep = iota + 1
	StepStorage
	StepData
	StepPlan
	StepFirstTape
)

func setupSteps(current SetupStep) []ui.TrailStep {
	names := []string{copy.StepDrive, copy.StepStorage, copy.StepData, copy.StepPlan, copy.StepFirstTape}
	steps := make([]ui.TrailStep, len(names))
	for i, name := range names {
		switch s := SetupStep(i + 1); {
		case s < current:
			steps[i] = ui.TrailStep{Label: copy.StepDone(name), State: ui.StepDone}
		case s == current:
			steps[i] = ui.TrailStep{Label: copy.StepAhead(strconv.Itoa(i+1), name), State: ui.StepCurrent}
		default:
			steps[i] = ui.TrailStep{Label: copy.StepAhead(strconv.Itoa(i+1), name), State: ui.StepTodo}
		}
	}
	return steps
}
