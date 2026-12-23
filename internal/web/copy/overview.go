package copy

// The page Overview. In every list of facts below, a "·" separates them.

// The line under the title.
const OverviewScanning = "reading the storage folder now"

func OverviewSynced(at string) string { return "catalog synced " + at }

const OverviewNeverSynced = "the storage folder was not read yet"

// The search.
const (
	OverviewFind       = "Find"
	OverviewFindLabel  = "Find a file on your tapes"
	OverviewFindSample = "Find a file to restore…"
)

// The banner for a new drive.
const (
	OverviewNewDrive        = "New drive"
	OverviewNewDriveSee     = "See what changes"
	OverviewNewDriveSwap    = "It replaces the old drive"
	OverviewNewDriveSwapAll = "It replaces the old drives"
	OverviewNewDriveLater   = "Later"
	OverviewNewDriveSerial  = "Serial"
)

// OverviewNewDriveFound has the model with its maker, and the generation.
func OverviewNewDriveFound(model, generation string) string {
	return "New drive found: " + model + " · " + generation
}

// OverviewNewDriveBeside has the generations of the other drives, or "".
func OverviewNewDriveBeside(generations string, several bool) string {
	switch {
	case generations == "":
		return "connected."
	case several:
		return "connected next to your " + generations + " drives."
	}
	return "connected next to your " + generations + " drive."
}

// What a new drive can do with the tapes of a generation.

func OverviewDriveWrites(generation string) string {
	return "It reads your " + generation + " tapes and can add to them."
}

func OverviewDriveReads(generation string) string {
	return "It reads all your " + generation + " tapes but can't add to them, so a few collections will change how they grow."
}

func OverviewDriveCannotRead(generation string) string {
	return "It can't read your " + generation + " tapes, so keep a drive that does for as long as you need them."
}

// The tiles.
const (
	OverviewSummary = "Summary" // read out by screen readers

	OverviewOnTape         = "On tape"
	OverviewOnTapeNone     = "Nothing yet"
	OverviewOnTapeBegun    = "the first tape has begun"
	OverviewOnTapeNoTape   = "the first tape is still to come"
	OverviewWaiting        = "Waiting to be written"
	OverviewWaitingNone    = "Nothing"
	OverviewWaitingAllDone = "everything in your collections is on tape"
	OverviewWaitingNowhere = "there are no collections yet"
	OverviewOneCopy        = "Only one copy"
	OverviewOneCopyNone    = "None"
	OverviewOneCopyAll     = "every volume has a second copy"
	OverviewOneCopyEmpty   = "–"
	OverviewBlank          = "Blank tapes"
)

// OverviewCopies has the number of copies, and the place if all are in the same one.
func OverviewCopies(copies, place string) string {
	if place != "" {
		return "plus " + copies + " at " + place
	}
	return "plus " + copies
}

// OverviewWaitingLater is for the time when nothing waits, and not everything is on tape.
func OverviewWaitingLater(size string) string { return size + " stays off tape for now" }

func OverviewWaitingIn(collections string) string { return "in " + collections }
func OverviewNewVolumes(volumes string) string    { return volumes + " queued" }

// OverviewOneCopyOf is "7 of 9 volumes".
func OverviewOneCopyOf(some, all string) string { return some + " of " + all }

func OverviewShouldHaveMore(n string) string {
	return n + " of them in collections that keep more"
}

func OverviewOnePlace(size string) string { return size + " has every copy in one place" }

// OverviewPlanned says how many of the blank tapes the queue needs. all means that no
// tape is left over.
// OverviewBlankInDrive stands beside a number of blank tapes that has too few.
func OverviewBlankInDrive(n string, one bool) string {
	if one {
		return "1 is in a drive"
	}
	return n + " are in drives"
}

func OverviewPlanned(n string, all bool) string {
	if all {
		return "all " + n + " planned"
	}
	return n + " planned"
}

const (
	OverviewPlannedNone   = "none planned"
	OverviewNotCounted    = "–"
	OverviewNobodyCounted = "not counted yet"
)

func OverviewTapesNeeded(n string) string { return n + " needed" }

func OverviewBuyMore(n string) string { return "buy " + n + " more" }

// OverviewForSpare follows OverviewBuyMore if that is for nothing else.
const OverviewForSpare = "to spare"

// OverviewBuyMoreFor has the name of the only volume that lacks a copy.
func OverviewBuyMoreFor(n, volume string) string {
	return OverviewBuyMore(n) + " for the copy of " + volume
}

// The list of collections.
const (
	OverviewCollectionsNote = "Each row is one collection and its tapes, newest volume on the right"
	OverviewManage          = "Manage collections"
	OverviewCollectionsNone = "There are no collections yet. A collection says which folders go to tape together."
	OverviewVolumes         = "Volumes" // read out by screen readers
	OverviewNew             = "new"
	OverviewEveryMonth      = "every month"
)

