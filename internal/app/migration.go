package app

import (
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// The way to a newer generation of tapes: what changes for each collection, the copy of
// whole collections onto new tapes, and the moment when these take the place of the old
// ones. docs/product.md, "Drive changes and migration", has the rules.
//
// Everything here is about facts. Until somebody replaces them, the old tapes are the ones
// in the catalog, and nothing is written to them.

// MigrationRequest is what somebody has chosen. The zero value of each field stands for
// the suggestion.
type MigrationRequest struct {
	// Generation is that of the new drive. 0 is the one of a drive that is there, or else
	// the newest that reads the old tapes.
	Generation tape.Generation
	// Replace means that the new drive takes the place of the old ones. Otherwise both
	// stay. It changes nothing if no old drive gets jobs.
	Replace  bool
	OldTapes OldTapes
	// Choices are by collection. One that is not possible counts as none, and for a collection
	// without one counts what was applied before.
	Choices map[string]MigrationChoice
	// Move are the collections that are copied, and nil the usual ones.
	Move []string
	// Staged means that one old tape after the other goes through the staging folder, and
	// not from drive to drive. With a single drive, there is no other way.
	Staged bool
}

// OldTapes is what happens to the tapes of the older generations.
type OldTapes string

const (
	KeepOldTapes OldTapes = ""      // they stay in the catalog
	MergeTapes   OldTapes = "merge" // newer ones take their place
	// MergeAndKeep makes every old tape a second copy of its volume.
	MergeAndKeep OldTapes = "merge_and_keep"
)

// MigrationChoice is what a collection does about its next tape.
type MigrationChoice string

const (
	// FinishOpen fills the open volume on an old tape first, and CloseOpen leaves the rest
	// of that tape empty.
	FinishOpen MigrationChoice = "finish_open"
	CloseOpen  MigrationChoice = "close_open"
	// StartAtAmount begins the next volume when enough waits, as always, and StartNow with
	// what there is.
	StartAtAmount MigrationChoice = "start_at_amount"
	StartNow      MigrationChoice = "start_now"
	// NewChain begins with the next snapshot, KeepChain stays on the old tape.
	NewChain  MigrationChoice = "new_chain"
	KeepChain MigrationChoice = "keep_chain"
)

// MigrationPlan is what would happen. To compute it changes nothing and needs no drive, so
// somebody can look at it before buying one.
type MigrationPlan struct {
	// Request is the one for which the plan is, with the suggestion for everything that was
	// not chosen or is not possible.
	Request     MigrationRequest
	Generations []tape.Generation // from which somebody can choose; none if there is no newer one
	Connected   []tape.Generation // those of them of which there is a drive
	Suggested   tape.Generation   // the one of them that counts if nobody chooses
	// Drive is a connected drive of this generation, or nil. Nothing can be applied or
	// started without one.
	Drive *drives.Drive
	// OldDrive is the newest one of the older ones that get jobs, or nil.
	OldDrive *drives.Drive
	// AppliedAt is when a plan for this generation was applied the last time, or nil. What was
	// chosen then is the suggestion now.
	AppliedAt *time.Time
	// Version is for ApplyMigration, which refuses a plan that was made for another state of the
	// library.
	Version string

	Old []OldGeneration // the tapes that count, the oldest first; none for a library without tapes
	// PerTape is how much fits on a new tape. The box says more.
	PerTape int64
	// OnlyOldDrive are the tapes that the new drive cannot read. Without a drive of before, nobody
	// can restore from them, check them or copy them.
	OnlyOldDrive []string
	// NextBarcode is the one of the next new tape.
	NextBarcode string

	// Source is how fast the NAS gives files in bytes per second, or 0 if nobody has
	// measured it. ThroughStaging means that this is too slow for the new drive.
	Source         int64
	ThroughStaging bool

	// Blank are the tapes on the shelf, which are of the generation that is written now, BlankOf.
	// They are 0 if nobody has counted them; NotCounted says so. Freed is how many of them the jobs in
	// the queue do not need any more, and Useless how many nothing can be written to that the plan
	// knows of.
	Blank          int
	BlankOf        tape.Generation // 0 without a drive that writes new tapes
	NotCounted     bool
	Freed, Useless int
	// Needed are the tapes of the new generation that are written now or with the next snapshot:
	// for volumes that begin, for chains, and for second copies. Buy is the part of them that is
	// not on the shelf. IfMerged is the same number with the old tapes merged, if that is possible.
	Needed, Buy, IfMerged int
	// OldNeeded are the tapes of the old generation that the old drive still takes for copies, and
	// BuyOld the part of them that is not on the shelf.
	OldNeeded, BuyOld int
	// Uncopied is how many copies are missing that nobody can make any more, because no drive
	// reads the originals.
	Uncopied int

	Collections []MigratingCollection
	// Moves has every collection. Those with the mark Chosen are copied.
	Moves []Move
	// CanMerge means that fewer new tapes would hold what is on the old ones, and that a
	// drive reads these.
	CanMerge bool
	// Direct means that one drive can read while the other one writes. Staging is the folder
	// that is needed without it: it must have room for the largest of the old tapes.
	Direct  bool
	Staging Staging
}

// OldGeneration are the tapes of one generation that is older than the new drive, and
// what that drive can do with them.
type OldGeneration struct {
	Generation    tape.Generation
	Tapes         int
	Reads, Writes bool
}

// MigratingCollection is what changes for a collection that gets new files.
type MigratingCollection struct {
	Collection string
	Full       int // volumes to which nothing is added
	// Open is the tape of the open volume, or nil. Free is what it has left after the job
	// that is writing to it.
	Open *library.Tape
	Free int64
	// Waiting is what no tape has and no job is writing now.
	Waiting int64
	// Next is the number of the next new volume, and StartAt how much has to wait for it.
	Next    int
	StartAt int64
	// Snapshot is the day of the next one, or nil.
	Snapshot *time.Time
	// Options are the choices that somebody has. Without any, Choice just happens.
	Options []MigrationChoice
	Choice  MigrationChoice
	// Suggested is the choice if nobody makes one. After a plan was applied, it is the one that counts.
	Suggested MigrationChoice
	// Stuck means that no drive adds to the tape of the open volume any more, but that it is not
	// closed either: the new drive cannot even read it, or the old one goes on and only reads.
	Stuck bool
	// Begins is how many volumes begin on the new generation now, or with the next snapshot, and
	// Copies how many of their second and third copies are written with them.
	Begins, Copies int
}

// Move is a collection whose old tapes are copied onto new ones.
type Move struct {
	Collection string
	// Chosen is always true if it has begun.
	Chosen bool
	// Usual is false for a snapshot collection: its old chain can stay as history.
	Usual bool
	// Old are the tapes that are copied, one of each volume and in their order. Without
	// any there is nothing to copy, and the first volume goes straight on a new tape.
	Old []library.Tape
	New []NewTape
	// Unlisted are those of Old, and older copies beside them, of which the catalog may not know
	// everything; see library.Tape.Unlisted. Nothing is copied before each was checked.
	Unlisted []library.Tape
	// Added is what waits and goes on the last new tape with the next ordinary job, after the
	// replacement: the move does not copy it. Gone is how many files of the old tapes are not on the
	// NAS any more. They are copied. Files that no tape that counts has are not among them, because
	// the move cannot keep them.
	Added int64
	Gone  int64
	// Copy and Check are estimates.
	Copy, Check time.Duration

	// Job is the one that copies and checks, or nil if there is none yet. If it was
	// cancelled or has failed, nothing has changed, and it can be started again.
	Job *job.Job
	// ReplacedAt is when the new tapes took the place of the old ones, or nil.
	ReplacedAt *time.Time
}

// Begun reports whether the collection is copied, or was.
func (m Move) Begun() bool {
	return m.ReplacedAt != nil || m.Job != nil && m.Job.State != job.Cancelled && m.Job.State != job.Failed
}

// Checked reports whether the new tapes were read back and compared. Nothing else makes
// it safe to replace the old ones.
func (m Move) Checked() bool { return m.ReplacedAt != nil || m.Job != nil && m.Job.State == job.Done }

// Bytes returns how much the job copies from the old tapes. What waits comes later; see Added.
func (m Move) Bytes() (sum int64) {
	for _, t := range m.New {
		for _, p := range t.Parts {
			if p.Tape != "" {
				sum += p.Bytes
			}
		}
	}
	return sum
}

// NewTape is a tape that takes the place of one or more old ones.
type NewTape struct {
	ID, Barcode string
	Name        string // such as "PS5 Vol. 1–3"
	Parts       []TapePart
	Capacity    int64
}

// TapePart is what comes from one old tape, or what waits if Tape is empty.
type TapePart struct {
	Tape   string
	Volume int
	Bytes  int64
}

// Bytes returns how much is on the tape, with what waits for it.
func (t NewTape) Bytes() (sum int64) {
	for _, p := range t.Parts {
		sum += p.Bytes
	}
	return sum
}

// MoveProgress is how far the move of one collection is, and what becomes of its old
// tapes.
type MoveProgress struct {
	Move
	Generation tape.Generation // of the new tapes
	// Marker is the generation of a drive that can mark the old tapes, at least in their chip, or 0.
	Marker tape.Generation
	// All are the moves of the same plan, with this one if it belongs to it.
	All []Move

	// The rest is empty before the copy was checked.

	// Items and Files are those on the new tapes. Each file was compared with the catalog.
	Items, Files int64
	// FromNAS are the files that an old tape could not give. The NAS had the same.
	FromNAS []Unreadable
	// Missing are the files that a new tape lacks, because nobody had them. Replace needs their sum.
	Missing []Unreadable
	// OldTapes has an entry for each of Old. Before the replacement it is only a proposal.
	OldTapes []OldTape
	// Example means that this is sample data from another moment than the rest.
	Example bool
}

// Unreadable are files that could not be read from a tape.
type Unreadable struct {
	Tape  string
	Files int
}

// OldTape is what becomes of a tape whose files are on a new one.
type OldTape struct {
	library.Tape
	// KeepAs is the number of the copy that the tape becomes, or 0 if it is retired.
	KeepAs int
	// Copy is the other tape because of which nobody needs this one, or "".
	Copy string
	// MarkedAt is when the tape itself got the note that it was replaced, or nil.
	MarkedAt *time.Time
	// ChipOnly means that only its chip says it, because the tape itself could not get the file, as
	// one that is write-protected.
	ChipOnly bool
	// FileOnly is the other way round: the tape has the file, and its chip could not get the name. That
	// is not tried again.
	FileOnly bool
	// NoNote means that the tape could get neither, and that nobody tries again. Only the sticker says it.
	NoNote bool
	// Later means that nobody wants to insert it only for the note. It gets the note the next time
	// that it is in a drive.
	Later bool
	// Writing means that the note is being written at this moment.
	Writing bool
	// Interrupted means that the last time ended before the note was complete.
	Interrupted bool
	// Rests means that the tape does not get its note before it is taken out of its drive and inserted
	// again.
	Rests bool
	// Drive is the serial number of the drive that has the tape now, or "".
	Drive string
	// In is the generation of that drive, and OnlyReads means that its role is to read, so that it
	// writes no note.
	In        tape.Generation
	OnlyReads bool
}

// Reads reports whether the new drive reads all old tapes, and Writes whether it can add
// to them.
func (p MigrationPlan) Reads() bool {
	return !slices.ContainsFunc(p.Old, func(g OldGeneration) bool { return !g.Reads })
}

func (p MigrationPlan) Writes() bool {
	return !slices.ContainsFunc(p.Old, func(g OldGeneration) bool { return !g.Writes })
}

// Changes reports whether ApplyMigration would change something. Without a drive of that generation, it
// changes nothing.
func (p MigrationPlan) Changes() bool {
	if p.Drive == nil {
		return false
	}
	return p.AppliedAt == nil || !p.Drive.Chosen() || p.Request.Replace && p.OldDrive != nil ||
		slices.ContainsFunc(p.Collections, func(c MigratingCollection) bool { return c.Choice != c.Suggested })
}

// Merged returns the move of a collection whose old tapes are merged with this plan, or
// nil.
func (p MigrationPlan) Merged(collection string) *Move {
	if p.Request.OldTapes == KeepOldTapes {
		return nil
	}
	for i, m := range p.Moves {
		if m.Collection == collection && m.Usual && len(m.Old) > 0 {
			return &p.Moves[i]
		}
	}
	return nil
}
