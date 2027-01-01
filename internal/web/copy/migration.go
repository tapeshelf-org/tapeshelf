package copy

import "strings"

// The pages about a new generation of tapes. A generation is such as "LTO-7", tapes are
// such as "11 LTO-5 tapes".
const (
	Migration       = "Moving to new tapes"
	MigrationPlan   = "Move collections"
	MigrationVerify = "Verify and replace"

	MigrationSteps = "Migration steps"
)

// MigrationTrail are the steps of the whole way.
var MigrationTrail = []string{"Choose", "New tapes", "Copy", "Verify", "Replace"}

// What changes with a new drive.
const (
	MigrationNoNewer     = "Nothing newer"
	MigrationNoNewerNote = "Your tapes are of the newest generation that tapeshelf knows, so there is nothing to plan."
	MigrationNewDrive    = "New drive"
	MigrationBoth        = "Keep both drives"
	MigrationOneNote     = "Choose this before you unplug the old drive."
	MigrationWhichDrives = "Which drives you keep"
	MigrationFacts       = "What a new tape is like"
	MigrationPerTape     = "Per tape"
	MigrationReadable    = "Readable"
	MigrationNotWritable = "not writable"
	MigrationWritable    = "and writable"
	MigrationUnreadable  = "Not readable"
	// The same for some of the old tapes. The first one follows their number.
	MigrationSomeUnreadable = "not readable"
	MigrationSomeWritable   = "partly writable"
	MigrationSpeed          = "Speed"
	MigrationSpeedOpen      = "How fast your network is will be known after the first job."
	MigrationBlank          = "Blank tapes"
	MigrationBuyNothing     = "None now"
	MigrationTable          = "Plan per collection"
	MigrationCollection     = "Collection"
	MigrationNow            = "Now"
	MigrationYourChoice     = "Your choice"
	MigrationNoDecision     = "No decision needed"
	MigrationNothingYet     = "nothing on tape yet"
	MigrationBothNeeded     = "Possible because you keep both drives"

	MigrationKeep         = "Keep them, remind me later"
	MigrationMergeKeep    = "Every collection gets 2 copies without buying more old tapes. Take one set to another place."
	MigrationSeeTapes     = "See the new tapes, as designed"
	MigrationSeeFirst     = "Looking at them starts nothing."
	MigrationNeedsNothing = "Needs no new tape now"
	MigrationApply        = "Apply plan"
	MigrationApplyAgain   = "Apply the changes"
	MigrationNoChanges    = "This is what you applied"
	MigrationNotPossible  = "What you had chosen here is not possible with this plan."
	MigrationStale        = "Your tapes, collections or drives have changed in the meantime, so nothing was applied. The page shows the new plan now, with those of your choices that are still possible. Look at it before you apply it."
	MigrationToDrives     = "Back to Drives"
)

func MigrationTitle(to string) string { return "Moving to " + to }

func MigrationFound(model, old, to string, isNew bool) string {
	is := " is connected"
	if isNew {
		is = " was found"
	}
	if old != "" {
		is += " next to your " + old + " drive"
	}
	return model + is + ". Here is what changes for each collection. Nothing happens until you apply the plan, and you can open this page before buying a drive to see the same plan."
}

func MigrationWhatIf(to string) string {
	return "What an " + to + " drive would change for each collection. You have none yet, so this page only shows the plan. It is the same one that you get when such a drive is connected."
}

// MigrationApplied has the time, such as "on Dec 15, 21:05", and MigrationWorks or "".
func MigrationApplied(at, works string) string {
	s := "You applied this plan " + at + "."
	if works != "" {
		s += " " + works
	}
	return s + " You can still change it."
}

// MigrationWorks has the old drive that goes on, or "".
func MigrationWorks(to, old string) string {
	if old == "" {
		return "The " + to + " drive gets all jobs since then."
	}
	return "The " + to + " drive works next to your " + old + " drive since then."
}

// MigrationAppliedChoice has the choice that counts now.
func MigrationAppliedChoice(choice string) string { return "Until you apply it: " + choice }

