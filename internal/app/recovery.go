package app

import (
	"context"
	"path"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// RecoveryPlan says where the files of a tape still exist, and how its volume gets a
// complete tape again.
type RecoveryPlan struct {
	library.Recovery // the folders in it are absolute

	// ScannedAt is when the last scan of the NAS ended, or nil while one runs and before
	// the first.
	ScannedAt *time.Time
	// CleanedAt is when a damaged tape was tried again with a clean drive, with the same
	// result, or nil. OthersRead means that the drive reads other tapes without an error.
	// Only the sample data has them yet.
	CleanedAt  *time.Time
	OthersRead bool
	// Write and Check are estimates for the new tape, or 0 for a tape of an unknown
	// generation.
	Write, Check time.Duration
	// Blank are the tapes on the shelf, or nil if nobody has counted them. BlankPlanned is how
	// many of them have a number that a job was promised.
	Blank        *int
	BlankPlanned int
	Rebuild      *job.Job // the unfinished job that rebuilds the volume, or nil
}

// ToBuy returns how many blank tapes are missing for the new tape and for what the jobs in
// the queue need. It is 0 if nobody has counted the tapes.
func (p RecoveryPlan) ToBuy() int {
	if p.Blank == nil {
		return 0
	}
	needed := p.BlankPlanned
	if p.Rebuild == nil {
		needed++
	}
	return TapesToBuy(needed, *p.Blank, 0)
}

// RecoveryPlan looks for every file of a tape on the NAS and on the other tapes. It can
// take seconds for a tape with a million files.
func (a *App) RecoveryPlan(ctx context.Context, id string) (RecoveryPlan, error) {
	found, err := a.library.Recovery(ctx, id)
	if err != nil {
		return RecoveryPlan{}, err
	}
	p := RecoveryPlan{Recovery: found}
	for i := range p.Folders {
		p.Folders[i].Path = a.absolute(p.Folders[i].Path)
	}
	p.Write = TapePass(p.Tape)
	p.Check = p.Write
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return RecoveryPlan{}, err
	}
	p.Blank, p.BlankPlanned = blank.Count, blank.Promised
	if p.Rebuild, err = a.rebuildOf(ctx, p.Tape.ID); err != nil {
		return RecoveryPlan{}, err
	}
	if a.scanner == nil { // as in a test without a storage folder
		return p, nil
	}
	s, err := a.scanner.Status(ctx)
	if err != nil {
		return RecoveryPlan{}, err
	}
	p.ScannedAt = s.FinishedAt
	return p, nil
}

// TapePass is how long a drive takes to read or write everything that is on a tape, at
// best.
func TapePass(t library.Tape) time.Duration {
	_, speed := t.Generation.Native()
	return atSpeed(t.Usage.Used(), speed)
}

// absolute returns a path of the catalog as the user knows it.
func (a *App) absolute(relative string) string { return path.Join(a.storage.folders.Root, relative) }

// OnlyOnTape returns the files that exist on one tape and nowhere else, by their path.
func (a *App) OnlyOnTape(ctx context.Context, id string) ([]catalog.NowhereElse, error) {
	files, err := a.library.NowhereElse(ctx, id)
	for i := range files {
		files[i].Path = a.absolute(files[i].Path)
	}
	return files, err
}

// MarkTape records that a tape is lost, damaged or destroyed. A job that waits for it goes on
// without it.
func (a *App) MarkTape(ctx context.Context, id string, reason library.Condition) (library.Tape, error) {
	if reason == library.OK {
		return library.Tape{}, fault.Invalid("reason", "must be lost, damaged or destroyed.")
	}
	return a.library.Mark(ctx, id, reason)
}

// FindTape records that a lost tape was found. It is what it was before.
func (a *App) FindTape(ctx context.Context, id string) (library.Tape, error) {
	return a.library.Mark(ctx, id, library.OK)
}

