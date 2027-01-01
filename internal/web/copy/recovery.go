package copy

import (
	"strconv"
	"strings"
)

// The pages about losses. Somebody who reads them is worried, so they say what is safe
// before anything else, and nothing that tapeshelf cannot know.
const (
	TapeLost    = "Mark a tape as lost or damaged"
	TapeRebuild = "Rebuild a damaged tape"
	Recovery    = "Rebuild your catalog from tapes"
)

// Where the files of a tape still are.
const (
	RecoveryNAS       = "Your NAS"
	RecoveryOtherTape = "Another tape"
	RecoveryNowhere   = "Nowhere else"
	RecoveryNone      = "none"
	// RecoveryNoneNeeded is about a copy while the NAS has every file too.
	RecoveryNoneNeeded    = "not needed"
	RecoveryStayInCatalog = "They stay in the catalog, so you know what they are."
	RecoveryNotOnNAS      = "Nothing on the NAS has the same content now."

	RecoveryEverythingElsewhere = "Every file also exists somewhere else."
	RecoveryNoFiles             = "No files are on it yet."
	RecoverySeeJob              = "See the job"
	RecoveryShowTape            = "Show the tape"
)

// RecoveryOnNAS says what the NAS has. scanned is empty if no scan has ended.
func RecoveryOnNAS(tape, scanned string) string {
	if scanned == "" {
		return "With the same content as on " + tape + ", as of the last scan."
	}
	return "With the same content as on " + tape + ", as of the scan on " + scanned + "."
}

// RecoveryCopyAt names a tape, such as "T101, copy 2 at Family house". copy is empty if the
// tape is of another volume, and place if nobody knows where it is. If the tape is on the way,
// place is where it goes.
func RecoveryCopyAt(tape, copy, place string, onTheWay bool) string {
	if copy != "" {
		tape += ", " + copy
	}
	switch {
	case onTheWay:
		tape += " " + TapesOnTheWayTo(place)
	case place != "":
		tape += " at " + place
	}
	return tape
}

func RecoveryLoading(tape string) string {
	return "Looking for every file of " + tape + " on your NAS and on the other tapes…"
}

// What can be wrong with "you still have everything".

// RecoveryNotSeen is about folders of the collection. more is how many there are besides folder.
func RecoveryNotSeen(folder string, more int) string {
	if more > 0 {
		folder += " and " + strconv.Itoa(more) + " more"
	}
	return "The last scan could not look into " + folder + ", so nobody knows whether the files there still exist on the NAS."
}

// RecoverySuspect is about other tapes that have something which the NAS does not have.
func RecoverySuspect(tapes string, several bool) string {
	if several {
		return tapes + " have to be checked themselves, so nobody knows whether everything on them can still be read."
	}
	return tapes + " has to be checked itself, so nobody knows whether everything on it can still be read."
}

// RecoveryScanNotEnded is about the number of files on the NAS.
const RecoveryScanNotEnded = "The last scan of the NAS has not come to its end, so this can still change."

// RecoveryTapeLacks is about what the volume should have and a rebuilt tape does not. files is
// "3 files".
func RecoveryTapeLacks(tape, files string) string {
	return tape + " itself lacks " + files + " of its volume. They are not in these numbers."
}

// RecoveryOnCopy says what a copy has that the NAS does not. read is when the whole tape
// was read back, or empty.
func RecoveryOnCopy(read string) string {
	text := "The NAS does not have them any more."
	if read != "" {
		text += " All of this tape was read back on " + read + "."
	}
	return text
}

// RecoveryNotNeeded is about a copy whose files are all on the NAS too.
func RecoveryNotNeeded(copies string) string {
	return copies + ". The NAS has every file too, so nothing is only there."
}

// RecoveryCopyLacks is about a copy without the files that the NAS does not have.
func RecoveryCopyLacks(copies string) string {
	return copies + ". It does not have the files that are missing on the NAS."
}

// RecoveryNoOtherTape says why there is no copy. keeps is "1 copy".
func RecoveryNoOtherTape(collection, keeps, tape string, one bool) string {
	if one {
		return collection + " keeps " + keeps + ", so " + tape + " has no copy 2."
	}
	return "No complete copy of this volume exists. " + collection + " keeps " + keeps + "."
}

// RecoveryOnlyThere is about the files that nothing else has. folder is where most of them
// are.
func RecoveryOnlyThere(folder string, several bool) string {
	where := "in " + folder
	if several {
		where = "mostly in " + folder
	}
	return "Deleted or changed on the NAS after they were archived, " + where + ". They stay in the catalog, so you know what they are."
}

// RecoverySeeFiles is the link to the list. files is "109 files".
func RecoverySeeFiles(files string) string { return "See the " + files }

// Mark a tape as lost.
const (
	LostSub         = "See what is still safe without the tape, then say what happened to it."
	LostWhatTitle   = "What tapeshelf will do"
	LostLost        = "Lost"
	LostDamaged     = "Damaged"
	LostDestroyed   = "Destroyed or thrown away"
	LostLostNote    = "You can't find it. If it turns up, mark it as found and nothing has changed."
	LostDamagedNote = "Dropped, wet, a cracked case or read errors. Keep it: some of it may still read."
	LostDestroyNote = "It will never come back. It stays in the catalog as history."
	LostOnly        = "Nothing is written or deleted by this."
	LostWaitsAgain  = "Files that are on the NAS and on no other tape wait for a tape again."
	LostAgain       = "So it doesn't happen again"
	LostRebuild     = "Rebuild it"
	LostSeeNew      = "See the new tape"
)

func LostWhat(tape string) string     { return "What happened to " + tape + "?" }
func LostWhatElse(tape string) string { return "Do you know more about " + tape + "?" }

// LostLastSeen is "last seen at Home".
func LostLastSeen(place string) string { return "last seen at " + place }

// LostOnTheWay is "packed for the trip to Family house".
func LostOnTheWay(place string) string { return "packed for the trip to " + place }

func LostWhere(files string) string { return "Where its " + files + " still are" }

// LostAllSafe, LostSomeSafe and LostNoneSafe are the first thing on the page.
func LostAllSafe(files, tape string) string {
	return "Without " + tape + ", you still have everything that is on it: " + files + "."
}