// MigrationOnlyOldReads has tapes such as "11 older tapes", how many of them it is or "" for all, and
// their names. tapes is "" if one tape is all. moves is true if tapeshelf can copy them to new ones.
func MigrationOnlyOldReads(to, count, tapes, names string) string {
	which, them := names, "it"
	if tapes != "" {
		which, them = "your "+tapes+": "+names, "them"
		if count != "" {
			which = count + " of " + which
		}
	}
	s := "An " + to + " drive cannot read " + which + ". Without an older drive that reads " + them + ", nobody can restore from " + them + ", check " + them + " or copy " + them + "."
	return s + " Keep the old drive until everything on " + them + " is moved and checked."
}

func MigrationOption(generation, size string, found bool) string {
	s := generation + " · " + size
	if found {
		s += " (found)"
	}
	return s
}

func MigrationBothNote(old string) string {
	return "The " + old + " drive finishes open " + old + " tapes and makes copies between the two."
}

func MigrationOne(to string) string   { return "The " + to + " drive replaces it" }
func MigrationIfOne(to string) string { return "If the " + to + " drive replaces it" }

func MigrationWith(to string) string   { return "With " + to }
func MigrationYours(old string) string { return "Your " + old }

// MigrationNoTapes is what replacing the drive changes when there is no tape yet.
const MigrationNoTapes = "Nothing changes for your tapes, because there are none yet."

func MigrationReadOnly(old string) string {
	return "Every " + old + " tape becomes read only, including the open ones."
}

func MigrationCloses(name, tape, free, next, to string) string {
	return name + " (" + tape + ") closes with " + free + " unused, and " + next + " starts on " + to + "."
}

// MigrationStays is for an open tape that the new drive cannot even read.
func MigrationStays(name, tape, old, to string) string {
	return name + " (" + tape + ") stays as it is, because only an " + old + " drive can read it or add to it. What is new starts on " + to + "."
}

func MigrationUncopied(copies string, one bool) string {
	is := " are"
	if one {
		is = " is"
	}
	return copies + is + " missing that nobody can make without the old drive. Let it make them before you sell it."
}

func MigrationStuck(volume, next, to string) string {
	return volume + " stays as it is and gets nothing new, and " + next + " starts on " + to
}

func MigrationChainEnds(name, tape, to string) string {
	return "The " + name + " chain on " + tape + " ends. The next snapshot starts a new chain on " + to + " with a full copy."
}

// MigrationBlankOld has the blank tapes, such as "3 blank LTO-5 tapes".
func MigrationBlankOld(tapes, old string) string {
	return "Your " + tapes + " can't be written any more. Keep them for a second " + old + " drive, or give them away."
}

func MigrationKeepsReading(to string) string {
	return "Restores and checks keep working: the " + to + " drive reads all of your tapes."
}

func MigrationStopsReading(to, old string) string {
	return "The " + to + " drive can't read " + old + " tapes, so nothing can read them any more."
}

func MigrationKeepsWriting(to, old string) string {
	return "The " + to + " drive also writes " + old + " tapes, so open volumes and chains go on, and blank " + old + " tapes can still be used."
}

func MigrationWas(size string) string { return "was " + size }

func MigrationLabels(end, example string) string {
	return "new labels end in " + end + ", e.g. " + example
}

// These have the old drive that goes on, or "".

func MigrationOldReadOnly(to, old string) string {
	if old != "" {
		return "on " + to + "; the " + old + " drive can still add to them"
	}
	return "on " + to
}

func MigrationOldWritable(to string) string { return "on " + to + " too, so they can still be filled" }

// MigrationOldSome has the generations that the new drive can write.
func MigrationOldSome(to, writable string) string {
	return "on " + to + ", which adds only to the " + writable + " tapes"
}

func MigrationOldUnreadable(to, tapes, old string) string {
	if old != "" {
		return "on " + to + ", so everything on the " + tapes + " tapes needs your " + old + " drive"
	}
	return "on " + to + ", so you would need another drive that reads " + tapes + " tapes to restore from them"
}

