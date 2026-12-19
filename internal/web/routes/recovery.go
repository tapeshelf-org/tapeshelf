package routes

// The pages for a tape that is lost, and for a catalog that is lost.

func TapeLost(id string) string { return Tape(id) + "/lost" }

func TapeRebuild(id string) string { return Tape(id) + "/rebuild" }

func Recovery() string { return "/recovery" }
