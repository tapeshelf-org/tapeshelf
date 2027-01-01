package problem

import (
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// Kind says what has happened, in a word of the API.
type Kind string

// The kinds that exist. What each does to the job is in the list kinds.
const (
	// Erase is the question whether the tape in the drive may be erased. See the package
	// blanktape, which has its facts.
	Erase Kind = "erase"
	// PowerCut is a job that a power cut has ended while its tape was mounted for writing. A
	// restart of tapeshelf alone is none. Its facts are PowerCutFacts.
	PowerCut Kind = "power_cut"
	// Source means that files on the NAS that a job has to read cannot be reached. Its facts
	// are SourceFacts.
	Source Kind = "source_unreachable"
	// WriteError means that a tape took nothing more because of an error. It is closed at
	// the last good point and suspect. Its facts are WrittenFacts.
	WriteError Kind = "write_error"
	// VerifyFailed means that a tape still had something else than what was written after the
	// job had written it a second time. It is closed and suspect. Its facts are WrittenFacts.
	VerifyFailed Kind = "verify_failed"
	// TapeUnreadable means that LTFS cannot open the tape of a job, or cannot read what it needs
	// besides the files. The tape can be damaged, and the drive can be dirty, so it is not
	// suspect before the job goes on without it. Its facts are WrittenFacts.
	TapeUnreadable Kind = "tape_unreadable"
	// TapeTooSmall means that nothing of what waits fits on a tape that is empty. The job asks
	// before it begins the next blank one. It has no facts.
	TapeTooSmall Kind = "tape_too_small"
	// OnlyCopy is the question whether a job may add to a tape that has files which exist nowhere else. A power cut
	// meanwhile could take the whole tape away as a copy. The job asks before it mounts the tape, and package
	// library keeps the answer Continue with the tape. Its facts are OnlyCopyFacts.
	OnlyCopy Kind = "only_copy"
	// TapeCheck means that some files on a tape could not be read during a check of the whole
	// tape. Its facts are CheckFacts.
	TapeCheck Kind = "tape_failed_check"
	// TapeNoEnd is a damaged tape that has no end of data, as after a power cut while it was written, and has
	// something that is nowhere else. It ends when that is somewhere else too, or when nobody relies on the
	// tape any more. Its facts are NoEndFacts.
	TapeNoEnd Kind = "tape_no_end"
	// DriveDirty is a drive that asks for a cleaning cartridge. It ends when the drive does
	// not ask any more. Its facts are DirtyFacts.
	DriveDirty Kind = "drive_dirty"
	// DriveGone means that the drive was gone several times at the same place of a job, or that LTFS
	// ended. Its facts are GoneFacts.
	DriveGone Kind = "drive_gone"
	// CommandFailed means that the command before a snapshot has failed or took too long. The
	// log of the job has its output. It has no facts.
	CommandFailed Kind = "command_failed"
)

// The answers. Erasing a tape and nothing else also needs a word that the user types.
const (
	ActionErase   = "erase"
	Continue      = "continue"
	Retry         = "retry"
	FinishWithout = "finish_without"
	UseBlankTape  = "use_blank_tape"
	CheckAgain    = "check_again"
	// Later takes the problem away and leaves the job as it is. Only resuming the job goes on
	// with it then.
	Later = "later"
)

// Effect is what a problem does to a job.
type Effect string

const (
	// Reports means that there is no job that waits for the answer.
	Reports Effect = "reports"
	// Waits means that the job keeps its drive and goes on after the answer.
	Waits Effect = "waits"
	// Stops means that the job has stopped and has left its drive to the others.
	Stops Effect = "stops"
	// WaitsThenStops means that the job tries again by itself for some hours, and then stops.
	WaitsThenStops Effect = "waits, then stops"
)

// kinds is the only place that says what a problem does, and which answers it takes. An answer
// that is not here is refused.
var kinds = []struct {
	Kind    Kind
	Effect  Effect
	Actions []string
}{
	{Erase, Waits, []string{ActionErase}}, // or the user inserts another tape
	{PowerCut, Stops, []string{Continue, Later}},
	{Source, WaitsThenStops, []string{Retry, FinishWithout}},
	{WriteError, Stops, []string{UseBlankTape}}, // or POST /drives/{id}/clean first
	{VerifyFailed, Stops, []string{UseBlankTape}},
	{TapeUnreadable, Stops, []string{Retry, UseBlankTape}}, // or POST /drives/{id}/clean first
	{TapeTooSmall, Stops, []string{UseBlankTape}},
	{OnlyCopy, Stops, []string{Continue, UseBlankTape}},
	{TapeCheck, Reports, []string{CheckAgain}}, // or POST /tapes/{id}/rebuild
	{TapeNoEnd, Reports, nil},                  // nothing repairs the tape, and only a restore helps its files
	{DriveDirty, Reports, nil},                 // only POST /drives/{id}/clean helps
	{DriveGone, Stops, []string{Continue}},
	{CommandFailed, Stops, []string{Retry}},
}

// Kinds returns all kinds.
func Kinds() (all []Kind) {
	for _, k := range kinds {
		all = append(all, k.Kind)
	}
	return all
}

// Effect returns what the problem does to a job, or "" for a kind that nobody knows.
func (k Kind) Effect() Effect {
	for _, known := range kinds {
		if known.Kind == k {
			return known.Effect
		}
	}
	return ""
}

// Actions returns the answers that the kind takes.
func (k Kind) Actions() []string {
	for _, known := range kinds {
		if known.Kind == k {
			return slices.Clone(known.Actions)
		}
	}
	return nil
}

// Actions returns the answers that this problem takes. Those are the ones of its kind, except that a job which adds to
// a tape that is full already has no other one.
func (p *Problem) Actions() []string {
	if p.Kind == OnlyCopy {
		var f OnlyCopyFacts
		if p.Facts(&f) == nil {
			return f.Actions()
		}
	}
	return p.Kind.Actions()
}

// Check refuses an answer that the problem does not take, or does not take any more.
func (p *Problem) Check(action string) error {
	if p.ResolvedAt != nil {
		return Over(p.ID)
	}
	actions := p.Actions()
	switch {
	case len(actions) == 0:
		return fault.New(fault.Conflict, "Problem %d takes no answer. It ends by itself when what it is about is over.", p.ID)
	case !slices.Contains(actions, action):
		return fault.Invalid("action", "must be one of "+strings.Join(actions, ", ")+".")
	}
	return nil
}

// PowerCutFacts are those of PowerCut.
type PowerCutFacts struct {
	// StoppedAt is when the job was at work for the last time, to the minute, and SafeUntil the
	// time of the last index on the tape that it knows of. Everything that was written before
	// that is on the tape.
	StoppedAt time.Time `json:"stopped_at"`
	SafeUntil time.Time `json:"safe_until"`
}

// SourceFacts are those of Source.
type SourceFacts struct {
	Path string `json:"path"` // the folder, as the user knows it
	Why  string `json:"why"`  // in a sentence or two
	// Items is how many items the job has now, and ItemsLeft how many of them it has not
	// written.
	Items     int64 `json:"items"`
	ItemsLeft int64 `json:"items_left"`
	// The job tries again every RetryEvery until RetryFor has passed since the problem began.
	RetryEvery time.Duration `json:"retry_every"`
	RetryFor   time.Duration `json:"retry_for"`
}

// WrittenFacts are those of WriteError, VerifyFailed and TapeUnreadable.
type WrittenFacts struct {
	Volume int `json:"volume"`
	// Bytes and Files were read back and are right.
	Bytes int64 `json:"bytes"`
	Files int64 `json:"files"`
}

// OnlyCopyFacts are those of OnlyCopy.
type OnlyCopyFacts struct {
	// Files and Bytes count on the tape and exist nowhere else for certain. They are as the job has found them.
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
	// Unsure is how many of these files are only in the number because of a doubt: the NAS or another tape should
	// have them, but the last scan could not look there, or the other tape must be checked itself.
	Unsure int64 `json:"unsure"`
	// Unknown means that the tape can have files that the catalog does not know.
	Unknown bool `json:"unknown,omitempty"`
	// Chain means that the tape has snapshots, so the next one is a full copy if the job takes a blank tape.
	Chain bool `json:"chain,omitempty"`
	// Adds means that the tape is full and gets what it lacks, so there is no blank tape to take instead.
	Adds bool `json:"adds,omitempty"`
}

// Actions returns the answers that a question with these facts takes.
func (f OnlyCopyFacts) Actions() []string {
	if f.Adds {
		return []string{Continue}
	}
	return OnlyCopy.Actions()
}

// CheckFacts are those of TapeCheck. They are as the last check has found them. What is true
// now can be read with catalog.Unreadable.
type CheckFacts struct {
	Files      int64 `json:"files"` // on the tape
	Unreadable int64 `json:"unreadable"`
	// Each of them is in one of these: the NAS has it, or otherwise another tape, or nothing
	// else has it.
	OnNAS   int64 `json:"on_nas"`
	OnTapes int64 `json:"on_tapes"`
	Lost    int64 `json:"lost"`
	// CopyPlace is the name of the place of those tapes, or "" if there are none, if they are
	// at several places, or if nobody has said where they are.
	CopyPlace string `json:"copy_place"`
	// Description means that the tape does not describe itself any more as it did: something
	// in /_tapeshelf/ cannot be read. That can be so without an unreadable file.
	Description bool `json:"description"`
	// Unlisted means that the tape has files which the catalog does not know and which the check
	// could not read. Nobody has a list of them.
	Unlisted bool `json:"unlisted,omitempty"`
}

// NoEndFacts are those of TapeNoEnd. The numbers are those of now: package library counts again when a scan or
// a job can have changed them.
type NoEndFacts struct {
	FoundAt time.Time `json:"found_at"` // when somebody noticed that the end is missing
	// Counted says that the numbers are there. They take too long for the transaction that opens the problem.
	Counted bool `json:"counted"`
	// Files and Bytes are on the tape, as far as the catalog knows. Each file is in one of these: the NAS has
	// it, or otherwise another tape that counts, or nothing else has it.
	Files        int64 `json:"files"`
	Bytes        int64 `json:"bytes"`
	OnNASFiles   int64 `json:"on_nas_files"`
	OnNASBytes   int64 `json:"on_nas_bytes"`
	OnTapesFiles int64 `json:"on_tapes_files"`
	OnTapesBytes int64 `json:"on_tapes_bytes"`
	OnlyFiles    int64 `json:"only_files"`
	OnlyBytes    int64 `json:"only_bytes"`
	// NotSeenFiles and NotSeenBytes are those on the NAS that no scan has seen there since the catalog came
	// back from the tapes.
	NotSeenFiles int64 `json:"not_seen_files,omitempty"`
	NotSeenBytes int64 `json:"not_seen_bytes,omitempty"`
	// Unknown means that the tape can have files that the catalog does not know.
	Unknown bool `json:"unknown,omitempty"`
	// Only has the files that nothing else has, so that somebody can restore just these. It is empty if there
	// are more than NoEndListed.
	Only []FileVersion `json:"only,omitempty"`
}

// NoEndListed is how many files NoEndFacts.Only has at most. The page Find and restore takes no more at once.
const NoEndListed = 100

// FileVersion is a version of a file, by their numbers in the catalog.
type FileVersion struct {
	File    int64 `json:"file"`
	Version int64 `json:"version"`
}

// DirtyFacts are those of DriveDirty.
type DirtyFacts struct {
	// Expired means that the last cleaning cartridge was used up.
	Expired bool `json:"expired"`
}

// GoneFacts are those of DriveGone.
type GoneFacts struct {
	Times int `json:"times"`
	// Ended is how often of these only LTFS had ended, which is no fault of the drive.
	Ended int `json:"ended,omitempty"`
}