// MigrationTooSlow has the lowest speed at which the new drive can write.
func MigrationTooSlow(rate, to, slowest string) string {
	return "your network gives about " + rate + ". An " + to + " drive cannot write more slowly than " + slowest + ", so network data goes through /staging first."
}

func MigrationFastEnough(rate string) string {
	return "your network gives about " + rate + ". The drive can slow down that far, so network data goes straight to tape."
}

func MigrationBuy(count, to string) string { return "Buy " + count + " × " + to }

// MigrationBuyNote has the volumes that begin on the new generation. ifMerged is how many
// tapes a merge needs, or "".
func MigrationBuyNote(volumes []string, ifMerged string) string {
	var parts []string
	if len(volumes) > 0 {
		parts = append(parts, "for "+and(volumes))
	}
	if ifMerged != "" {
		parts = append(parts, ifMerged+" in all if you merge the old tapes")
	}
	return strings.Join(parts, " · ")
}

func MigrationChainOf(collection string) string { return "the new chain of " + collection }

// MigrationBuyOld has tapes such as "2 LTO-5 tapes".
func MigrationBuyOld(tapes string) string {
	return "Buy " + tapes + " too, for the copies that the old drive makes"
}

// MigrationFrees has "2" and "3 blank LTO-5 tapes", or an empty string in place of the
// first for all of them.
func MigrationFrees(freed, blank string) string {
	if freed == "" {
		return "The jobs in the queue then don't need your " + blank + "."
	}
	return "The jobs in the queue then don't need " + freed + " of your " + blank + "."
}

// The table. A volume is such as "Vol. 3".

func MigrationFilling(volume, old, free string) string {
	return volume + " filling on " + old + ", " + free + " free"
}

func MigrationChainNow(old, tape, free string) string {
	return "chain on " + old + " " + tape + ", " + free + " free"
}

func MigrationFull(volumes string, one bool) string {
	if one {
		return volumes + " full"
	}
	return volumes + " full volumes"
}

func MigrationWaiting(size string) string { return size + " waiting" }

func MigrationOnlyOld(volume, old string) string {
	return volume + " can only be finished in the " + old + " drive"
}

func MigrationEither(volume string) string { return volume + " can be finished in the new drive too" }

func MigrationClosed(volume, next, to string) string {
	return volume + " closes, and " + next + " starts on " + to
}

func MigrationNoChain(to string) string {
	return "A chain can't continue on " + to + ". A new one starts with a full copy"
}

func MigrationChainGoesOn(to string) string { return "The chain can go on in the " + to + " drive" }
func MigrationStarts(volume, to, size string) string {
	return volume + " starts on " + to + ", room for " + size
}
func MigrationNext(to string) string { return "Next volume goes to " + to }
func MigrationStraight(volume, to string) string {
	return volume + " straight on " + to
}
func MigrationMerged(name, barcode string) string { return "Moves to " + barcode + " as " + name }

func MigrationFinishOpen(volume, old, next, to string) string {
	return "Finish " + volume + " on " + old + ", then " + next + " on " + to
}
func MigrationCloseOpen(volume, next, to string) string {
	return "Close " + volume + " now, " + next + " on " + to
}
func MigrationStartAt(volume, to, size string) string {
	return "Start " + volume + " on " + to + " at " + size
}
func MigrationStartNow(volume, to string) string { return "Start " + volume + " on " + to + " now" }

// MigrationNewChain has the day of the next snapshot, or "".
func MigrationNewChain(to, day string) string {
	if day == "" {
		return "New chain on " + to + " with the next snapshot"
	}
	return "New chain on " + to + " from " + day
}

func MigrationKeepChain(tape, old string) string { return "Keep adding to " + tape + " on " + old }

func MigrationHistory(tape, old string, both bool) string {
	if both {
		return tape + " stays as history, readable on both drives"
	}
	return tape + " stays as history, readable in the " + old + " drive"
}

// The old tapes.