func OverviewVolumesOf(collection string) string { return OverviewVolumes + " of " + collection }
func OverviewEvery(months string) string         { return "every " + months }
func OverviewKeeps(copies string) string         { return "keeps " + copies }

// The kinds of collections.
const (
	OverviewArchive  = "Archive"
	OverviewPhotos   = "Photos"
	OverviewSnapshot = "Snapshot"
)

// A volume.
const (
	OverviewInDrive = "in drive"
	OverviewIsFull  = "full"
	OverviewIsOpen  = "open"
	OverviewIsLost  = "lost"
	OverviewIsLeft  = "left on an old tape" // after its size: the newer tape does not count any more

	// Of a tape on which nothing counts yet.
	OverviewIsWritten = "being written"
	OverviewIsEmpty   = "nothing on it yet"

	// How many snapshots a tape has, short, because a volume has little room.
	OverviewSnap  = "snap"
	OverviewSnaps = "snaps"
)

func OverviewVolume(number string) string          { return "Vol. " + number }
func OverviewFull(percent string) string           { return percent + "% full" }
func OverviewVolumeQueued(tape string) string      { return "queued · " + tape }
func OverviewVolumeStartsAt(size string) string    { return "starts at " + size }
func OverviewCopiesShort(have, want string) string { return have + "/" + want }

// OverviewCopiesOf is "1 of 2 copies".
func OverviewCopiesOf(have, want string) string { return have + " of " + want }

// How far the previews of a Photos collection are that waits to be written.
func OverviewPreviewsMaking(percent string) string {
	return "previews are being made now, " + percent + "%"
}
func OverviewPreviewsAfter(percent, job string) string {
	return "previews are " + percent + "% made, the rest after job #" + job
}

const (
	OverviewCopyWhenFull = "the others are made from a full tape"
	OverviewCopyQueued   = "the next one is queued"
	OverviewCopyMaking   = "the next one is being made"
)

// What a collection is doing. The first ones are the steps of a job.
const (
	OverviewAsking      = "Asking the exporter"
	OverviewPreparing   = "Preparing"
	OverviewFormatting  = "Formatting"
	OverviewReading     = "Reading"
	OverviewWriting     = "Writing"
	OverviewReadingBack = "Reading back"
	OverviewFinishing   = "Finishing"
	OverviewCleaning    = "Cleaning"

	OverviewThenReadBack = ", then read-back"
	OverviewNothingToAdd = "Nothing to add"
	OverviewNoChanges    = "Nothing changed"
	OverviewQueuedNext   = "Queued · next"
	OverviewInTurn       = "waits for its turn"
	OverviewNoSnapshot   = "no snapshot is scheduled"
	// OverviewFirstSnapshot is for a collection without a tape, whose first one has no date.
	OverviewFirstSnapshot = "there is no snapshot yet"
	OverviewLaterSnapshot = "no snapshot is taken until you start it"
	OverviewStopped       = "Stopped"
	OverviewStoppedNote   = "nothing more is written; the tapes stay"
	OverviewLater         = "Later"
)

// OverviewNow is "Writing now".
func OverviewNow(step string) string { return step + " now" }

// OverviewAt adds how much is done: "Writing now · 62%".
func OverviewAt(state, percent string) string { return state + " · " + percent }

func OverviewToAdd(size string) string        { return size + " to add" }
func OverviewChanged(size string) string      { return size + " changed" }
func OverviewQueuedAs(position string) string { return "Queued · " + position }
func OverviewStartsAfter(collection string) string {
	return "starts when " + collection + " is done"
}
func OverviewOverThreshold(size string) string {
	return "over the " + size + " threshold, so queued"
}
func OverviewBelowThreshold(size, missing string) string {
	return "waits for " + size + " · " + missing + " to go"
}
func OverviewNextSnapshot(day, in string) string {
	return "next snapshot " + day + ", " + in
}

// What is said about the copies of a collection. The names are of volumes.
func OverviewOneCopyQueued(volume string) string { return volume + " copy queued" }
func OverviewCopiesQueued(n string) string       { return n + " queued" }
func OverviewOneCopyMissing(volume, copy string) string {
	return volume + " still needs copy " + copy
}
func OverviewCopiesMissing(n string) string { return n + " still missing" }

// Copies that no job makes because there is no blank tape for them.
func OverviewOneCopyBlank(volume string) string { return volume + " copy waits for a blank tape" }
func OverviewCopiesBlank(n string) string       { return n + " wait for blank tapes" }

// The buttons of a collection.
const (
	OverviewOpenJob     = "Open job"
	OverviewInsertTape  = "Insert the tape"
	OverviewAddToQueue  = "Add to queue"
	OverviewSnapshotNow = "Snapshot now"
)

