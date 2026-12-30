// Package copy holds the wording of the user interface, so that terms stay the
// same everywhere and a translation touches one package. A text with a value in
// it is a function that takes the value already formatted.
package copy

// The shells.
const (
	Brand          = "tapeshelf"
	MainMenu       = "Main" // read out by screen readers
	SetupSuffix    = "· setup"
	RecoverySuffix = "· recovery"
	SetupSteps     = "Setup steps" // read out by screen readers
)

// PageTitle is the title of a browser tab.
func PageTitle(page string) string { return page + " · " + Brand }

// The sidebar. A page that belongs to an entry uses the same word.
const (
	Overview    = "Overview"
	Collections = "Collections"
	Tapes       = "Tapes"
	Files       = "Files"
	Jobs        = "Jobs"
	Drives      = "Drives"
	Settings    = "Settings"
)

// DrivesNeedYou is what a screen reader says after the number next to Drives, which is
// about computers and drives.
func DrivesNeedYou(one bool) string {
	if one {
		return "thing needs you"
	}
	return "things need you"
}

// NoAccess is the title of the page for a request that is refused.
const NoAccess = "No access"

// The page in place of one that cannot be shown.
const (
	NotFound   = "Not found"
	CannotShow = "This page cannot be shown"
	TryAgain   = "Try again"
	ToOverview = "Go to " + Overview
)

func NoPage(path string) string { return "There is no page " + path + "." }
func NoMethod(method, path string) string {
	return path + " does not take a request with " + method + "."
}

// The steps of setup.
const (
	StepDrive     = "Drive"
	StepStorage   = "Storage"
	StepData      = "Your data"
	StepPlan      = "Plan"
	StepFirstTape = "First tape"
)

// StepDone and StepAhead label a step of setup in the header. The current step
// looks like one that is ahead.
func StepDone(name string) string                 { return "✓ " + name }
func StepAhead(number string, name string) string { return number + " · " + name }

// UnexpectedError stands for an error whose text is only in the log, where
// requestID leads to it.
func UnexpectedError(requestID string) string {
	return "Something went wrong. The server log says what, under " + requestID + "."
}

// ConnectionLost is on every page while the server does not answer.
const ConnectionLost = "No connection to " + Brand + ". This page may be out of date, and buttons do nothing. It continues by itself. If it does not, reload the page: you may have to sign in again."

// NotBuiltYet is on a page that does not exist yet.
const NotBuiltYet = "This screen is not built yet."

// Demo mode.
const (
	DemoData      = "Demo data"
	DemoDataNote  = "Everything here is made up, and buttons change nothing."
	DemoScenarios = "Examples" // read out by screen readers
	DemoNoAPI     = "The API is off, because tapeshelf shows demo data."
)

// DemoScenario is the name of an example in the switch, which has little room. The
// argument is a fixture.Scenario.
func DemoScenario(scenario string) string {
	switch scenario {
	case "everyday":
		return "Everyday"
	case "fresh-install":
		return "Fresh install"
	case "used-tape":
		return "Used tape"
	case "migration":
		return "Migration"
	case "another-computer":
		return "Another computer"
	case "computer-off":
		return "Computer off"
	case "long-chain":
		return "Chain on 3 tapes"
	}
	return scenario
}