// MigrationLater has the first generation that does not read the oldest tapes, or "". moves is
// true if tapeshelf can copy the old tapes to new ones.
func MigrationLater(to, never, old, oldest string) string {
	s := old + " tapes stay readable on " + to + "."
	if never != "" {
		s += " Moving them is optional today, but required before " + never + ": that generation can't read " + oldest + " at all."
	}
	return s
}

func MigrationNeedsOld(to, old string) string {
	return to + " can't read " + old + " tapes, so they need a drive that does until they are moved. They stay in the catalog until every file on the new tapes is checked."
}

// MigrationUnchecked is for old tapes that no drive would read.
func MigrationUnchecked(old string) string {
	return "Nobody can check the " + old + " tapes or restore from them as long as no drive that reads them is connected."
}

func MigrationKeepNote(never string) string {
	s := "A yearly check makes sure they still read."
	if never != "" {
		s += " tapeshelf reminds you before you'd buy an " + never + "."
	}
	return s
}

func MigrationMerge(to string) string { return "Merge onto " + to + " now" }

// MigrationMergeNote has the volumes and how long it takes to copy them.
func MigrationMergeNote(volumes []string, tapes, time string, direct bool) string {
	way := "Direct copy between the drives, "
	if !direct {
		way = "One old tape at a time through /staging, "
	}
	return and(volumes) + " → " + tapes + ". " + way + time + "; every file is checked before the old tapes are replaced. Old volume numbers stay on the labels."
}

func MigrationCannotMerge(to string) string {
	return "Not possible with the " + to + " drive alone, because it can't read the old tapes."
}

func MigrationNoGain(to string) string {
	return "Not worth it: the full volumes would need as many " + to + " tapes as they have now."
}

const MigrationNothingToMerge = "There is nothing on your old tapes yet."

func MigrationMergeAndKeep(old string) string {
	return "Merge, then keep the " + old + " tapes as a second copy"
}

func MigrationOldOnly(old string) string { return "Keep writing to " + old + " only" }

// MigrationNeeds is also for a chain, which begins with the next snapshot.
func MigrationNeeds(tapes string, chain bool) string {
	if chain {
		return "Needs " + tapes + " by the next snapshot"
	}
	return "Needs " + tapes + " now"
}

func MigrationNoDrive(to string) string {
	return "There is nothing to apply before an " + to + " drive is connected."
}

// The new tapes.
const (
	MoveIntro       = "tapeshelf designs the new tapes from everything already on the old ones, copies them, checks every file and only then swaps them in the library. Old tapes stay untouched until you decide what to do with them."
	MoveCollections = "1 · Collections"
	MoveNewTapes    = "2 · New tapes, as designed"
	MoveFrom        = "Copy from"
	MoveDirect      = "Old tapes, drive to drive"
	MoveStaged      = "One old tape at a time through /staging"
	MoveFromNote    = "The old tapes are the source, not the NAS: they hold every version and every deleted file. If an old tape can't read a file, tapeshelf takes it from the NAS, but only when its sha256 matches the catalog."
	MoveOld         = "from old tapes, in the same order"
	MoveAdded       = "waiting files, added after the replacement"
	MoveNone        = "No collection is chosen"
	MoveNoneNote    = "Tick a collection on the left to see its new tape."
	MoveNothing     = "There is nothing to move"
	MoveNothingNote = "No collection has files on tapes of an older generation."
	MoveBack        = "Back"
	MoveAllBegun    = "Every chosen collection is under way or done."
	MoveStop        = "you can stop after any tape"
	MoveSee         = "How far it is"

	MoveUpToDate    = "Nothing waits, so nothing new is added"
	MoveFolderOrder = "Folders stay in their order"
	MoveChain       = "All snapshots of the chain stay together"
)

func MoveTitle(to string) string { return "Move collections to " + to }

// MoveSummary has tapes such as "3 LTO-5 tapes" and "1 LTO-7".
func MoveSummary(old, tapes, size string) string {
	return old + " → " + tapes + " · " + size
}