// LostMaybeSafe is LostAllSafe if something is wrong with a place where the files are.
func LostMaybeSafe(files, tape string) string {
	return "As far as tapeshelf knows, everything on " + tape + " also exists somewhere else: " + files + "."
}

func LostSomeSafe(nowhere, files, tape string, one bool) string {
	exist := " exist"
	if one {
		exist = " exists"
	}
	return nowhere + " of the " + files + " on " + tape + exist + " nowhere else."
}

func LostNoneSafe(files, tape string) string {
	return "Nothing else has what is on " + tape + ": " + files + "."
}

// LostSafeOn lists where the others are. nas and tapes are "24,201 files" or empty.
func LostSafeOn(nas, tapes string) string {
	switch {
	case nas != "" && tapes != "":
		return "On your NAS: " + nas + ". Only on another tape: " + tapes + "."
	case nas != "":
		return "On your NAS: " + nas + "."
	}
	return "On another tape: " + tapes + "."
}

// The steps of each reason.
func LostStepMark(tape, reason string) string {
	return "Mark " + tape + " as " + reason + ". It does not count as a copy any more, and restores do not ask for it."
}

func LostStepKeepLost(tape string) string {
	return "Keep " + tape + " and its files in the catalog. If it turns up, mark it as found, and it is what it was."
}

// LostStepTrip follows LostStepKeepLost for a tape that was packed. place is where it was going.
func LostStepTrip(tape, place string) string {
	return "The trip to " + place + " does not wait for " + tape + ". If it turns up, it is on the way there again."
}

// LostStepOpen is about a tape on which the next files would go.
func LostStepOpen(tape string) string {
	return "Put new files on the next volume, because " + tape + " was still open. The one that is rebuilt gets no more files either."
}

func LostStepKeepDamaged(tape string) string {
	return "Keep its files in the catalog. Do not throw " + tape + " away yet: what still reads can go on the new tape."
}

func LostStepKeepDestroyed(tape string) string {
	return "Keep " + tape + " and its files in the catalog as history. The number is never used again."
}

// LostStepRebuild is what comes after "and rebuild". times is empty if nobody can say.
func LostStepRebuild(volume, number, times string) string {
	text := "Show you the plan for a new " + volume + " on " + number + ", the next free number"
	if times != "" {
		text += ": " + times
	}
	return text + ". The name stays the same, so labels and notes keep making sense."
}

// LostStepKeepAlone is LostStepKeepDamaged for a tape that nothing rebuilds. only are the files that nothing else has,
// such as "3 files", or "". lost says that the tape is marked as lost, so that nothing can be restored from it now.
// To restore first is still better: a tape that counts is read without a question, and a move takes its files along.
func LostStepKeepAlone(tape, only string, lost, unlisted bool) string {
	text := "Keep its files in the catalog. Nothing makes a new tape in its place. No move reads a damaged tape, and a restore asks before it does."
	if only != "" {
		text += " Only " + tape + " has " + only + ". If it still reads, "
		if lost {
			text += "mark it as found instead, and restore what only it has while it counts."
		} else {
			text += "restore what only it has before you mark it, while it still counts."
		}
	}
	if unlisted {
		text += " " + LostUnlistedAlone
	}
	return text
}

// LostUnlistedAlone is about files that nobody can count.
const LostUnlistedAlone = "It can also have files that the catalog does not know, and tapeshelf can restore these only after a check has found them. If its folder /_tapeshelf is damaged, no check can make the tape count again."

// A tape of snapshots. Nothing rebuilds it, so the pages say which snapshots are safe. A snapshot
// is what the folders were at one time, so the last one is what somebody needs after a fire.
const (
	SnapshotsLostTape = "A tape of snapshots is lost or damaged"
	SnapshotsLostSub  = "tapeshelf does not rebuild such a tape. The next snapshot puts your folders on a tape again, and older ones come back from every tape that still has them."
	SnapshotsSafe     = "The last snapshot is safe"
	SnapshotsUnsure   = "The last snapshot may not be complete"
	SnapshotsNotSafe  = "Your folders are not safe on a tape now"
	SnapshotsWhatNow  = "What to do now" // also for an older copy
	SnapshotsGone     = "What only this tape had is gone, as far as your NAS does not have it."
	SnapshotsOnce     = "tapeshelf never writes an older snapshot again. If you need one for sure, restore it to your NAS."

	RecoverySeeSnapshots = "See the snapshots"
)

// SnapshotsLast says who has the last snapshot. tapes is "T101", or "" if no other tape that counts
// does, and lacks "3 files", or "" if nothing is missing there.
func SnapshotsLast(tapes, lacks string) string {
	switch {
	case tapes == "":
		return "No other tape has the last snapshot."
	case lacks != "":
		return "The last snapshot is also on " + tapes + ", without " + lacks + " that had changed before they were written there."
	}
	return "The last snapshot is also on " + tapes + "."
}

// SnapshotsLastWithout is SnapshotsLast if one of these tapes lacks files because another tape of its chain
// has them, which is lost or is the one that the page is about.
func SnapshotsLastWithout(tapes, lacks string) string {
	if lacks == "" {
		return SnapshotsLast(tapes, "")
	}
	return "The last snapshot is also on " + tapes + ", but without " + lacks + "."
}

func SnapshotsTakenNow(job string) string { return "Job #" + job + " takes a new one." }

// SnapshotsGoOn is about a tape that was full, or that its chain has left for another reason.
func SnapshotsGoOn(tape string) string {
	return "The next snapshots do not need " + tape + "."
}

// SnapshotsNextFull says when the next one comes. day is empty if nothing is scheduled, and only means
// that no other tape has the last one. Otherwise another chain may go on with the changes.
func SnapshotsNextFull(day string, only bool) string {
	text := "This chain goes on with a full copy on a new tape"
	if only {
		text = "The next one is a full copy on a new tape"
	}
	if day != "" {
		text += ", on " + day
	}
	text += "."
	if day == "" {
		text += " It has no date yet."
	}
	if only {
		text += " Until then, only your NAS is sure to have your folders."
	}
	return text
}

