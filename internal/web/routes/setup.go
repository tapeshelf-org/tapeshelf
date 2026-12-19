package routes

// The pages of the wizard for a fresh install, which begins with the drive.

func Setup() string { return "/setup" }

func SetupStorage() string { return "/setup/storage" }

func SetupData() string { return "/setup/data" }

func SetupFolders() string { return "/setup/data/folders" }

func SetupPlan() string { return "/setup/plan" }

func SetupFirstTape() string { return "/setup/first-tape" }

// The plan for the first archive.

func Plan() string { return "/plan" }

func PlanReset() string { return "/plan/reset" }

// HideChecklist is for the list on Overview of what is left to do after the setup.
func HideChecklist() string { return "/setup/checklist/hide" }
