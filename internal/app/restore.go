package app

import "time"

// Restore is what a job that restores files gets: the body of POST /jobs with the kind
// "restore", and the form of the page Restore.
type Restore struct {
	Files []RestoreFile `json:"files"`
	// Items and Folders come back with everything that is in them.
	Items   []int64         `json:"items"`
	Folders []RestoreFolder `json:"folders"`
	// AsOf is the time of a snapshot. nil means the last version that a tape has.
	AsOf *time.Time `json:"as_of"`
	// To is a folder. Every file comes back below it with its path in the storage folder,
	// so the storage folder itself is the place where the files were.
	To string `json:"to"`
	// OnConflict says what happens if there is a file already: "rename" keeps it.
	OnConflict string `json:"on_conflict"`
}

// RestoreFile is a version of a file.
type RestoreFile struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version,omitempty"` // 0 for the current one
}

// RestoreFolder is a folder of a collection.
type RestoreFolder struct {
	Collection string `json:"collection"`
	Path       string `json:"path"`
}

// RestorePlan is what somebody wants to know before the job is in the queue.
type RestorePlan struct {
	// Own is the folder that a restore gets if nobody chooses another one, such as
	// "/storage/restore/2026-12-19". Original is the storage folder.
	Own, Original string
	// Takes is an estimate, from the moment when the first tape is in the drive.
	Takes time.Duration
}
