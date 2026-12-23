package copy

// The page with the snapshots of a collection.
const (
	Snapshots      = "Snapshots"
	SnapshotsTake  = "Take a snapshot now"
	SnapshotsNone  = "No snapshot is complete yet"
	SnapshotsFirst = "The first one is a full copy on a tape of its own. It is added by itself, or with the button above."
)

// What keeps the next snapshot away, or what it waits for.
const (
	SnapshotsJob         = "A snapshot is on its way"
	SnapshotsJobNote     = "It appears here when it was written and read back. Until then, no other one can be taken."
	SnapshotsJobQueued   = "In the queue"
	SnapshotsJobs        = "Open Jobs"
	SnapshotsInsert      = "Insert the tape"
	SnapshotsStopped     = "This collection is stopped"
	SnapshotsStoppedNote = "No snapshot is taken until it is active again. What is on tape stays, and you can restore it."
	SnapshotsOpenSetting = "Open its settings"
	SnapshotsLater       = "This collection is kept for later"
	SnapshotsLaterNote   = "No snapshot is taken by itself. Take one now, and the collection starts with it."
	SnapshotsNoFiles     = "There is nothing to take a snapshot of"
	SnapshotsNoFilesNote = "No scan has found a file in its folders so far."
	SnapshotsUnseen      = "The next snapshot waits for the NAS"
	SnapshotsNotYet      = "The first snapshot"
	SnapshotsSkipped     = "One snapshot was skipped"
)

// SnapshotsUnseenNote is for a folder after the catalog came back from the tapes.
func SnapshotsUnseenNote(folder string) string {
	return "The catalog came back from the tapes, and no scan has found the files of " + folder + " since. As soon as one finds most of them, the snapshots go on. Those on tape are not affected."
}

// SnapshotsSkippedNote is about a turn that has passed, or is to come and was taken out of the
// queue.
func SnapshotsSkippedNote(day string, toCome bool) string {
	if toCome {
		return "The one of " + day + " was taken out of the queue. The schedule goes on after it."
	}
	return "On " + day + ", a job ended without a snapshot: it was cancelled or has failed. Jobs says why. The schedule goes on from that day."
}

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

func SnapshotsRowChanged(files string) string { return files + " changed" }
func SnapshotsRowNew(files string) string     { return files + " new" }

// SnapshotsOnDay and SnapshotsByDay are for somebody who hears a number without its row: "22,240
// files on Sep 30, 2026" and "88 deleted by Sep 30, 2026".
func SnapshotsOnDay(day string) string { return "on " + day }
func SnapshotsByDay(day string) string { return "by " + day }

// SnapshotsWithout are files that were there when a snapshot was taken, but are not in it.
func SnapshotsWithout(files string) string {
	return "without " + files + " that changed meanwhile or could not be read"
}

// SnapshotsLeftOut comes after the number of files that a snapshot has.
func SnapshotsLeftOut(files string) string {
	return ", without " + files + " that changed meanwhile or could not be read"
}
func SnapshotsRowDeleted(files string) string { return files + " deleted" }

// What became of the tape of a chain.
const (
	SnapshotsTapeLost    = "Nobody knows where this tape is. What other tapes have of its snapshots can still come back, and everything if it is found."
	SnapshotsTapeDamaged = "This tape cannot be read completely. What other tapes have of its snapshots can still come back, and what only this one has after a question, as far as it can be read."
	SnapshotsTapeGone    = "This tape is not in use any more. What other tapes have of its snapshots can still come back."
	SnapshotsTapeStandby = "It has not taken the place of the old tape yet, and a restore asks for that."
	SnapshotsTapeMoved   = "Another tape has taken the place of this one, and a restore asks for that."
	SnapshotsTapeSuspect = "Something on this tape could not be written or read. Let a check read all of it before you rely on it."
)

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

// SnapshotsSameDay is for several on one day.
func SnapshotsSameDay(n, day string) string { return n + " on " + day }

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

const (
	SnapshotsNoRoom = "The next snapshot does not fit on this tape any more. For it, tapeshelf starts"
	SnapshotsNoMore = "Nothing more is written to this tape. For the next snapshot, tapeshelf starts"
)

// SnapshotsNewTape is the end of both, after the name of the next volume.
const SnapshotsNewTape = "with a fresh full copy, so a chain never spans two tapes."