// CatalogRecovery is how far a catalog is that comes back from the tapes, because the data
// folder was empty.
type CatalogRecovery struct {
	// Needed is false if there is a catalog.
	Needed bool
	// Possible means that the setup has not ended and nobody has begun with it, so a tape can
	// give this instance its catalog. It is always true if Needed is.
	Possible bool
	// Ready means that the catalog of the tapes is in use, so the user can end the setup.
	Ready  bool
	Drives []drives.Drive
	// Found is what is in a drive, or nil.
	Found *FoundCatalog
	// Read is the newest copy of the catalog that was read, or nil for none.
	Read *CatalogCopy
	// Tapes are all tapes that tapeshelf knows of by now, by number.
	Tapes []RecoveredTape
	Job   *job.Job // that reads a tape now, or nil
	Match MatchState
	// Scan compares the catalog with the NAS, or has done it. It says nothing while Match is
	// MatchWaits.
	Scan scan.Status
	// Matched counts the files on the NAS that are on a tape, and Waiting those that go on one
	// after the setup. Both leave out the folders in NotFound.
	Matched, Waiting catalog.Amount
	// NotFound are the folders whose files the last scan has not found, by their path. They wait
	// until a scan finds them. NoFolder are collections without any folder: their tape had only
	// its own list, which does not say where the files were.
	NotFound []string
	NoFolder []collection.Collection
	Again    SetAgain
	// Problem says why the recovered catalog could not be put in place, or is "".
	Problem string
	// Example means that this is sample data.
	Example bool
}

// SetAgain is what no tape has, with what there is of it by now.
type SetAgain struct {
	Writers  []drives.Drive          // the drives that write new tapes
	Messages []Messages              // the ways on which messages go
	Tokens   int                     // how many there are
	Commands []collection.Collection // the snapshots without a command that runs before them
	Photos   []collection.Collection // whose previews are made again
}

// CatalogCopy is a copy of the catalog in the folder /_tapeshelf/ of a tape.
type CatalogCopy struct {
	Tape, Name  string // "T007" and "Retro Games Vol. 1"
	At          time.Time
	Tapes       int
	Files       int64
	Collections int
	Took        time.Duration
}

// FoundCatalog is the tape in the drive.
type FoundCatalog struct {
	Kind FoundKind
	Tape string // its number, or "" if it has none
	Name string // from the chip of the cartridge
	// Barcode and WrittenAt are from the chip too.
	Barcode   string
	WrittenAt *time.Time
	Files     int   // in /_tapeshelf/
	Bytes     int64 // in /_tapeshelf/
	// Copy is the catalog on it, or nil if there is none that can be read.
	Copy *CatalogCopy
}

// FoundKind says what the tape in the drive is good for.
type FoundKind string

const (
	FoundUnread  FoundKind = "unread" // its catalog was not read yet
	FoundRead    FoundKind = "read"
	FoundForeign FoundKind = "foreign" // written by another program
	// FoundOther is a tape of another tapeshelf, whose tapes have the same numbers.
	FoundOther   FoundKind = "other_library"
	FoundDamaged FoundKind = "damaged" // of tapeshelf, but its folder cannot be read
	FoundNewer   FoundKind = "newer"   // written by a newer version of tapeshelf
	FoundBlank   FoundKind = "blank"
)

// RecoveredTape is a tape that a copy of the catalog names.
type RecoveredTape struct {
	library.Tape
	State RecoveredState
}

// RecoveredState says whether the catalog has everything that is on a tape.
type RecoveredState string

const (
	RecoveredKnown  RecoveredState = "known"  // everything on it is in the catalog
	RecoveredSource RecoveredState = "source" // the catalog was read from it
	// RecoveredOlder: its catalog was read too, and another tape has a newer one.
	RecoveredOlder   RecoveredState = "older"
	RecoveredWanted  RecoveredState = "wanted"  // it may have more
	RecoveredSkipped RecoveredState = "skipped" // it may have more, and the user goes on without it
	RecoveredDamaged RecoveredState = "damaged" // it may have more, and cannot be read
)

// MatchState is how far the comparison of the catalog with the NAS is.
type MatchState string

const (
	MatchWaits   MatchState = "waits" // the catalog is not in use yet
	MatchRunning MatchState = "running"
	MatchDone    MatchState = "done"
	MatchStopped MatchState = "stopped" // the scan was cancelled or has failed
)