// The folders that nobody has decided about.
const (
	OverviewUndecided = "Folders without a collection" // read out by screen readers
	OverviewDecide    = "Decide"
)

// OverviewUndecidedOne is "1 folder in /storage isn't in any collection". storage is "" if
// nobody knows it.
func OverviewUndecidedOne(folders, storage string) string {
	return inStorage(folders, storage) + " isn't in any collection"
}
func OverviewUndecidedMany(folders, storage string) string {
	return inStorage(folders, storage) + " aren't in any collection"
}

func inStorage(folders, storage string) string {
	if storage == "" {
		return folders
	}
	return folders + " in " + storage
}
func OverviewAndMore(n string) string { return n + " more" }

// The drives.
const (
	OverviewDrive        = "Drive"
	OverviewDrives       = "Drives"
	OverviewManageDrives = "Manage"
	OverviewOpenJobs     = "Open Jobs"
	OverviewNotSetUp     = "not set up yet"
	OverviewDriveEmpty   = "Empty"
	OverviewReplaced     = "gets no jobs"
)

// OverviewDriveModel is the name of the only drive: "HP Ultrium 3000 · LTO-5".
func OverviewDriveModel(name, generation string) string { return name + " · " + generation }

// OverviewDriveJob is the job of a drive: "job #57".
func OverviewDriveJob(number string) string { return "job #" + number }

// Next up.
const (
	OverviewNextUp     = "Next up"
	OverviewNextNone   = "No tape is needed, and nothing has to be bought."
	OverviewNotified   = "You'll get a notification."
	OverviewAdvice     = "Tape is your long-term layer. Files you change every day also need a daily backup on a disk or in the cloud: tape is too slow for that."
	OverviewAllInJobs  = "Open Jobs"
	OverviewCopyNow    = "Copy the tape"
	OverviewOneBlank   = "a blank tape"
	OverviewOtherBlank = "another blank tape"
)

// OverviewNextTapes says which tapes to insert. when is an estimate such as "about 15
// min", or "" if nobody can say. It counts from now for the first one, and from the one
// before for the others.
func OverviewNextTapes(tapes, when string, first, due bool) string {
	switch {
	case due:
		return "Now: insert " + tapes
	case first && when != "":
		return "In " + when + ": insert " + tapes
	case first:
		return "Next: insert " + tapes
	case when != "":
		return "Then, " + when + " later: " + tapes
	}
	return "Then: " + tapes
}

func OverviewTapeAnd(tape, other string) string { return tape + " and " + other }

// OverviewBecomes has the number that a blank tape gets, and what is written to it.
func OverviewBecomes(tape, what string) string { return "it becomes " + tape + ", " + what }

func OverviewCopyOf(copy, volume string) string { return "copy " + copy + " of " + volume }
func OverviewForTrip(day string) string         { return "for the trip on " + day }
func OverviewMoreTapes(n string) string         { return n + " after that." }

func OverviewBuy(tapes string) string { return "Buy " + tapes }

// OverviewNeeds is why one tape is missing.
func OverviewNeeds(volume, copy string) string { return volume + " still needs its copy " + copy }

// OverviewBuyWhy is why several are. needs has the next two texts and "2 copies are missing",
// as far as they apply, and have is the number of tapes on the shelf.
func OverviewBuyWhy(needs, have string) string { return needs + ", and you have " + have }

func OverviewQueueNeeds(n string) string { return "the queue needs " + n }

// OverviewWaitingNeeds is about what waits and has no job yet. more means that it comes after
// what the queue needs.
func OverviewWaitingNeeds(n string, more bool) string {
	if more {
		n += " more"
	}
	return "what waits needs " + n
}

const OverviewWithSpare = "one is to spare"

// What to say while nobody has counted the blank tapes.
const (
	OverviewCountThem = "Count your blank tapes"
	OverviewCountNow  = "Enter the number"
)

func OverviewCountWhy(tapes string) string {
	return tapes + " will be needed, and tapeshelf can't say whether you have enough"
}

func OverviewMissingCopy(volume, copy string) string {
	return "Copy " + copy + " of " + volume + " is missing"
}
func OverviewMakeCopy(copy, volume string) string { return "Make copy " + copy + " of " + volume }
func OverviewCheck(volume string) string          { return "Check " + volume }
func OverviewLastRead(tape, day string) string {
	return tape + " was last read back on " + day
}
func OverviewSuspect(tape string) string {
	return "something on " + tape + " could not be written or read"
}

// OverviewAway is added to these three.
func OverviewAway(place string) string { return ", and it is at " + place }

// OverviewCannotRead takes its place, because then nobody has to fetch the tape.
const OverviewCannotRead = ", and no drive here can read it"

func OverviewNeverRead(tape, day string) string {
	return tape + " was not read back since it was formatted on " + day
}