// SnapshotsAlso says how many of the snapshots on a tape are on others too, such as "T109".
func SnapshotsAlso(tape string, on, also int, others string) string {
	all := strconv.Itoa(on) + " snapshots"
	switch {
	case on == 0:
		return tape + " has no complete snapshot."
	case also == 0 && on == 1:
		return "The snapshot on " + tape + " is on no other tape."
	case also == 0:
		return "The " + all + " on " + tape + " are on no other tape."
	case also == on && on == 1:
		return "The snapshot on " + tape + " is also on " + others + ", with all of its files."
	case also == on:
		return "The " + all + " on " + tape + " are also on " + others + ", with all of their files."
	case also == 1:
		return "Of the " + all + " on " + tape + ", 1 is also on " + others + ", with all of its files."
	}
	return "Of the " + all + " on " + tape + ", " + strconv.Itoa(also) + " are also on " + others + ", with all of their files."
}

// What becomes of those that no other tape has.
func SnapshotsIfFound(tape string) string {
	return "What only " + tape + " has comes back if it turns up."
}
func SnapshotsByHand(tape string) string {
	return "Keep the tape if you need what only " + tape + " has: what still reads can be copied from it by hand, as its README.txt says."
}
func SnapshotsRestoreNow(tape string) string {
	return "Restore what you need from " + tape + " now, while it still reads."
}

// SnapshotsNotNow is before the reason, which is a sentence.
func SnapshotsNotNow(why string) string { return "A snapshot cannot be taken now: " + why }

// RecoveryNeverComplete is about a tape that was made in place of another one, old.
func RecoveryNeverComplete(tape, old string) string {
	return tape + " was never complete, so nothing was ever only there. Rebuild " + old + " instead, in whose place it was made."
}

// RecoveryTimes is "about 2 h to read T001 and the NAS, then about 4 h to write, then about 3 h to
// read it back". read and from are empty if nothing is read before.
func RecoveryTimes(read, from, write, check string) string {
	text := write + " to write, then " + check + " to read it back"
	if read != "" {
		text = read + " to read " + from + ", then " + text
	}
	return text
}

// RecoveryTheNAS is a source in RecoveryTimes.
const RecoveryTheNAS = "the NAS"

// RecoveryWaitTime is about the tapes that are away: "Waiting for T101 adds about 5 min of reading."
func RecoveryWaitTime(tapes, more string) string {
	return "Waiting for " + tapes + " adds " + more + " of reading."
}

// The buttons of each reason, such as "Mark lost and rebuild" and "Only mark as lost".
func LostAndRebuild(reason string) string { return "Mark " + reason + " and rebuild" }
func LostOnlyMark(reason string) string   { return "Only mark as " + reason }
func LostMark(reason string) string       { return "Mark as " + reason }

// LostConfirmDestroyed gets sentences about files that may be nowhere else, or "".
func LostConfirmDestroyed(tape, doubts string) string {
	if doubts != "" {
		doubts += " "
	}
	return "Mark " + tape + " as destroyed? " + doubts + "Nothing can undo this."
}

func LostConfirmDamaged(tape string) string { return "Mark " + tape + " as damaged? " + damagedCounts }

// LostConfirmNoEnd is LostConfirmDamaged for a tape without an end of data.
func LostConfirmNoEnd(tape string) string { return "Mark " + tape + " as damaged? " + noEndNever }

const damagedCounts = "It counts again only after a check has read all of it without an error."

// LostConfirmDamagedAlone is LostConfirmDamaged for a tape that nothing rebuilds. only is as in LostStepKeepAlone.
func LostConfirmDamagedAlone(tape, only string, unlisted, noEnd bool) string {
	text := "Mark " + tape + " as damaged? "
	if only != "" {
		text += "Only this tape has " + only + ". They count as safe nowhere after that. They can still be restored from it, after a question, as far as they can be read. "
	} else {
		text += "Everything on it that the catalog knows exists somewhere else, so a restore reads the other tapes afterwards. "
	}
	if unlisted {
		text += LostUnlistedAlone + " "
	}
	if noEnd {
		return text + noEndNever
	}
	return text + damagedCounts
}

func LostFound(tape string) string { return "I found " + tape }

// What is so already.
func LostIsLost(tape string) string { return tape + " is marked as lost" }

const LostIsLostNote = "It does not count as a copy. Nothing was deleted from the catalog: if the tape turns up, mark it as found, and it is what it was."

func LostIsThere(tape string) string { return tape + " is in the drive now, so you have found it." }

func LostTooLate(successor string) string {
	return successor + " has taken its place, so it cannot count again. If you find it, it is a spare."
}

func LostIsDamaged(tape string) string { return tape + " is marked as damaged" }

const LostIsDamagedNote = "It does not count as a copy. Keep it until the volume is rebuilt, because some of it may still read. A restore asks before it reads it, and only for what no other tape has. It counts again if a check reads all of it without an error."

// LostIsDamagedSnapshots is LostIsDamagedNote for a tape that nothing rebuilds.
const LostIsDamagedSnapshots = "It does not count as a copy. A restore asks before it reads it, and only for what no other tape has. It counts again if a check reads all of it without an error."

func LostIsDestroyed(tape string) string { return tape + " is marked as destroyed" }

const LostIsDestroyedNote = "It stays in the catalog as history. Nothing can bring it back."

func LostIsReplaced(tape string) string { return tape + " was replaced" }

func LostIsReplacedNote(by string) string {
	if by == "" {
		return "Another tape has taken its place."
	}
	return by + " has taken its place."
}

// LostKeep and LostKeepNote are about a replaced tape that can become a copy with a number.
func LostKeep(tape, number string) string { return "Keep " + tape + " as copy " + number }

func LostKeepNote(number string) string {
	return "If you have the tape and it can be read, it can count again as copy " + number + ". Then check it before you rely on it."
}

// LostKeepDamaged and LostKeepDamagedNote are about one that may have been damaged when it was replaced.
func LostKeepDamaged(tape string) string { return "Keep " + tape + " as damaged" }

func LostKeepDamagedNote(number string) string {
	return "It was marked as damaged then, so it does not count at once if you keep it. A check that reads all of it without an error makes it copy " + number + "."
}

