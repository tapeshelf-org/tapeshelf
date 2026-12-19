package app

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TapeContents is what the catalog and the chip of the cartridge know about a tape,
// besides what is in library.Tape.
type TapeContents struct {
	Items, Files int64
	// Packs are the tar files with small files, and Packed the files in them.
	Packs, Packed int64
	// Snapshots is only for a tape of a snapshot collection.
	Snapshots int
	// Oldest and Newest are the dates of the files themselves, as they were on the NAS.
	// They are nil for a tape without files.
	Oldest, Newest *time.Time
	// Loads is how often the tape was in a drive, or 0 if nobody knows.
	Loads int
	// CatalogAt is when the copy of the catalog in /_tapeshelf/ was written, and
	// CatalogTapes how many tapes it has. nil means that there is none yet.
	CatalogAt    *time.Time
	CatalogTapes int
}

// TapeCopyPlan is what copying a tape to a blank one would do, or what a job in the
// queue is going to do. Nothing is ever written to the tape that is copied.
type TapeCopyPlan struct {
	From  library.Tape
	Items int64 // on it
	// Block says why this tape cannot be copied. If it is set, only the fields above
	// count.
	Block TapeCopyBlock

	Copy int // the number of the new copy
	// To is the number that the blank tape gets, and Place where the tape goes.
	To    string
	Place string
	// Keeps is how many copies the collection wants of each volume, and Has how many
	// this one has. If Wanted is false, the copy is one more than the collection asks for.
	Keeps, Has int
	Wanted     bool
	// PlaceIsSet means that Place comes from the settings of the collection.
	PlaceIsSet bool
	Trip       *time.Time // the day of the trip that is going to take it along, or nil

	Job *job.Job // that makes this copy, or nil
	// In is an estimate of the time until the job begins, and After the name of the
	// volume that is written right before. Both are empty for the next one in the queue.
	In    time.Duration
	After string

	// Blank are the tapes on the shelf, and BlankPlanned how many of them the jobs in
	// the queue need, with this one if it is there.
	Blank, BlankPlanned int
	// Direct means that there are two drives for it, so the files do not go through the
	// staging folder. Staging is only set without it.
	Direct  bool
	Staging Staging
	// Estimates. With Direct, Read is a part of Write and is 0.
	Read, Write, Check time.Duration
}

// ToBuy returns how many blank tapes are missing for this copy and for what the jobs in the
// queue need.
func (p TapeCopyPlan) ToBuy() int {
	needed := p.BlankPlanned
	if p.Job == nil {
		needed++
	}
	return TapesToBuy(needed, p.Blank, 0)
}

// TapeCopyBlock is a reason why a tape cannot be copied.
type TapeCopyBlock string

const (
	// CopyWhenFull: more files go on the tape. It is copied when it is full.
	CopyWhenFull TapeCopyBlock = "open"
	// CopyOwnChain: every copy of a snapshot collection is written from the NAS.
	CopyOwnChain TapeCopyBlock = "snapshot"
	// CopyNotCounted: the tape is lost, damaged, destroyed, replaced or retired.
	CopyNotCounted TapeCopyBlock = "not_counted"
	// CopyEnough: there are as many copies as a volume can have.
	CopyEnough TapeCopyBlock = "enough"
)

// Staging is the folder through which files go on their way from one tape to another.
type Staging struct {
	Dir          string
	Needed, Free int64
}
