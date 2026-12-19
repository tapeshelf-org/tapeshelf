package app

import "time"

// DriveHistory is what tapeshelf remembers about a drive, besides what the drive itself
// says in drives.Drive.
type DriveHistory struct {
	Serial string
	// CleanedAt is when a cleaning cartridge has last done its work while tapeshelf
	// was there, or nil.
	CleanedAt *time.Time
	// TapesWritten are the tapes in the catalog whose files this drive has written.
	TapesWritten int
	// ReadErrors are those that the drive has corrected in the last 90 days. It is nil
	// if the drive has read nothing in this time.
	ReadErrors *int64
	// Check is the compatibility check of a drive that came later, or nil if there was
	// none.
	Check *DriveCheck
}

// DriveCheck is how far a drive has read the tapes that other drives have written.
type DriveCheck struct {
	Files   int // that it reads from each tape
	Checked []CheckedTape
	Next    string // the number of the tape that comes next, or "" at the end
	Total   int    // tapes
}

// CheckedTape is a tape that a drive has tried to read.
type CheckedTape struct {
	Tape, Name string
	Readable   bool
}