func LostIsRetired(tape string) string { return tape + " was retired" }

func LostIsStandby(tape string) string { return tape + " does not count yet" }

const LostIsRetiredNote = "Nobody needs it any more, and its cartridge can be used again."

// LostBeingReplaced is about the tape that is made in its place.
func LostBeingReplaced(successor string) string {
	return successor + " is being made in its place. Until that is complete, this one can still come back."
}

// LostStillCounts and LostStillCountsNote are about a tape that was found while a new one is made.
func LostStillCounts(tape string) string {
	return tape + " counts, and a new tape is made all the same"
}

// job is the number of the job, or "".
func LostStillCountsNote(tape, successor, job string) string {
	if successor == "" {
		successor = "the new tape"
	}
	if job == "" {
		return "When " + successor + " is complete, it takes the place of " + tape + ". Until then, " + tape + " counts."
	}
	return "Job #" + job + " goes on. When " + successor + " is complete, it takes the place of " + tape + ", which then does not count any more. If you do not need a new tape, cancel the job: " + tape + " stays what it is."
}

func LostInUse(tape, job string) string {
	return tape + " is needed by job #" + job + ". Wait until the job is done, or cancel it first."
}

func LostInDrive(tape string) string {
	return tape + " is in the drive, so it is neither lost nor destroyed. Eject it first if you want to throw it away."
}

// LostKeepTwoNote suggests a second copy. tapes is "2 more tapes".
func LostKeepTwoNote(collection, tapes string) string {
	return "With 2 copies, a lost tape costs a trip, not files. " + collection + " would need " + tapes + " for copy 2."
}

// Rebuild a tape.
const (
	RebuildSub        = "When a tape fails a check or is marked lost, tapeshelf puts the volume back together from every place where the files still exist."
	RebuildLostTape   = "Rebuild a lost tape"
	RebuildAboutLoss  = "What happened to it"
	RebuildNotNeeded  = "There is nothing to rebuild"
	RebuildQueued     = "In the queue"
	RebuildClosest    = "closest first"
	RebuildNotRead    = "not read yet"
	RebuildUnknown    = "Not read yet"
	RebuildNowhere    = "Gone"
	RebuildNewTape    = "New tape"
	RebuildLabel      = "Label"
	RebuildNumber     = "New number"
	RebuildTime       = "Time"
	RebuildBlank      = "Blank tape"
	RebuildNow        = "Rebuild now"
	RebuildMarkLost   = "Mark it as lost or damaged"
	RebuildToTrips    = "Plan the trip"
	RebuildClean      = "Why not clean the drive first?"
	RebuildCleanFirst = "Is it the tape or the drive?"
	RebuildCleanHint  = "A dirty drive gives the same errors. Clean it and try again before you give up on the tape. If other tapes read without errors in the same drive, the tape is the problem."
	RebuildAfter      = "Afterwards"
	RebuildNothing    = "Nothing is left to rebuild it from"
	RebuildRefused    = "This cannot be done now"
	RebuildNeverWhole = "There is nothing to rebuild on this tape"
	RebuildCount      = "Count the blank tapes"
)

func RebuildFailed(tape, volume string) string { return tape + " · " + volume + " failed its check" }

// RebuildErrors says how bad it is. unreadable is "2,140 of 12,903 files".
func RebuildErrors(percent, unreadable string) string {
	return "Read errors from " + percent + "% onwards: " + unreadable + " can't be read."
}

// RebuildUnreadable is "2,140 of 12,903 files".
func RebuildUnreadable(bad, files string) string { return bad + " of " + files }

func RebuildHasSuccessor(tape string) string { return tape + " is in its place" }

const (
	RebuildHasSuccessorNote = "It is for the same volume, so nothing else has to be rebuilt."
	RebuildReplacedNote     = "It has everything that was on this tape, so nothing has to be rebuilt."
	RebuildNotNeededNote    = "Nobody needs the files on this tape, because another one has them."
	RebuildStandbyNote      = "The old tapes of the collection have everything that is on it. If something is wrong with it, mark it as damaged and move the collection again."
)

// RebuildCopyIs says where the copy is.
func RebuildCopyIs(copy, tape, place string) string {
	return strings.ToUpper(copy[:1]) + copy[1:] + " of this volume, " + tape + ", is at " + place + "."
}

func RebuildCopyAway(copy string) string { return copy + " is away" }

func RebuildWhere(files string) string { return "Where the " + files + " come from" }

func RebuildStillReads(tape string) string { return tape + ", the parts that still read" }

// RebuildReadLast is the old tape as a source if it has no end of data, and RebuildNoEndReads is below it.
func RebuildReadLast(tape string) string { return tape + ", read last" }

const RebuildNoEndReads = "It has no end of data, so it never counts again. Nothing else has these files. The job reads them without LTFS and compares each one with its sha256."

// RebuildReadOn says when a check has read them, such as on "Dec 15".
func RebuildReadOn(day string) string {
	return "Read by a check on " + day + " with the right sha256. The job reads them once more."
}

// RebuildOnlyHere is about files that a check has not read, and that nothing else has.
func RebuildOnlyHere(tape string) string {
	return "Nothing else has them, and nobody knows whether " + tape + " can still be read there. The job tries it."
}

// What a check knows about a tape on which it has found no file that cannot be read.
func RebuildNotToTheEnd(tape string) string { return tape + " was not read to its end" }

// RebuildSoFar is for such a tape. read is "10,000 of 12,903 files".
func RebuildSoFar(read string) string {
	return "A check has read " + read + ", and they are fine. Nobody knows about the others."
}

// RebuildOthersNotRead follows RebuildErrors. files is "560 files".
func RebuildOthersNotRead(files string) string {
	return "Nobody knows about " + files + " more, because no check has read them."
}

const RebuildOnlyDescription = "Every file on it can be read, but not the folder /_tapeshelf/, which a rescue without tapeshelf needs."

// A tape about which nobody knows enough.
const (
	RebuildCheckNote  = "A check says what it still has, and changes nothing on it."
	RebuildUnsureNote = "Something went wrong with this tape, and no check has read it since. So nobody knows whether anything on it has to be rebuilt."
)