// MoveChainOn has the tapes with snapshots. Several of them can be of one chain or of several ones.
func MoveChainOn(size string, tapes ...string) string {
	if len(tapes) == 1 {
		return "Snapshot chain on " + tapes[0] + " · " + size
	}
	return "Snapshots on " + And(tapes...) + " · " + size
}

func MoveNotSnapshots(to string) string {
	return "Snapshots are not moved: the next one starts a fresh chain on " + to + ", and the old chain stays as history."
}

func MoveStraight(to string) string { return "Nothing on tape yet, Vol. 1 goes straight to " + to }

func MoveDesign(old, tapes, size string) string {
	return old + " → " + tapes + " · " + size + " · each collection still on its own tape"
}

// MoveUsed has how much is used of the capacity, such as "4.20 of 5.73 TB".
func MoveUsed(used, free string) string {
	return used + " · " + free + " free for new items"
}

func MovePart(volume, tape string) string { return volume + " · " + tape }
func MoveNew(size string) string          { return size + " new" }
func MovePartOf(part, size string) string { return part + ", " + size }

func MoveReplaces(tapes, old, volumes string) string {
	return "Replaces " + tapes + " (" + old + " " + volumes + ") after every file is checked"
}

func MoveReplaced(tapes, old, volumes string) string {
	return "Replaced " + tapes + " (" + old + " " + volumes + ")"
}

func MoveItemOrder(volumes string) string {
	return "Items stay in the order they were archived, so " + volumes + " read like before"
}

func MoveComesAlong(size string) string {
	return size + " of new items follow after the replacement, with the next ordinary job"
}

func MoveInstead(size, volume string) string {
	return "The " + size + " waiting for " + volume + " goes here after the replacement, no " + volume + " needed"
}

// MoveKeptFiles has a number such as "9 files".
func MoveKeptFiles(files string, one bool) string {
	if one {
		return files + " that you deleted from the NAS is still kept, as on the old tapes"
	}
	return files + " that you deleted from the NAS are still kept, as on the old tapes"
}

func MoveDuplicates(name string) string {
	return "Duplicates are skipped only inside " + name + ", so restoring from it never needs another tape"
}

func MoveNaming(capacity string) string {
	return "Each new tape becomes the open volume of its collection, so new items keep going there until " + capacity + " is full."
}

// MoveNamingLike, the name of the new tape of the first collection with several old tapes, and
// MoveNamingAfter are one sentence.
const MoveNamingLike = "A merged tape is named after the volumes it holds, like "

func MoveNamingAfter(next string) string {
	return ", so old notes still make sense. The next new volume is " + next + "."
}

// MoveNeeds has the new tapes, such as "4 blank LTO-7 tapes".
func MoveNeeds(tapes, time, limit string) string {
	s := "Needs " + tapes + " · " + time + " of copying"
	if limit != "" {
		s += ", " + limit
	}
	return s + " · " + MoveStop
}

func MoveLimit(old, rate string) string {
	return "limited by the " + old + " drive reading at " + rate
}

func MoveStart(collection string) string { return "Start with " + collection }

func MoveNoRoom(dir, free, needed string) string {
	return dir + " has " + free + " free, and the largest old tape needs " + needed + "."
}

func MoveUnreadable(to, old string) string {
	return "The " + to + " drive can't read " + old + " tapes, so nothing can be copied with it alone. Keep the " + old + " drive as well, or choose another generation."
}

func MoveNoDrive(to string) string {
	return "This is only a design. Copying needs an " + to + " drive."
}

