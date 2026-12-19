package app

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Overview is what the first page says about the library as a whole. What it shows of a
// single collection, job or drive comes from Collections, Jobs and Drives.
//
// It has facts and no sentences, so that the page and a script can each say it in their
// own way.
type Overview struct {
	Totals
	// FirstDay is nil, except from the end of the setup until something counts as on tape.
	FirstDay *FirstDay
	// CopyPlaces are the names of the places with a second or third copy.
	CopyPlaces []string
	// TapeChanges are the moments when somebody has to insert a tape for a job that
	// waits or is in the queue, the next one first. Scheduled jobs are not among them.
	TapeChanges []TapeChange
	// MissingCopies are those of full volumes that no job makes yet.
	MissingCopies []MissingCopy
	// ChecksDue are the tapes that have to be read back, without those for which there
	// is a job already.
	ChecksDue []library.Tape
	// Undecided are the folders that belong to no collection and are not left out either.
	Undecided []storage.Node
	// NewDrives are those about which the user has not decided, and has not said "Later".
	NewDrives []NewDrive
}

// Totals are the numbers that several screens show.
type Totals struct {
	Volumes, Copies int   // tapes with the first copy of a volume, and with another one
	OnTape          int64 // bytes, every volume once
	Waiting         int64 // bytes, also what a job is writing now
	WaitingIn       int   // collections
	NewVolumes      int   // that are in the queue
	// OneCopy are the volumes with a single tape, and ShouldHaveMore those of them
	// whose collection keeps more copies.
	OneCopy, ShouldHaveMore int
	// Blank are the tapes on the shelf, Planned how many of them the jobs in the queue
	// need, and ToBuy how many are missing for these jobs and for copies of full
	// volumes that no job makes yet.
	Blank, Planned, ToBuy int
	// OnlyAtHome are the bytes of the volumes that have no copy in another place.
	OnlyAtHome      int64
	OnlyAtHomeTapes int
	Undecided       int // folders
	UndecidedBytes  int64
}

// TapeChange is one time that somebody has to go to the drive.
type TapeChange struct {
	Job int64
	Due bool // the job waits for the tape now
	// In is an estimate of the time from now on, and 0 if nothing can be said.
	In time.Duration
	// Tape is written. It is a blank one that gets this number if Blank is true.
	Tape  string
	Blank bool
	// From is the tape that a copy is made from, or "".
	From string
	Name string // of the volume, such as "PS5 Vol. 2"
	Copy int
	// Trip is the day on which a trip is going to take the tape with it, or nil.
	Trip *time.Time
}

// MissingCopy is a copy that a collection wants and nobody makes.
type MissingCopy struct {
	Name string // of the volume
	Copy int
	From string // a tape with the same volume
}

// NewDrive is a drive that was connected for the first time.
type NewDrive struct {
	drives.Drive
	// Others are the generations of the drives that were there before.
	Others []tape.Generation
	// Tapes says for each generation of tapes in the library what the drive can do.
	Tapes []DriveUse
}

// DriveUse is what a drive can do with the tapes of one generation.
type DriveUse struct {
	Generation    tape.Generation
	Reads, Writes bool
}
