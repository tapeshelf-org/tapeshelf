package placeholder

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func TestPages(t *testing.T) {
	golden.Check(t, "page", Page(PageVM{Shell: layout.ShellVM{Title: "Tapes", Section: layout.Tapes, JobBadge: layout.JobBadge("")}}))
	golden.Check(t, "setup-page", SetupPage(layout.StepDrive, "Setup"))
	golden.Check(t, "recovery-page", RecoveryPage("Rebuild your catalog"))
}
