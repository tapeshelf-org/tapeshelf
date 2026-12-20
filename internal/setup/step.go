package setup

// Step is one of the five pages of the setup.
type Step string

// The steps in their order.
const (
	StepDrive     Step = "drive"
	StepStorage   Step = "storage"
	StepData      Step = "data"
	StepPlan      Step = "plan"
	StepFirstTape Step = "first_tape"
)

// StepRecovery takes the place of all of them while the catalog comes back from the tapes; see
// the package recovery.
const StepRecovery Step = "recovery"

// Steps has the steps of the setup itself.
var Steps = []Step{StepDrive, StepStorage, StepData, StepPlan, StepFirstTape}

// Facts are what the user has done so far. What happens by itself is not among them, such as
// a drive that was found or a scan in the night: somebody who comes back would miss the page
// that says so.
type Facts struct {
	DriveTested bool // also if the test still runs or has failed
	LeftOut     bool // a folder was left out on purpose
	Collections bool // there is one
	Planned     bool // somebody has chosen an order, kept something for later or counted the blank tapes
}

// StepOf returns the first step that the user has not dealt with, as far as anybody can know:
// most pages can be left without changing anything. It is where the setup goes on after the
// browser was closed. Every page can be opened at any time all the same, so two tabs can be at
// different ones.
func StepOf(f Facts) Step {
	switch {
	case f.Planned && f.Collections:
		return StepFirstTape
	case f.Collections:
		return StepPlan
	case f.LeftOut:
		return StepData
	case f.DriveTested:
		return StepStorage
	}
	return StepDrive
}