// UnreadLeft is about files for which a job would not ask for a tape, because the last check could not read
// them there, although nothing else has them. files is "3 files". without is a tape that may still have them,
// or empty.
func UnreadLeft(files, tape, without string, one bool) string {
	text := files + isAre(one) + "left only on " + tape
	if without != "" {
		return "Without " + without + ", " + text
	}
	return text
}

func UnreadLeftNote(tape string, one bool) string {
	it, them := "They", "them"
	if one {
		it, them = "It", "it"
	}
	return it + " could not be read there the last time, so the job does not ask for " + tape + " because of " + them +
		". Check " + tape + " first: another try often succeeds, and then the job takes " + them + " from there."
}

// UnreadHere is the same on the page of the tape that has them.
func UnreadHere(files string, one bool) string { return files + isAre(one) + "left only here" }

func UnreadHereNote(one bool) string {
	it, them := "They", "them"
	if one {
		it, them = "It", "it"
	}
	return it + " could not be read the last time, so a job that makes a new tape does not ask for this one because of " + them +
		". Check it first: another try often succeeds."
}

func isAre(one bool) string {
	if one {
		return " is "
	}
	return " are "
}

func RebuildUnsure(tape string) string { return tape + " has to be checked first" }

func RebuildInUse(tape, job string) string {
	return "Job #" + job + " needs " + tape + " now. This page changes when the job knows more."
}

// RebuildTooOld is about a tape of a generation that no drive here reads. only is "109 files", or
// empty.
func RebuildTooOld(tape, only string) string {
	text := "No drive here can read " + tape + ", so the job takes nothing from it."
	if only != "" {
		text += " Nothing else has " + only + " of it, so keep " + tape + " safe."
	}
	return text
}

// RebuildUnknownReads is about a tape that nobody has read since it was damaged. only is
// "109 files", or empty.
func RebuildUnknownReads(tape, only string) string {
	text := "The job asks you to insert it once more, and takes what it can read."
	if only != "" {
		text += " Nothing else has " + only + " of it, so keep " + tape + " safe until then."
	}
	return text
}

// RebuildOnlyLost is about files that only a lost tape has.
func RebuildOnlyLost(tape string) string {
	return "Only " + tape + " has this part. It stays in the catalog, and it is there again if the tape turns up."
}

func RebuildGone(several bool) string {
	if several {
		return "No tape and no folder has them any more. They stay in the catalog as lost."
	}
	return "No tape and no folder has it any more. It stays in the catalog as lost."
}

// RebuildWithout says what the new tape has before the copy comes. files is "12,894 files"
// and missing "9 files". files is empty if nobody knows how many. tapes are one or several.
func RebuildWithout(files, missing, tapes string, several bool) string {
	if files == "" {
		files = "what still reads and what the NAS has"
	}
	is, them := " is", tapes
	if several {
		is, them = " are", "these tapes"
	}
	return "Without " + tapes + ", the new tape gets " + files + ". The other " + missing + " can follow the next time " + them + is +
		" in the drive. Until then, nothing else has them."
}

// RebuildOrWait says what the other button does. tapes is "T101, copy 2 at Family house".
func RebuildOrWait(tapes string) string {
	return "If the job waits instead, it reads everything else, asks for " + tapes + ", and writes the new tape only after that."
}

// RebuildCannotRead is about tapes that are too old or too new. files is "9 files".
func RebuildCannotRead(tapes, files string) string {
	return "No drive here can read " + tapes + ", so the new tape does not get " + files + " that only " + tapes + " still has."
}

func RebuildAsks(tapes string, several bool) string {
	if several {
		return "The job asks for " + tapes + ", one after the other. They are where the drive is."
	}
	return "The job asks for " + tapes + " when it needs it. It is where the drive is."
}

// RebuildNumberNote follows the new number.
func RebuildNumberNote(tape string) string { return ", the next free one · replaces " + tape }

// What the shelf has for the new tape. tapes is "1 blank LTO-5 tape", have "3 blank tapes", and
// planned how many of them the jobs in the queue were promised.
func RebuildNotCounted(tapes string) string {
	return "it takes " + tapes + ". Nobody has counted yours, so tapeshelf cannot say whether you have one"
}

func RebuildShelf(have, planned string, one bool) string {
	text := "you have " + have
	if planned == "" {
		return text
	}
	if one {
		return text + ", and the jobs in the queue need 1 of them"
	}
	return text + ", and the jobs in the queue need " + planned + " of them"
}

func RebuildEnough(shelf string) string { return shelf + ": enough for this one" }

// RebuildShort says what to buy for the new tape and the jobs in the queue together.
func RebuildShort(shelf, tapes string) string { return shelf + ": buy " + tapes }

// What happens to the old tape.
func RebuildOldDamaged(number string) string {
	return "keep it until " + number + " was read back. Only then it is marked as replaced"
}

func RebuildOldLost(number string) string {
	return "stays marked as lost. If you find it before " + number + " is complete, it counts again"
}

const RebuildOldDestroyed = "stays in the catalog as history"

func RebuildWait(tapes string) string { return "Wait for " + tapes }

// RebuildNoMoreFiles is about a tape that was still open.
func RebuildNoMoreFiles(tape string) string {
	return "New files go on the next volume: " + tape + " was still open, but a rebuilt tape gets no more files."
}

// RebuildCleaned says what was tried. others means that other tapes read well.
func RebuildCleaned(day string, others bool) string {
	text := "tapeshelf tried again after a cleaning on " + day + " with the same result"
	if others {
		return text + ", and other tapes read without errors in the same drive. The tape is the problem."
	}
	return text + "."
}

func RebuildAfterNote(volume string) string {
	return "The new tape gets its own /_tapeshelf/ folder and a fresh copy of the catalog. The volume keeps its name, " + volume + ", and only the number of its tape changes."
}

// RebuildKeepOld is the most important sentence on the page for a tape that is there.
func RebuildKeepOld(tape string) string {
	return "Do not erase " + tape + " or throw it away before the new tape was read back. Then put a REPLACED sticker on it."
}

func RebuildFine(tape string) string { return tape + " is fine" }

