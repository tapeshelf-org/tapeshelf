package copy

// The page with the snapshots of a collection.
const (
	Snapshots     = "Snapshots"
	SnapshotsTake = "Take a snapshot now"
	SnapshotsNone = "No snapshot is complete yet"
	// SnapshotsFirst is for a collection whose first snapshot has not begun.
	SnapshotsFirst     = "The first one is a full copy on a tape of its own."
	SnapshotsFirstRuns = "The first one is a full copy. It appears here when it was written and read back."
	SnapshotsJobs      = "Open Jobs"
)

// SnapshotsIntro explains the collection. every is "every 3 months".
func SnapshotsIntro(every string, full bool) string {
	if full {
		return "Snapshot collection, frozen " + every + ". Every snapshot is a full copy of all folders."
	}
	return "Snapshot collection, frozen " + every + ". Each tape starts with one full copy; later snapshots add only what changed, on the same tape."
}

// SnapshotsEvery is how often a snapshot is taken: "every 3 months".
func SnapshotsEvery(months string, one bool) string {
	if one {
		return "every month"
	}
	return "every " + months + " months"
}

// A chain: all snapshots on one tape.
const (
	SnapshotsFull    = "Full"
	SnapshotsChanges = "Changes"
	// SnapshotsEverything and SnapshotsNothing are what a full copy has in the columns
	// for the changes.
	SnapshotsEverything = "everything"
	SnapshotsNothing    = "–"
	SnapshotsTakenAt    = "Snapshot"
	SnapshotsKind       = "Kind"
	SnapshotsWritten    = "Written"
	SnapshotsChanged    = "Changed"
	SnapshotsDeleted    = "Deleted"
	SnapshotsState      = "Folder state"
	SnapshotsRestore    = "Restore"
)

func SnapshotsOn(tape string) string { return "Snapshots on " + tape }

func SnapshotsRowChanged(changed, added string) string {
	return changed + " changed · " + added + " new"
}

// SnapshotsLeftOut comes after the number of files that a snapshot has.
func SnapshotsLeftOut(files string) string    { return ", without " + files + " that changed meanwhile" }
func SnapshotsRowDeleted(files string) string { return files + " deleted" }

// SnapshotsUsed is how full a tape is and where it is: "0.38 of 1.5 TB · at Home".
func SnapshotsUsed(used, place string) string { return used + " · at " + place }

// SnapshotsOneFull and the three after it are the entries of the legend.
func SnapshotsOneFull(day, size string) string { return "Full copy, " + day + " · " + size }
func SnapshotsFulls(days, size string) string {
	return "Full copies, " + days + " · about " + size + " each"
}
func SnapshotsOneChange(day, size string) string { return "Changes, " + day + " · " + size }
func SnapshotsAllChanges(days, size string) string {
	return "Changes, " + days + " · about " + size + " each"
}
func SnapshotsNext(day, in string) string { return "Next: " + day + ", " + in }

// SnapshotsNextPart is the place that the next one takes on the tape.
func SnapshotsNextPart(day, size string) string { return "Next, " + day + " · about " + size }

func SnapshotsTwoDays(first, second string) string { return first + " and " + second }

// SnapshotsDays is for more than two.
func SnapshotsDays(n, first, last string) string { return n + " from " + first + " to " + last }

// SnapshotsRoom says how long the tape lasts.
func SnapshotsRoom(more, time string) string {
	return "At this pace there's room for about " + more + ", roughly " + time + ". When the next one wouldn't fit, tapeshelf starts"
}

// SnapshotsMuchRoom has the number that the room is larger than.
func SnapshotsMuchRoom(more string) string {
	return "At this pace there's room for more than " + more + " more snapshots. When the next one wouldn't fit, tapeshelf starts"
}

const SnapshotsNoRoom = "The next snapshot does not fit on this tape any more. For it, tapeshelf starts"

// SnapshotsNewTape is the end of both, after the name of the next volume.
const SnapshotsNewTape = "with a fresh full copy, so a chain never spans two tapes."

// The form for a restore.
const (
	SnapshotsAsOf       = "Restore as of"
	SnapshotsWhat       = "What"
	SnapshotsTo         = "To"
	SnapshotsToDefault  = "/storage/restore/"
	SnapshotsRestoreHow = "Files are picked from the full copy and the later changes as needed, all from one tape. " +
		"Folders come back exactly as they were on that day, without files deleted before it."
)

func SnapshotsOnTape(day, tape string) string   { return day + " · " + tape }
func SnapshotsRestoreInsert(tape string) string { return "Restore · insert " + tape }

// The settings of the collection, which are changed on its own page.
const (
	SnapshotsSettings     = "Settings"
	SnapshotsChange       = "Change"
	SnapshotsFolders      = "Folders"
	SnapshotsHowOften     = "How often"
	SnapshotsWrite        = "Write"
	SnapshotsOnlyChanges  = "only changes"
	SnapshotsFullEach     = "a full copy every time"
	SnapshotsCopies       = "Copies"
	SnapshotsBefore       = "Run before each"
	SnapshotsNoCommand    = "nothing"
	SnapshotsSecondChain  = "every snapshot is also written to a second chain"
	SnapshotsKept         = "A full tape is kept. It is history that you can still open in 10 years."
	SnapshotsOneTape      = "One tape holds the whole chain"
	SnapshotsHowFound     = "How changes are found"
	SnapshotsHowFoundText = "Each snapshot stores a full list of all folders at that moment. Files with the same content are not written again, even if they were renamed or moved. " +
		"Anything that changes while it is read, like a live database, should be dumped first by a command that runs before each snapshot."
)

func SnapshotsOneCopy(place string) string { return "1 · only at " + place }
func SnapshotsMoreCopies(copies, places string) string {
	return copies + " · also at " + places
}

// SnapshotsIfLost warns about a chain without a copy. place is where a second one could
// be, or "".
func SnapshotsIfLost(tape, snapshots string, one bool, place string) string {
	lost := "all " + snapshots + " snapshots go with it"
	if one {
		lost = "its snapshot goes with it"
	}
	where := ""
	if place != "" {
		where = " that lives at " + place
	}
	return "If " + tape + " breaks, " + lost + ". Your NAS still has today's files, so you'd lose history, not your work. " +
		"Set Copies to 2, and " + SnapshotsSecondChain + where + "."
}