// One collection on its way.
const (
	MovedBack       = "Plan"
	MovedWaitsForOK = "checked · waiting for you"
	MovedReplaced   = "replaced"
	MovedQueued     = "in the queue"
	MovedEndedEarly = "ended early"

	MoveCheckedFirst = "Nothing has begun. The old tapes stay in the catalog until every file on the new one is checked and you press Replace."
	MovedNothing     = "Nothing to move"

	MovedWrote       = "Wrote /_tapeshelf/ on the new tape"
	MovedReadBack    = "Read back the whole new tape"
	MovedCompared    = "Compared every file with the catalog"
	MovedWriting     = "Write /_tapeshelf/ on the new tape"
	MovedReading     = "Read back the whole new tape"
	MovedComparing   = "Compare every file with the catalog"
	MovedWhyRead     = "Every byte is read again, so that nobody has to trust the writing."
	MovedWhyCompare  = "Only if the sha256 of each file matches what was archived, the new tape can replace the old ones."
	MovedWhyWrite    = "With the catalog, the manifests of the old tapes and instructions, so the tape explains itself."
	MovedSteps       = "How far it is"
	MovedJobs        = "Pause or cancel it on the page Jobs"
	MovedSafe        = "Until every file is checked and you press Replace, the old tapes stay in the catalog. They are only read, so you can stop at any time without losing anything."
	MovedEnded       = "The move ended early. Nothing has changed: the old tapes are in the catalog as before, and you can start again."
	MovedToPlan      = "See the plan"
	MovedReplace     = "Replace in the library"
	MovedInLibrary   = "Replaced in the library"
	MovedReplaceNow  = "Replace in library"
	MovedInCatalog   = "in catalog"
	MovedChange      = "change"
	MovedPrintLabel  = "Print new label"
	MovedMark        = "Mark the old tapes"
	MovedChip        = "Cartridge chip"
	MovedOnTape      = "On the tape"
	MovedNote        = "/_tapeshelf/REPLACED.txt"
	MovedSticker     = "Sticker over the old label"
	MovedMarkLater   = "Mark later"
	MovedMarkNext    = "next"
	MovedMarkWriting = "marking"
	MovedMarkWaiting = "waiting"
	MovedMarkDone    = "marked"
	MovedMarkNote    = "Only the small index area is written; the data stays exactly as it was. A write-protected tape gets only the chip name and the sticker. If you'd rather not insert them now, they're marked the next time they're in the drive, for example at the yearly check."
	MovedStickerOnly = "No drive that you have can write to the old tapes, so only the sticker can say it. The data stays exactly as it was."
	MovedOnNew       = "On the new tape"
	MovedLabel       = "Label"
	MovedBarcode     = "Barcode"
	MovedUsed        = "Used"
	MovedFolder      = "/_tapeshelf/"
	MovedPause       = "you can stop between collections"
	MovedProgress    = "Data moved and checked"
)

// MovedTitle has what is said about it, such as "not started".
func MovedTitle(name, to, state string) string {
	if state == "" {
		return name + " → " + to
	}
	return name + " → " + to + ": " + state
}

const (
	MovedNotStarted = "not started"
	MovedCopying    = "copying"
	MovedVerifying  = "checking"
	MovedReady      = "checked, ready to replace"
	MovedIsReplaced = "moved"
)

// MovedHolds has the new tapes, the name of the old volumes and what waits for them, or "".
func MovedHolds(tapes, name, waiting string, one bool) string {
	s := "The new tapes " + tapes + " hold"
	if one {
		s = "The new tape " + tapes + " holds"
	}
	s += " every file of " + name + ". Nothing changes in the library until you press Replace"
	if waiting != "" {
		s += ", and the " + waiting + " of new items that wait go on it afterwards"
	}
	return s + "."
}

func MovedSince(day, tapes string) string {
	return "Since " + day + ", restores, checks and new items use " + tapes + "."
}

func MovedWill(old, tapes string) string {
	return "Everything on " + old + " goes onto " + tapes + ". The old tapes are only read."
}

func MovedNothingNote(name string) string {
	return name + " has no tape of an older generation, so there is nothing to copy or to replace."
}

func MovedNotInPlan(name string) string {
	return name + " is not chosen in the plan. Its old tapes stay in the catalog as they are."
}

// MovedExample is for sample data from another moment than the rest.
func MovedExample(name string) string {
	return "An example from some weeks later: " + name + " was copied and checked, and waits for an answer. The other pages of this sample data show the day before anything began."
}