const RebuildFineNote = "tapeshelf knows of nothing that is wrong with this tape, so there is nothing to rebuild. If it is gone or does not read, say so first."

// RebuildLacks is about a rebuilt tape without all files. files is "3 files".
func RebuildLacks(tape, files string) string { return tape + " lacks " + files }

const (
	RebuildLacksNote = "Nothing had them when the tape was rebuilt, or only a tape that was away. When a tape that has them is in the drive, a job adds them by itself."
	RebuildLacksList = "See which ones"
	RebuildLacksLook = "Look for them now"
)

// RebuildFound is about a tape that counts again.
func RebuildFound(tape string) string {
	return tape + " counts, so if you do not need a new tape, cancel the job: it stays what it is. Otherwise the new one takes its place."
}

// RebuildMakes names the new tape.
func RebuildMakes(tape string) string { return "The new tape is " + tape + "." }

func RebuildUnderWay(job string) string { return "Job #" + job + " rebuilds this volume" }

const RebuildUnderWayNote = "Nothing changes for the old tape until the new one is complete and was read back."

func RebuildNothingNote(tape string) string {
	return "No other tape and no folder on the NAS has any of the files on " + tape + ". They stay in the catalog, and they are there again if the tape turns up."
}

// Recovery of the catalog.
const (
	RecoverySub     = "Every tape carries a copy of the whole catalog from the day on which it was written, so one tape gets you almost everything, and the newest one gets you all of it. You can stop at any time and go on another day, with the tapes in any order."
	RecoveryExample = "This is an example. Nothing has happened to the catalog of this household."

	RecoveryNothing       = "There is nothing to recover"
	RecoveryNotNeededNote = "tapeshelf has its catalog. If the data folder is ever lost, start tapeshelf with an empty one and insert any of your tapes."
	RecoveryToOverview    = "Go to Overview"
	RecoveryToBackups     = "Backups of the catalog"

	RecoverySteps       = "What happens"
	RecoveryStepRead    = "Read the catalog from a tape"
	RecoveryStepNewer   = "Read tapes written after that copy"
	RecoveryStepMatch   = "Match the catalog with your folders"
	RecoveryStepCheck   = "Check the settings"
	RecoveryReadAny     = "Insert any tape that tapeshelf has written. The one that was written last has the newest catalog, but every other one works too."
	RecoveryReadReady   = "The tape in the drive has one. Reading it takes a few seconds and changes nothing on the tape."
	RecoveryReadButton  = "Read this tape"
	RecoveryReading     = "Reading the tape in the drive. This takes a few seconds."
	RecoveryNewerTodo   = "tapeshelf compares the tapes and takes the newest copy, whatever the order in which you insert them."
	RecoveryNewerAll    = "Every tape that could have more was read."
	RecoveryMatchNote   = "Files that are still on your NAS are matched by size and date, so tapeshelf knows what is already archived. Only what differs is read."
	RecoveryMatching    = "Comparing the files on your NAS with the catalog. You do not have to wait for it: after Finish it goes on in the background."
	RecoveryStopped     = "The comparison did not get to its end. Until it does, nothing goes on tape by itself."
	RecoveryCompare     = "Compare now"
	RecoveryCompareMore = "Compare again"
	RecoveryNoWaiting   = "Nothing new waits for a tape."
	RecoverySeeProblems = "See what is missing"
	RecoveryFoldersOf   = "Folders of"
	RecoveryCheckNote   = "Collections, their folders and the names on the labels come back from the catalog."
	RecoveryCheckAgain  = "Some things are on no tape, so set them again: the addresses for notifications, the commands before a snapshot, and the API tokens."

	RecoverySetDrive       = "Drive"
	RecoverySetDriveLink   = "Drives"
	RecoverySetNoDrive     = "No drive here writes new tapes. Choose one."
	RecoverySetNotify      = "Notifications"
	RecoverySetNoNotify    = "The addresses are on no tape, so nobody gets a message. Set them again and send a test message."
	RecoverySetCommandNote = "A command that runs before the snapshot is on no tape. If there was one, type it again."
	RecoverySetNoSignIn    = "There is none, so everybody who can reach this address can do everything, also erase tapes. What the tapes say about the sign-in does not count here. If there was one, set it again."
	RecoverySetTokens      = "API tokens"
	RecoverySetTokensNote  = "The old tokens do not work any more. Make new ones for your scripts."
	RecoverySetTokensLink  = "Access"
	RecoverySetOpen        = "Settings"
	RecoverySetOK          = "set"
	RecoverySetMissing     = "not set"
	RecoverySetLook        = "check it"
	RecoverySetByItself    = "by itself"
	RecoverySetPhotos      = "Previews of photos"
	RecoverySetPhotosNote  = "tapeshelf makes them again from the photos on your NAS, which takes some hours. For photos that are only on a tape, the page Photos of the collection has a button that loads them from that tape, after Finish."

	RecoveryTapes        = "Tapes in the catalog"
	RecoveryNoTapes      = "The list appears when the first catalog was read."
	RecoveryColTape      = "Tape"
	RecoveryColVolume    = "Volume"
	RecoveryColWritten   = "Last written"
	RecoveryColStatus    = "Status"
	RecoveryOrLater      = "or later"
	RecoveryKnown        = "In catalog"
	RecoverySource       = "Catalog read from here"
	RecoveryOlder        = "Read · an older catalog"
	RecoveryWanted       = "May be newer · insert to read"
	RecoverySkipped      = "Skipped · may be newer"
	RecoveryDamagedTape  = "Damaged · may be newer"
	RecoveryDamagedList  = "Damaged · may have more files"
	RecoveryOldListTape  = "Old list · has more files"
	RecoveryTapesMissing = "A tape that was begun after this copy is not in the list. If you have one, insert it too."

	RecoveryInDrive     = "In the drive"
	RecoveryEmpty       = "The drive is empty"
	RecoveryEmptyNote   = "Insert a tape. tapeshelf sees by itself what it is."
	RecoveryNoDrive     = "No drive was found"
	RecoveryNoDriveNote = "tapeshelf needs one to read a tape. Connect it and switch it on, and it appears here."
	RecoverySeeDrive    = "See the drive"
	RecoveryOurs        = "tapeshelf tape"
	RecoveryForeign     = "not a tapeshelf tape"
	RecoveryOther       = "another tapeshelf"
	RecoveryNotAdded    = "not added"
	RecoveryBad         = "damaged"
	RecoveryNewerFormat = "newer version"
	RecoveryBlank       = "blank"
	RecoveryUnnamed     = "A tape without a name"
	RecoveryBlankTape   = "A blank tape"
	RecoveryBarcode     = "Barcode"
	RecoveryFound       = "Found"
	RecoveryChip        = "The name and the date come from the chip in the cartridge, so tapeshelf knows which tape it is as soon as it is loaded."

	RecoveryForeignNote = "It has no folder /_tapeshelf/, so another program has written it. Nothing on it was changed. Insert another tape."
	RecoveryInsertOther = "Insert another tape."
	RecoveryFormatNote  = "It was written by a newer version of tapeshelf than this one. Update tapeshelf, then go on here."
	RecoveryBlankNote   = "There is nothing on it. Insert another tape."

	RecoveryLost        = "Newest tape lost?"
	RecoveryLostNote    = "Any tape works. Its catalog is just older: tapeshelf then asks for the tapes that were written after it and reads only their lists of files. If a tape has no copy of the catalog that can be read, its own list does, in about a minute."
	RecoveryWithout     = "Without tapeshelf"
	RecoveryWithoutNote = "Mount the tape with LTFS on any computer and open /_tapeshelf/README.txt. The list of files is a CSV file that zstd has compressed, and small files are in ordinary tar files."
	RecoveryWithoutCode = "ltfs -o devname=/dev/nst0 /mnt\nzstdcat /mnt/_tapeshelf/manifest.csv.zst \\\n  | grep \"2019/07\""
	RecoveryFresh       = "Start fresh instead"
	RecoveryFreshNote   = "A new catalog knows none of your tapes. Nothing on them changes, but every file waits for a tape again, and the numbers begin again, so two tapes can have the same one. Do this only if no tape can be read."
	RecoveryFreshLabel  = "Type FRESH to confirm"
	RecoveryFreshWord   = "FRESH"
	RecoveryFreshHint   = "in capital letters"
	RecoveryFreshButton = "Start with an empty catalog"
	RecoveryFinish      = "Finish"
	RecoveryFinishNote  = "From then on, tapeshelf works by itself again: scans, jobs for what waits, checks and snapshots."
	RecoveryToSetup     = "Back to the setup"
)

