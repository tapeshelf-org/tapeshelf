package routes

import (
	"net/url"
	"strconv"
)

// The pages of the wizard for a fresh install, which begins with the drive.

func Setup() string { return "/setup" }

func SetupStorage() string { return "/setup/storage" }

func SetupData() string { return "/setup/data" }

// SetupFolders is the dialog that adds a folder, over the page SetupData.
func SetupFolders() string { return "/setup/data/folders" }

// FoldersView is how the dialog begins. An empty field is not chosen yet.
type FoldersView struct {
	// Collection is the one from whose button the dialog is opened, or FoldersToNew. It gets
	// the folder unless somebody chooses another one.
	Collection string
	Folder     string
}

// FoldersToNew stands for a collection that does not exist yet. No id of one has this form.
const FoldersToNew = "+"

func SetupFoldersWith(v FoldersView) string {
	q := url.Values{}
	for name, value := range map[string]string{"collection": v.Collection, "folder": v.Folder} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if len(q) == 0 {
		return SetupFolders()
	}
	return SetupFolders() + "?" + q.Encode()
}

// SetupFolderTree is what is in a folder, for the list in the dialog. from is how many of
// its folders are there already.
func SetupFolderTree(folder string, from int) string {
	q := url.Values{"in": {folder}}
	if from > 0 {
		q.Set("from", strconv.Itoa(from))
	}
	return SetupFolders() + "/tree?" + q.Encode()
}

// SetupFolderChosen says what is known about the chosen folder.
func SetupFolderChosen() string { return SetupFolders() + "/chosen" }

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
