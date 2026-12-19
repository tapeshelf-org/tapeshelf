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
	Settings    = "Settings"
)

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

// Errors.
const UnexpectedError = "Something went wrong. The server log says what."

// Pages that do not exist yet.
const (
	Setup       = "Setup"
	NotBuiltYet = "This screen is not built yet."
)
