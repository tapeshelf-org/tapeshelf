package copy

// The page Choose items.
const (
	ChooseIntro   = CollectionChoose + ". What is ticked goes on tape. What is not stays in the collection for later: still scanned and shown, but no tape is planned for it."
	ChooseCancel  = "Cancel"
	ChooseSave    = "Save"
	ChooseDiscard = "Discard my changes"

	ChooseOutdatedYours = " Your changes are not saved. They are on top of it, so look once more before you save."
)

// ChooseTitle is the title of the browser tab.
func ChooseTitle(name string) string { return CollectionChoose + " · " + name }

func ChooseNoChoice(name string) string {
	return name + " is a collection of snapshots. A snapshot has everything, so there is nothing to choose."
}

func ChooseOutdated(name string) string {
	return name + " was changed somewhere else in the meantime. This is how it is now."
}
func ChooseTooMany(count string) string {
	return "The last change was not taken, because that would be more than " + count + " single changes. Save these first, or tick a whole folder and then the exceptions."
}
func ChooseGone(items string, one bool) string {
	if one {
		return "One item that you had changed is not there any more."
	}
	return items + " that you had changed are not there any more."
}

// The folders.
const (
	ChooseFolders = "Folders"
	ChooseLevel   = "level"
	ChooseLevels  = "levels"
	ChooseNoItems = "no items"
)

func ChooseDepth(levels string) string {
	return "The box of a folder ticks everything in it. Items are " + levels + " deep, and an item always goes on tape whole."
}
func ChooseEverythingIn(folder string) string   { return "Everything in " + folder }
func ChooseAllOf(items string) string           { return "all " + items }
func ChooseNoneOf(items string) string          { return "none of " + items }
func ChooseSomeOf(some, items string) string    { return some + " of " + items }
func ChooseOnTape(count string) string          { return count + " on tape" }
func ChooseNotOnTape(count, size string) string { return count + " not on tape, " + size }
func ChooseMoreFolders(count string) string {
	return "And " + count + " more. Filter by name to find what is in them."
}

// The items of a folder.
const (
	ChooseItems       = "Items"
	ChooseItem        = "Item"
	ChooseSize        = "Size"
	ChooseLastChange  = "Last change"
	ChooseState       = "Status"
	ChooseBox         = "Goes on tape"
	ChooseFilter      = "Filter by name"
	ChooseShow        = "Show"
	ChooseShowOpen    = "Not on tape yet"
	ChooseShowWaiting = "Waiting"
	ChooseShowLater   = "Later"
	ChooseShowOnTape  = "On tape"
	ChooseShowAll     = "Everything"
	ChooseUntickAll   = "Untick all"
	ChooseNewer       = "Newer"
	ChooseOlder       = "Older"
	ChooseNewestFirst = "newest first"
	ChooseHint        = "Shift-click ticks a range. “Tick all” takes everything that the folder and the filter show, also what is on another page."

	ChooseIsOnTape  = "on tape"
	ChooseIsQueued  = "queued"
	ChooseIsWaiting = "waiting"
	ChooseIsLater   = "later"
	ChooseIsWritten = "being written"
	ChooseNotSaved  = "not saved yet"

	ChooseEverythingOnTape = "Everything in this collection is on tape."
	ChooseUnscanned        = "Not all folders of this collection were scanned yet."
	ChooseFolderUnscanned  = "Not all of this folder was scanned yet."
	ChooseNewAppear        = "New items appear here after the next scan."
	ChooseFolderOnTape     = "Everything in this folder is on tape."
	ChooseNoneLater        = "Nothing in this folder was kept for later when you opened the page or saved it last."
	ChooseNoneOnTape       = "Nothing in this folder is completely on tape yet."
	ChooseNothingFound     = "No scan has found anything in this collection yet."
	ChooseFirst            = "The first scan"
	ChooseFirstScan        = "A scan is looking into this collection for the first time. Its items appear here when the scan is done."
	ChooseFirstDone        = "The scan is done. The items are being loaded."
	ChooseNoFolders        = "This collection has no folder yet."
	ChooseEmpty            = "There are no items in this folder."
)

