package routes

// The pages of the wizard for a fresh install, which begins with the drive.

func Setup() string { return "/setup" }

func SetupStorage() string { return "/setup/storage" }

func SetupData() string { return "/setup/data" }

func SetupFolders() string { return "/setup/data/folders" }

func SetupPlan() string { return "/setup/plan" }

func SetupFirstTape() string { return "/setup/first-tape" }
