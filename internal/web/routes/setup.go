package routes

import "net/url"

// The pages of the wizard for a fresh install, which begins with the drive.

func Setup() string { return "/setup" }

func SetupStorage() string { return "/setup/storage" }

func SetupData() string { return "/setup/data" }

// SuggestionAccept creates the collection of a suggestion, and with DELETE removes it again.
func SuggestionAccept(id string) string {
	return "/setup/suggestions/" + url.PathEscape(id) + "/accept"
}

// Scan starts to look at the storage folder. The page Problems has it too.
func Scan() string { return "/scan" }

func ScanCancel() string { return "/scan/cancel" }

func SetupPlan() string { return "/setup/plan" }

func SetupFirstTape() string { return "/setup/first-tape" }

// SetupComplete ends the setup, with or without the first tape.
func SetupComplete() string { return "/setup/complete" }

// DriveTest starts the test of a drive, which takes a blank tape.
func DriveTest(serial string) string { return drive(serial) + "/test" }

// StorageCheck measures again how fast the mounts can be read.
func StorageCheck() string { return "/storage/mounts/check" }

// The plan for the first archive.

func Plan() string { return "/plan" }

func PlanReset() string { return "/plan/reset" }

// HideChecklist is for the list on Overview of what is left to do after the setup.
func HideChecklist() string { return "/setup/checklist/hide" }