func MovedCopied(size, tapes string) string { return "Copied " + size + " from " + tapes }
func MovedCopy(size, tapes string) string   { return "Copy " + size + " from " + tapes }

func MovedOrder(tapes []string) string { return strings.Join(tapes, " → ") + " read in order" }

func MovedEveryByte(tapes, to string) string {
	return "Every byte of " + tapes + " read again in the " + to + " drive · 0 errors"
}

func MovedMatches(files, items string) string {
	s := files
	if items != "" {
		s += " · " + items
	}
	return s + " · sha256 of each one matches what was archived"
}

func MovedWroteWhat(old, name string) string {
	return "New manifest, a catalog copy, the old manifests of " + old + " under history/, and the name " + name + " in the cartridge chip"
}

// MoveLeaves is about a damaged older copy, which a move does not read. files are those that only this tape has, such
// as "2 files", or "" if the catalog knows none.
func MoveLeaves(tape, files string) string {
	if files == "" {
		return "The move does not read " + tape + ", which is marked as damaged"
	}
	return "The move leaves " + files + " behind on " + tape + ", which is marked as damaged"
}

// MoveLeavesNote says what somebody can do about it, before the job or when it is done. noEnd is for a tape without
// an end of data.
func MoveLeavesNote(tape string, files, unlisted, done, noEnd bool) string {
	text := tape + " is an older copy, and a move reads only tapes that count."
	if files {
		text += " Nothing else has what is left there."
	}
	if unlisted {
		text += " It can have files that the catalog does not know."
	}
	if noEnd {
		text += " " + noEndNever
	} else if !done {
		text += " If a check reads all of it without an error, it counts again, and the move takes these files along."
	}
	if files {
		text += " Restore what only it has, to a folder of a collection, so that it goes on another tape: “Find and restore” asks before it reads a damaged tape."
	}
	if unlisted {
		yourself := UnlistedYourself
		if noEnd {
			yourself = OtherNoRepair
		}
		return text + " A check adds what it can read of these files to the catalog, and only then a restore can bring them back. " + yourself
	}
	if noEnd {
		return text + " " + OtherNoRepair
	}
	return text + " You can also read the tape without tapeshelf. " + RecoveryWithoutNote
}

// MovedHard has files such as "2 files" and where they were, "T001 (PS5 Vol. 1)".
func MovedHard(files, tape string) string {
	return files + " could not be read from " + tape
}

const MovedHardNote = "They were taken from the NAS instead; their sha256 matches the catalog, so the copy is exact."

func MovedPoints(name, tapes string) string {
	return "The catalog points every " + name + " file to " + tapes + ", and new items go there too. Restores, checks and copies use it from then on."
}

func MovedOldTapes(tapes string) string { return "The " + tapes }

// What becomes of an old tape. done is true after the replacement.

func MovedBecomes(copy, volume string, done bool) string {
	if done {
		return "is copy " + copy + " of " + volume + " now"
	}
	return "becomes copy " + copy + " of " + volume + ", which has none now"
}

func MovedHasCopy(volume, tape string, done bool) string {
	return notNeeded(done) + volume + " already has another copy, " + tape
}

func MovedEnough(name string, done bool) string {
	return notNeeded(done) + name + " keeps one copy, and that is on the new tape"
}

func notNeeded(done bool) string {
	if done {
		return "is not needed any more: "
	}
	return "is not needed after that: "
}

func MovedAndHard(files string) string { return ", and " + files + " could not be read from it" }

const MovedAfter = "A tape that is not needed stays as it is. You decide later whether to reuse it."

func MovedMarkWhy(name string) string { return "so nobody mistakes them for the current " + name }

func MovedCopyOf(copy, tapes string) string { return "copy " + copy + " of " + tapes }
func MovedReplacedBy(tapes string) string   { return "replaced by " + tapes }

// MovedTxt has what the tape is now, or "".
func MovedTxt(tapes, now string) string {
	s := "replaced by " + tapes
	if now != "" {
		s += ", now " + now
	}
	return s
}

