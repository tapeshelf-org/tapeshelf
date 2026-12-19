// Package layout holds the two shells that surround every page: the sidebar for
// everyday use, and the wizard for setup and recovery.
package layout

import (
	"strconv"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// Section is the entry of the sidebar that a page belongs to.
type Section int

const (
	Overview Section = iota + 1
	Collections
	Tapes
	Files
	Jobs
	Settings
)

// ShellVM is what Shell shows around a page.
type ShellVM struct {
	Title    string // for the browser tab, without the name of the application
	Section  Section
	JobBadge string // the number next to Jobs; empty for none
}

type sidebarLink struct {
	label, url string
	current    bool
	jobs       bool
}

func sidebarLinks(current Section) []sidebarLink {
	link := func(s Section, label, url string) sidebarLink {
		return sidebarLink{label: label, url: url, current: s == current, jobs: s == Jobs}
	}
	return []sidebarLink{
		link(Overview, copy.Overview, routes.Overview()),
		link(Collections, copy.Collections, routes.Collections()),
		link(Tapes, copy.Tapes, routes.Tapes()),
		link(Files, copy.Files, routes.Files()),
		link(Jobs, copy.Jobs, routes.Jobs()),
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
