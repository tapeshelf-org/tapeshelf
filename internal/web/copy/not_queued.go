package copy

// What is not queued yet: on the page Jobs, and where a collection says what it waits for.
const (
	NotQueued     = "Not queued yet"
	NotQueuedNote = "a job that writes is added by itself as soon as nothing is in the way"

	NotQueuedStart = "Start now anyway"
	NotQueuedAdd   = "Add to queue"
)

// Why not, in a few words, and in a sentence that says what changes it.
const (
	NotQueuedSoon       = "in a moment"
	NotQueuedSoonNote   = "enough is waiting, so its job is about to be added"
	NotQueuedStopped    = "stopped"
	NotQueuedStopNote   = "nothing more is written until it is active again, and its tapes stay"
	NotQueuedLater      = "later"
	NotQueuedLaterNote  = "no tape is planned until you start it"
	NotQueuedUnticked   = "nothing new is ticked, so nothing is written"
	NotQueuedBegun      = "ready to start"
	NotQueuedBegunNote  = "you start the first job yourself; later ones are added by themselves"
	NotQueuedScan       = "waits for a scan"
	NotQueuedScanNote   = "only a scan that gets to its end tells new files from files that were moved"
	NotQueuedNAS        = "waits for the NAS"
	NotQueuedNASNote    = "the catalog came back from the tapes, and no scan has found the files of this collection since"
	NotQueuedBlank      = "needs a blank tape"
	NotQueuedBlankNote  = "waits until you have a blank tape that isn't planned"
	NotQueuedDrive      = "needs a drive"
	NotQueuedDriveNote  = "no drive here can write a new tape for it"
	NotQueuedLarge      = "too large"
	NotQueuedMoving     = "moves to new tapes"
	NotQueuedMovingNote = "waits until the new tapes have taken the place of the old ones"
	NotQueuedLargeNote  = "its items don't fit on a tape; a larger item depth makes smaller ones"
	NotQueuedCancelled  = "job cancelled"
	NotQueuedFailed     = "job failed"
	NotQueuedNotWritten = "nothing written"
	NotQueuedNotReached = "folder not reached"
)

// NotQueuedMissing says how much more has to wait.
func NotQueuedMissing(size string) string { return size + " to go" }

func NotQueuedStartsAt(size string) string { return "waits for " + size }

// NotQueuedWaits is the name of a collection with what waits in it, or what is for later.
func NotQueuedWaits(collection, size string) string { return collection + " · " + size }

// What has become of the last job, which does not come back by itself.

func NotQueuedCancelledNote(job string) string {
	return "job #" + job + " was cancelled, so it doesn't come back by itself"
}
func NotQueuedFailedNote(job string) string {
	return "job #" + job + " failed, so it isn't tried again by itself"
}
func NotQueuedNotWrittenNote(job string) string {
	return "job #" + job + " could write nothing of what waits, so it isn't tried again by itself"
}
func NotQueuedNotReachedNote(job string) string {
	return "job #" + job + " was finished without the files that it couldn't reach, so they wait until you add them"
}

// The copies that are missing.

const (
	NotQueuedCopySoon    = "the volume is full, so its job is about to be added"
	NotQueuedCopyStopped = "no copy of it is made by itself until it is active again"
	NotQueuedStaging     = "needs room"
)

func NotQueuedCopy(copy, volume string) string   { return "Copy " + copy + " of " + volume }
func NotQueuedBecomes(copy, tape string) string  { return copy + " → " + tape }
func NotQueuedKeeps(collection, n string) string { return collection + " keeps " + n }
func NotQueuedCopyDrive(tape string) string {
	return "no drive here can read " + tape + " and write its copy"
}
func NotQueuedCopyLarge(tape string) string {
	return tape + " has more on it than a new tape has room for"
}
func NotQueuedCopySuspect(tape string) string {
	return "waits until a check finds nothing wrong with " + tape
}

// NotQueuedStagingNote is about the folder through which the files go.
func NotQueuedStagingNote(needed, free string) string {
	return "the staging folder needs " + needed + " free and has " + free
}

// NotQueuedChain is the copy of the newest snapshot that is missing. day is when it was taken.
func NotQueuedChain(collection, copy, day string) string {
	return collection + ": copy " + copy + " of the snapshot of " + day
}

// The reasons that only such a copy has, or that mean something else for it.
const (
	NotQueuedChainSoon = "the first copy is on tape, so its job is about to be added"
	NotQueuedChainSize = "the snapshot has more than a new tape has room for"
	NotQueuedAwayPill  = "tape is away"
)

func NotQueuedChainAway(tape, place string, travels bool) string {
	return tape + " is " + ChainAway(place, travels) + ", and the job is added when it is back"
}
func NotQueuedFor(place string) string { return "for " + place }

// The checks of tapes. tapeshelf never adds one by itself, because somebody has to insert the
// tape.

const (
	NotQueuedDue         = "due"
	NotQueuedSuspect     = "suspect"
	NotQueuedSuspectNote = "something on it could not be written or read"
)

// NotQueuedDueNote has when the tape was read back the last time, or formatted if it never was.
func NotQueuedDueNote(day string, read bool) string {
	if !read {
		return "not read back since it was formatted on " + day
	}
	return "last read back on " + day
}

// NotQueuedEvery says how often a tape is read back: interval is NotQueuedYearly,
// NotQueuedMonthly, NotQueuedYears or NotQueuedMonths.
func NotQueuedEvery(tape, interval string) string { return "read " + tape + " back " + interval }

const (
	NotQueuedYearly  = "once a year"
	NotQueuedMonthly = "once a month"
)

func NotQueuedYears(n string) string     { return "every " + n + " years" }
func NotQueuedMonths(n string) string    { return "every " + n + " months" }
func NotQueuedTakes(time string) string  { return "about " + time }
func NotQueuedInsert(tape string) string { return "insert " + tape }
func NotQueuedCannotRead(tape string) string {
	return "no drive here can read " + tape
}
func NotQueuedAway(tape, place string) string {
	return "bring " + tape + " back from " + place + " first"
}

// NotQueuedUnless is added to these four.
func NotQueuedUnless(size string) string { return "until " + size + " more are waiting" }

// NotQueuedUnlessAny is NotQueuedUnless for a collection whose volumes begin with any amount.
const NotQueuedUnlessAny = "until something more is waiting"

// NotQueuedBlankAfter is for a copy that somebody adds while every blank tape is planned: it goes
// to the end of the queue, and the jobs before it get the blank tapes first.
func NotQueuedBlankAfter(tapes []string) string {
	if len(tapes) == 0 {
		return "queued now, it comes after the jobs in the queue, which get the blank tapes first"
	}
	return "queued now, it comes after the jobs for " + and(tapes) + ", which get the blank tapes first"
}