func MovedStickerCopy(copy, name, tapes string) string {
	return "COPY " + copy + " · main tape is " + name + " (" + tapes + ")."
}

func MovedStickerRetired(tapes string, one bool) string {
	if one {
		return tapes + " gets RETIRED."
	}
	return tapes + " get RETIRED."
}

func MovedInDrive(old string, replaced bool) string {
	if replaced {
		return "in the " + old + " drive, marked as soon as it is free"
	}
	return "still in the " + old + " drive, marked right after Replace"
}

func MovedBeingMarked(old string) string {
	return "in the " + old + " drive, its note is being written now"
}

// MovedInterrupted is for a tape that is still in the drive after its note was interrupted.
func MovedInterrupted(old string) string {
	return "in the " + old + " drive, but its note was interrupted: eject the tape and insert it again"
}

// MovedOnlyReads is for a tape in a drive that writes no note, because its role is to read.
func MovedOnlyReads(other string) string {
	return "in a drive that only reads: eject it and insert it in the other one, " + other
}

func MovedInsert(old string) string { return "insert it in the " + old + " drive" }

const (
	MovedChipOnly    = "only the chip and the sticker: the tape itself could not get the file"
	MovedFileOnly    = "only the file on the tape and the sticker: the chip could not get the name"
	MovedNeedsMark   = "only the sticker"
	MovedMarkedLater = "marked the next time it is in a drive"
	MovedLacksNote   = "Nobody had them any more: neither the old tape, nor the NAS, nor another copy. Replace says that you know this."
	MovedLacksList   = "See which ones"
)

// MovedLacks has a number such as "2 files".
func MovedLacks(tape, files string, one bool) string {
	if one {
		return files + " is missing on " + tape
	}
	return files + " are missing on " + tape
}

// MovedReplaceLacking asks before the new tapes take the place of the old ones without some files.
func MovedReplaceLacking(files string, one bool) string {
	are := "are"
	if one {
		are = "is"
	}
	return files + " " + are + " missing on the new tapes, because nobody had them. " + movedAllTheSame
}

// MovedReplaceLeaving asks before old tapes are replaced although files stay behind on damaged ones. asked is the
// question of MovedReplaceLacking, or "". files is such as "2 files", and on has their tapes; both are "" if the catalog
// knows none. unknown has the tapes of which nobody knows everything, or is "".
func MovedReplaceLeaving(asked, files, on, unknown string, one bool) string {
	text := strings.TrimSuffix(asked, movedAllTheSame)
	if files != "" {
		stay := "are only on " + on + " and stay behind there"
		if one {
			stay = "is only on " + on + " and stays behind there"
		}
		text += files + " " + stay + ", because a move does not read an older copy that is marked as damaged. "
	}
	if unknown != "" {
		text += "Nobody knows everything that is on " + unknown + ", and the move did not read it. "
	}
	return text + movedAllTheSame
}

const movedAllTheSame = "Replace the old tapes all the same?"

// MovedKeeping says what happens to old tapes that the collection could use as copies.
func MovedKeeping(keep bool) string {
	if keep {
		return "an old tape stays as a copy where one is missing"
	}
	return "no old tape stays as a copy"
}

func MovedNotKept(volume string) string {
	return "is not needed after that, because you keep no old tape: " + volume + " has one copy less than it should"
}

func MovedPrint(stickers string) string { return "Print " + stickers }

func MovedOf(n, all string) string { return "Migration · " + n + " of " + all }

func MovedNext(tape, to string) string { return "next: insert " + tape + " + blank " + to }

func MovedSoFar(amounts string) string { return amounts + " moved · " + MovedPause }

func MovedWhat(old string) string {
	return "new manifest · catalog copy · history/ of " + old
}

// And joins names: "PS5, PS4 and Photos".
func And(names ...string) string { return and(names) }

// AndMore has the first of many names and how many more there are.
func AndMore(names []string, more string) string {
	return strings.Join(names, ", ") + " and " + more + " more"
}

func and(names []string) string {
	last := len(names) - 1
	if last < 1 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
