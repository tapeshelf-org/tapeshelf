package layout

import (
	"context"
	"io"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func TestShells(t *testing.T) {
	page := templ.Raw("<h1>Page</h1>")
	for name, shell := range map[string]templ.Component{
		"shell":         Shell(ShellVM{Title: "Overview", Section: Overview, JobBadge: JobBadge("1")}),
		"shell-live":    Shell(ShellVM{Title: "Jobs", Section: Jobs, JobBadge: JobBadge("1"), Stream: Stream{URL: "/events?show=shell-job-badge,jobs-queue", After: 42}}),
		"shell-quiet":   Shell(ShellVM{Title: "Jobs", Section: Jobs, JobBadge: JobBadge("")}),
		"setup-first":   SetupShell("Setup", StepDrive),
		"setup-third":   SetupShell("Setup", StepData),
		"setup-live":    LiveSetupShell(SetupVM{Title: "Setup", Step: StepStorage, Stream: Stream{URL: "/events?show=setup-mounts", After: 42}}),
		"recovery":      RecoveryShell("Recovery"),
		"recovery-live": LiveRecoveryShell(SetupVM{Title: "Recovery", Stream: Stream{URL: "/events?show=recovery-steps", After: 42}}),
		"escaping":      Shell(ShellVM{Title: `</title><script>alert("1")</script>`, JobBadge: JobBadge("")}),
	} {
		t.Run(name, func(t *testing.T) {
			golden.Check(t, name, withChildren(shell, page))
		})
	}
}

// The notice about demo data is in both shells.
func TestShellsInDemoMode(t *testing.T) {
	demo := Demo{Scenarios: []DemoLink{{Label: "Everyday", URL: "/demo/everyday/", Current: true}, {Label: "Migration", URL: "/demo/migration/"}}}
	for name, shell := range map[string]templ.Component{
		"demo":       Shell(ShellVM{Title: "Overview", Section: Overview, JobBadge: JobBadge("1")}),
		"demo-setup": SetupShell("Setup", StepDrive),
	} {
		golden.Check(t, name, templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			return shell.Render(WithDemo(ctx, demo), w)
		}))
	}
}

func TestJobBadge(t *testing.T) {
	golden.Check(t, "job-badge", JobBadge("2"))
	golden.Check(t, "job-badge-empty", JobBadge(""))
}

// withChildren does what @shell { children } does in a template.
func withChildren(shell, children templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return shell.Render(templ.WithChildren(ctx, children), w)
	})
}