// RecoveryCompared is how far the comparison is. of is about how many files there are, or empty.
func RecoveryCompared(files, of string) string {
	if of == "" {
		return files + " so far."
	}
	return files + " of about " + of + " so far."
}

// RecoveryWaiting is what goes on tape after the recovery. files is "12 files".
func RecoveryWaiting(files, bytes string) string {
	return "New or changed since the last tape: " + files + ", " + bytes + ". They go on tape in the usual way after Finish."
}

// RecoveryNotFound is about folders whose files are not there.
func RecoveryNotFound(folders string, several bool) string {
	them := "it"
	if several {
		them = "them"
	}
	return "Most files of the catalog are not in " + folders + ". They do not count as deleted, and nothing from there goes on tape by itself before a scan finds them. " +
		"If the folder is not mounted yet, mount it and compare again. If it is at another path now, add that path to its collection. If the files are lost, finish here and restore " + them + " from the tapes."
}

// RecoveryMoreFolders ends a list of folders.
func RecoveryMoreFolders(n string) string { return n + " more" }

// RecoveryNoFolder is about collections that come from the list of files on a tape alone.
func RecoveryNoFolder(collections string) string {
	return "No copy of the catalog has the folders of " + collections + ". Add them, and the files there are recognised."
}

// RecoveryFromLists is the first step if no tape has a copy that can be read.
func RecoveryFromLists(tapes string) string {
	return "No copy of the catalog could be read, so it comes from the lists of files on " + tapes + ". Settings of collections, their folders, snapshots and summaries are not in these lists."
}

func RecoverySetWriter(drives string, one bool) string {
	if one {
		return drives + " writes new tapes."
	}
	return drives + " write new tapes."
}
func RecoverySetMessages(channels string) string { return "Messages go to " + channels + "." }
func RecoverySetCommand(collection string) string {
	return "Command before a snapshot of " + collection
}
func RecoverySetTokensMade(n string) string {
	return n + " of this installation. The old ones do not work any more."
}

// RecoveryAsOf is about everything else in the catalog. day is the day of the copy.
func RecoveryAsOf(day string) string {
	return "Everything else is as it was on " + day + ", when the copy was made: places of tapes, changes of settings and the history of the jobs."
}

// RecoveryReadFrom is what was read first. at is "Dec 12", and took "6 s".
func RecoveryReadFrom(tape, at, contents, took string) string {
	return "From " + tape + ": the catalog of " + at + " with " + contents + ". Reading it took " + took + "."
}

// RecoveryContents is "11 tapes, 509,871 files and 6 collections".
func RecoveryContents(tapes, files, collections string) string {
	return tapes + ", " + files + " and " + collections
}

// RecoveryMayBeNewer asks for a tape. then is "T009" or empty.
func RecoveryMayBeNewer(tape, then string) string {
	text := "The catalog says that " + tape + " was not full yet, so it may have newer files. Insert it: reading its copy of the catalog takes a few seconds. You can also skip it and add it later."
	if then != "" {
		text += " After that, " + then + " may have more too."
	}
	return text
}

// RecoveryIsAway follows RecoveryMayBeNewer for a tape that is not where the drive is.
func RecoveryIsAway(place string) string { return "It was last seen at " + place + "." }

// RecoveryWentOn lists the tapes that nobody has read. since is the day of the catalog.
func RecoveryWentOn(tapes, since string, several bool) string {
	them := "it"
	if several {
		them = "them"
	}
	return "You go on without " + tapes + ", so the catalog does not have what was written to " + them + " after " + since +
		". Insert " + them + " on any day, and the catalog gets the rest."
}

func RecoveryInsertedTape(tape string) string { return "I inserted " + tape }