// The form for a restore.
const (
	SnapshotsAsOf       = "Restore as of"
	SnapshotsWhat       = "What"
	SnapshotsShow       = "Show what comes back"
	SnapshotsRestoreHow = "Files are picked from the full copy and the later changes as needed. " +
		"Folders come back exactly as they were at that moment, without files deleted before it, into a folder of their own."
	SnapshotsPlan     = "What comes back"
	SnapshotsChecking = "Looking up every file of the snapshot…"
	SnapshotsOneFile  = "Looking for a single file, also one that you have deleted?"
	SnapshotsFind     = "Search everything that was ever on tape"
	SnapshotsLists    = "The numbers in the table lead to the files themselves: what was new, changed or deleted, and the folders as they were."
	SnapshotsOthers   = "Choose single files, or another place for them"
	SnapshotsInto     = "It goes into a folder of its own:"
	SnapshotsStays    = "Your folders stay as they are. Nothing in them is changed or overwritten; you move the files yourself."
)

// SnapshotsAll is the choice of everything in a collection.
const SnapshotsAll = "Everything in the collection"

func SnapshotsOnTape(day, tape string) string { return day + " · " + tape }

// SnapshotsAllAsOf and SnapshotsFolderAsOf are the titles of a plan.
func SnapshotsAllAsOf(at string) string            { return "Everything as it was on " + at }
func SnapshotsFolderAsOf(folder, at string) string { return folder + " as it was on " + at }

// SnapshotsRestoreInsert is the button for a restore that needs tapes that are in no drive.
// second is "" for one tape.
func SnapshotsRestoreInsert(first, second string) string {
	if second == "" {
		return "Restore · insert " + first
	}
	return "Restore · insert " + first + ", then " + second
}

// SnapshotsRestoreMany is the same for more than two.
func SnapshotsRestoreMany(tapes string) string { return "Restore · insert " + tapes + " tapes" }

// SnapshotsNearest says that there is no snapshot of the time in the address.
func SnapshotsNearest(at string) string {
	return "Nothing was taken at " + at + ". The last snapshot before it is chosen."
}
func SnapshotsTooEarly(at string) string {
	return "The first snapshot was taken after " + at + ", so nothing can come back from then."
}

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
	SnapshotsNextDate     = "Next"
	SnapshotsNoNext       = "none is scheduled"
	SnapshotsNextAfter    = "counted from the one on its way"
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

// SnapshotsOnlyOne is for a collection that wants more copies than it has.
// due means that the newest snapshot is still to be written there.
func SnapshotsOnlyOne(copies string, due bool) string {
	if due {
		return copies + " · the second one is not on tape yet"
	}
	return copies + " · the second one begins with the next snapshot"
}

// The other chains of a collection that keeps 2 or 3 copies.
const (
	SnapshotsCopyJob     = "The last snapshot goes on a second tape"
	SnapshotsCopyJobNote = "The snapshot counts already. The second copy is written from the NAS too, so a file that has changed since is missing in it."
)

func SnapshotsCopy(copy string) string { return "copy " + copy }

func SnapshotsCopyMissing(copy string) string {
	return "The last snapshot has no copy " + copy + " yet"
}

// SnapshotsCopyMissingNote has the same reason as the page Jobs.
func SnapshotsCopyMissingNote(why string) string {
	return "The snapshot counts all the same. Why there is no job for the copy: " + why + "."
}

// SnapshotsLacks comes after the number of files that another chain has of a snapshot.
func SnapshotsLacks(files string) string {
	return ", without " + files + " that had changed by then"
}

const SnapshotsSomeOneTape = "Some snapshots are on one tape only"

func SnapshotsOnlyOn(tapes, snapshots string) string {
	return "This is true for " + snapshots + ", on " + tapes + ". Another copy gets only the newest snapshot at the time, so older ones never go there. Your NAS still has today's files."
}

// SnapshotsIfLost warns about a chain without a copy.
func SnapshotsIfLost(tape, snapshots string, one bool) string {
	lost := "all " + snapshots + " snapshots go with it"
	if one {
		lost = "its snapshot goes with it"
	}
	return "If " + tape + " breaks, " + lost + ". Your NAS still has today's files, so you'd lose history, not your work. " +
		"With 2 copies in the settings, each new snapshot also goes on a second tape for another place."
}