func ChooseFilterIn(folder string) string { return "Filter in " + folder + "/…" }
func ChooseTickAll(count string) string {
	if count == "" {
		return "Tick all"
	}
	return "Tick all " + count
}
func ChoosePage(number string) string     { return "page " + number }
func ChooseNewPart(size string) string    { return size + " of it not on tape" }
func ChooseNoneNamed(names string) string { return "Nothing here has “" + names + "” in its name." }
func ChooseFound(items, names string, all bool) string {
	if all {
		return items + " with “" + names + "”"
	}
	return "More than " + items + " with “" + names + "”"
}

// With this choice.
const (
	ChooseSummary  = "With this choice"
	ChooseNow      = "Goes on tape"
	ChooseLater    = "Later"
	ChooseQueue    = "queue"
	ChooseUnsaved  = "not saved yet"
	ChooseNothing  = "Nothing of this collection goes on tape."
	ChooseNoDrive  = "Without a drive that writes, nobody can say how many tapes this takes."
	ChooseNoPlan   = "No tape is planned for this collection at the moment. The choice is kept for the day when it starts."
	ChooseJobNext  = "The job that is next in the "
	ChooseScanning = "A scan is running. The sizes here are those of the last finished scan."

	ChooseNewChanged = "new items changed"
)

func ChooseWas(size string) string { return "it was " + size }
func ChooseStatus(now, later string) string {
	return now + " goes on tape, " + later + " is for later."
}
func ChooseChanged(items string) string      { return items + " changed" }
func ChooseFree(size string) string          { return size + " of it stays free" }
func ChooseOpenVolume(size string) string    { return size + " goes there" }
func ChooseAsBefore(tapes string) string     { return tapes + ", as before" }
func ChooseInsteadOf(tapes, n string) string { return tapes + " and not " + n }
func ChooseBlank(count string, one bool) string {
	if one {
		return count + " blank tape"
	}
	return count + " blank tapes"
}
func ChooseMoreVolumes(count string, one bool) string {
	if one {
		return "and " + count + " more tape"
	}
	return "and " + count + " more tapes"
}
func ChooseThreshold(size string) string {
	return "A new volume begins by itself when " + size + " are waiting."
}

// Around the word "queue", which is a link.
func ChooseJobAt(place string) string { return "The job that is " + place + " in the " }

// ChooseJobAhead is for a job that has a drive already, such as one that waits for its tape.
func ChooseJobAhead(job string) string { return job + " ahead of the " }
func ChooseJobFollows(amount string) string {
	return " has not begun, so it follows the choice: " + amount + "."
}
func ChooseJobsFollow(more string, one bool, amount string) string {
	if one {
		return " has not begun, and neither has another one, so they follow the choice: " + amount + "."
	}
	return " has not begun, and neither have " + more + " others, so they follow the choice: " + amount + "."
}
func ChooseReadBack(duration string) string { return duration + " plus read-back" }
func ChooseJobLeaves(jobs string) string    { return jobs + " has nothing left to write and leaves the " }
func ChooseJobLeft(tapes string, one bool) string {
	if tapes == "" {
		return "."
	}
	if one {
		return ". The number " + tapes + " is free again."
	}
	return ". The numbers " + tapes + " are free again."
}

func JobNumber(number string) string { return "Job #" + number }

func ChooseWriting(job, tape string) string {
	return job + " is writing items of this collection to " + tape + ". The list for this tape was made when it began, so a choice does not change it."
}

// New items, and what comes afterwards.
const (
	ChooseNew      = "New items"
	ChooseNewNow   = "go on tape by themselves"
	ChooseNewLater = "wait until I tick them"
	ChooseNewNote  = "What a scan finds from now on. Choose waiting for a collection that you archive by hand, such as a year when it is over."

	ChooseOnce     = "Once it is on tape"
	ChooseOnceText = "An item counts as on tape when it has been written and read back. You can then delete it from the NAS, even a whole folder: the catalog still lists it, with its tape."
)

func ChooseOnceCopies(name, copies string, one bool) string {
	text := name + " keeps " + copies
	if one {
		text += ", so that tape is then the only one"
	}
	return text + ". tapeshelf itself never deletes anything on the NAS."
}