// RecoveryAnother is about a tape in the drive that is not the one that the page asks for.
func RecoveryAnother(tape string) string {
	return tape + " is in the drive and was not read yet. That works too, because the order does not matter."
}

// RecoveryUnknown is about such a tape when no other one is asked for.
func RecoveryUnknown(tape string) string {
	return tape + " is in the drive and was not read yet. Read it too if it may have something new."
}

func RecoverySkip(tape string) string { return "Skip, " + tape + " is not here" }

// RecoveryUnlisted is about tapes whose lists of files cannot be read, if there is no copy of the catalog.
func RecoveryUnlisted(tapes string, several bool) string {
	list, them := "The list of the files on "+tapes+" is", "it"
	if several {
		list, them = "The lists of the files on "+tapes+" are", "them"
	}
	return list + " damaged, so the catalog may lack files that are on " + them + ". Keep " + them + ". Nothing more is written to " + them + "."
}

// RecoveryOldList is about tapes that were read, and have files that neither their lists nor the catalog has.
func RecoveryOldList(tapes string, several bool) string {
	if several {
		return tapes + " have files that are not in their lists, and the catalog does not know them. Read the tapes that were written after them, or check them later. Nothing more is written to them."
	}
	return tapes + " has files that are not in its list, and the catalog does not know them. Read the tapes that were written after it, or check it later. Nothing more is written to it."
}

// RecoveryTapesSub is "11 tapes · 2 may be newer than the copy that was read". Without a copy, these may have
// files that the catalog does not know.
func RecoveryTapesSub(tapes, newer string, read bool) string {
	switch {
	case newer == "":
		return tapes
	case !read:
		return tapes + " · " + newer + " may have more files"
	}
	return tapes + " · " + newer + " may be newer than the copy that was read"
}

func RecoveryCopyOf(copy, volume string) string { return copy + " of " + volume }
func RecoveryAtPlace(place string) string       { return "At " + place + " · not needed" }
func RecoveryWantedAt(place string) string      { return "May be newer · at " + place }
func RecoveryFolderHas(files, bytes string) string {
	return "/_tapeshelf/ · " + files + " · " + bytes
}
func RecoveryMatched(files, bytes string) string {
	return "On your NAS and in the catalog: " + files + ", " + bytes + "."
}
func RecoveryStepsLeft(steps string) string { return "Finish: " + steps + " left" }
func RecoveryOlderCopy(tape, newest string) string {
	return "Its catalog is older than the one from " + newest + ", so " + newest + " counts. Nothing that only " + tape + " knows is lost."
}

// RecoveryDamagedNote is about the folder of tapeshelf on a tape, not about the files.
func RecoveryDamagedNote(read bool) string {
	text := "Its folder /_tapeshelf/ cannot be read, so there is no catalog on it. That says nothing about your files on the tape. Clean the drive and try again, or insert another tape."
	if read {
		text += " What was read from other tapes stays."
	}
	return text
}

// The list of the files that the last check of a tape could not read.

const (
	UnreadableSub      = "As its last check has found them, with every other place where they are now."
	UnreadableTabs     = "Files that can't be read"
	UnreadableAll      = "All"
	UnreadableLost     = "Nowhere else"
	UnreadableFile     = "File"
	UnreadableSize     = "Size"
	UnreadableWhere    = "Where else"
	UnreadableMore     = "More files"
	UnreadableNone     = "The last check of this tape has read everything, or there was none yet."
	UnreadableNoneLost = "Every file that can't be read here exists somewhere else."
	UnreadableNoneHere = "There are none in this part of the list."
)

func UnreadableTitle(tape string) string { return "Files that can't be read on " + tape }

// UnreadablePart is about a file that is larger than a tape.
func UnreadablePart(part, whole string) string { return part + " of " + whole }

// UnreadableRead is added to RecoveryCopyAt.
func UnreadableRead(where, day string) string { return where + ", read back on " + day }
func UnreadableSuspect(where string) string   { return where + ", but suspect itself" }

// The list of what a rebuilt tape lacks.
const (
	MissingSub  = "The volume should have them, and nothing that tapeshelf could read had them when the tape was made. Here is every other place where they are now."
	MissingNone = "Nothing is missing on this tape."
)

func MissingTitle(tape string) string { return "Files that " + tape + " lacks" }

// The part of the page for a catalog in use, which adds a tape to it.
const (
	RecoveryAdd     = "Read a tape that the catalog does not know"
	RecoveryAddNote = "After you have restored an older backup, the catalog does not know what was written to your tapes later. Insert such a tape and read it here: tapeshelf adds its files to the catalog, and writes nothing to the tape. Only a tape of this library is added. If one is not, this page says why."

	RecoveryAddUnknown     = "not in the catalog"
	RecoveryAddUnknownNote = "The catalog does not know this tape."
	RecoveryAddKnownNote   = "The catalog has this tape. If something was written to it after your backup, read it, so that the catalog has these files too."
	RecoveryAddRead        = "read"
	RecoveryAddBusy        = "The tape is read as soon as the drive is free."
	RecoveryAddSeveral     = "Several drives have a tape. Eject the other tapes first, so that tapeshelf reads this one."
)

// RecoveryAdded says what the catalog has got from a tape. files is "40 files", or "" for none.
func RecoveryAdded(tape, files, bytes string) string {
	if files == "" {
		return tape + " was read. The catalog knew every file on it already."
	}
	return tape + " was read. New in the catalog: " + files + ", " + bytes + "."
}

// RecoveryHeld is about a job that waits and lets no other job have its drive. blank means that it waits for a new
// tape. It has chosen the number of that one already, which can be the number of the tape that is going to be read.
func RecoveryHeld(job string, blank bool) string {
	text := "Job #" + job + " waits and keeps the drive"
	if blank {
		return text + ", and maybe the number of this tape for a new one. Cancel that job, and start it again when the tape was read."
	}
	return text + ". Open it and choose “" + JobSkip + "”: then tapeshelf reads the tape, and the job goes on when you insert its own."
}

// RecoveryInUse is about a job that works in the drive.
func RecoveryInUse(job string) string {
	return "Job #" + job + " uses the drive. Wait until it is done."
}

func RecoveryOpenJob(job string) string { return "Open job #" + job }
