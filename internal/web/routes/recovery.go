package routes

// The pages for a tape that is lost, and for a catalog that is lost.

// AndRebuild is the parameter with which TapeLost leads to TapeRebuild afterwards.
const AndRebuild = "rebuild"

// TapeLost is the page about a loss, and with POST the action that records one.
func TapeLost(id string) string { return Tape(id) + "/lost" }

// TapeLostAndRebuild is the action of TapeLost that goes on with the plan for a new tape.
func TapeLostAndRebuild(id string) string { return TapeLost(id) + "?" + AndRebuild }

// TapeLostFiles is the list of the files that only this tape has, as text.
func TapeLostFiles(id string) string { return TapeLost(id) + "/files" }

// TapeFound records that a lost tape has turned up.
func TapeFound(id string) string { return Tape(id) + "/found" }

// TapeKeep makes a replaced tape count again, as one more copy.
func TapeKeep(id string) string { return Tape(id) + "/keep" }

// TapeRebuild is the page with the plan for a new tape, and with POST the action that
// queues the job.
func TapeRebuild(id string) string { return Tape(id) + "/rebuild" }

func Recovery() string { return "/recovery" }

// The actions of the recovery of the catalog.

func RecoveryReadTape() string   { return Recovery() + "/read-tape" }
func RecoverySkipTape() string   { return Recovery() + "/skip-tape" }
func RecoveryStartFresh() string { return Recovery() + "/start-fresh" }
