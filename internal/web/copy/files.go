package copy

// The pages about files: by collection, by tape, and Find and restore.
const (
	FilesBrowse       = "Browse by" // read out by screen readers
	FilesByCollection = "By collection"
	FilesByTape       = "By tape"
	FilesSearch       = "Search"

	FilesIntro       = "Everything the catalog knows: every file ever archived, where it is on tape, and whether it is still on the NAS. No tape needed to browse."
	FilesOnTape      = "Files on a tape"
	FilesOnTapeIntro = "Everything on one tape, read from the catalog. The tape can stay on the shelf."
	Restore          = "Find and restore"
	RestoreIntro     = "Search every file that was ever written to tape. The catalog answers instantly; a tape is needed only for the restore itself."

	FilesCollection   = "Collection"
	FilesTape         = "Tape"
	FilesShow         = "Show"
	FilesNoCollection = "There is no collection yet, so the catalog has no files."
	FilesNoTape       = "No tape has been written yet, so there is nothing to look at. The files that wait are under By collection."
	FilesCreate       = "Go to Collections"
)

// The folders and the list of a collection.
const (
	FilesFolders    = "Folders"
	FilesAllFolders = "All folders"
	FilesList       = "Files in this folder"
	FilesOther      = "More folders are in the list."
	FilesNotesMore  = "decides which of them go on tape."

	FilesStatus       = "Which files"
	FilesStatusAll    = "All files"
	FilesStatusOnTape = "Only on tape"
	FilesStatusWaits  = "Not on tape yet"
	FilesStatusLater  = "Later"
	FilesStatusGone   = "Deleted from NAS"

	FilesColumnName   = "Name"
	FilesColumnSize   = "Size"
	FilesColumnOnTape = "On tape"
	FilesColumnStatus = "Status"

	FilesNext    = "Show next 50"
	FilesFirst   = "Back to the beginning"
	FilesGoOn    = "Go on looking"
	FilesLegend  = "“On tape” lists every tape that holds the file, copies included; “only copy” means it is gone from the NAS and no other tape has it."
	FilesEmpty   = "This folder has no files."
	FilesNoMatch = "Nothing in this folder matches the filter."
	FilesLooking = "The catalog is large, and only a part of it has been looked through. Nothing matched there so far."
	FilesPartly  = "The catalog is large, and only a part of it has been looked through."

	FilesQueued     = "queued"
	FilesWaits      = "not on tape yet"
	FilesLater      = "later"
	FilesOnNAS      = "on NAS"
	FilesOnlyCopy   = "only copy"
	FilesGone       = "deleted from NAS"
	FilesMoved      = "moved on the NAS"
	FilesLeft       = "not in the collection any more"
	FilesLost       = "lost: on no tape that can be read"
	FilesNone       = "none"
	FilesInPack     = "in a pack"
	FilesLostTape   = "lost"
	FilesUnreadable = "cannot be used"
)

func FilesNotes(levels string) string {
	return "Items are " + levels + " deep, and each is kept whole on one tape."
}

// FilesInPackOf says where a file is in a pack. The catalog does not keep the name of the pack.
func FilesInPackOf(pack, offset, size string) string {
	return "inside a pack of " + pack + ", at byte " + offset + ". A restore reads only these " + size + "."
}
func FilesIn(name string) string              { return "Search in " + name }
func FilesShown(n string) string              { return n + " shown · sorted by name" }
func FilesOpenHere(name string) string        { return "Show the files of " + name + " here" }
func FilesCloseHere(name string) string       { return "Hide the files of " + name }
func FilesFromContents(kind string) string    { return kind + ", from its contents" }
func FilesAttribute(name, size string) string { return name + " (" + size + ")" }
func FilesMoreAttributes(n string) string     { return n + " more, too large to keep" }
func FilesQueuedFor(tape string) string       { return "queued for " + tape }
func FilesWriting(tape string) string         { return "being written to " + tape }
func FilesNew(n string) string                { return n + " new" }
func FilesMovedAway(files string) string      { return files + " moved" }
func FilesLostOf(files string) string         { return files + " lost" }
func FilesMovedSuchAs(path string) string     { return "moved, the first file to " + path }
func FilesDeleted(files string) string        { return files + " deleted from NAS" }
func FilesOn(tapes string) string             { return "on " + tapes }
func FilesOnTapes(n, tapes string) string {
	return n + " on " + tapes
}

// The details of a file.
const (
	FilesDetails     = "Details of the file"
	FilesChoose      = "Choose a file to see where it is."
	FilesItem        = "Item"
	FilesModified    = "Modified"
	FilesType        = "Type"
	FilesOwner       = "Owner"
	FilesAttributes  = "Attributes"
	FilesHash        = "sha256"
	FilesNotRead     = "not read yet"
	FilesWhere       = "On tape"
	FilesNowhere     = "No tape has this version."
	FilesNowhereYet  = "No tape has this version yet. It is " // and what a job does
	FilesNASLabel    = "On the NAS"
	FilesSame        = "same content"
	FilesNASGone     = "not there any more"
	FilesCopies      = "Copies"
	FilesVersions    = "Versions"
	FilesCurrent     = "current"
	FilesRestore     = "Restore"
	FilesRestoreOld  = "Restore this version"
	FilesCannot      = "It cannot be restored, because no tape that can be read has it."
	FilesCannotYet   = "There is nothing to restore yet: it is only on the NAS."
	FilesNeverHere   = "It was moved, and no tape has anything under this path. Select it where it is now."
	FilesOnlyDamaged = "Only a tape that is marked as damaged still has it. A restore asks before it reads that tape."
	FilesOnlyEarlier = "The last version is on no tape that can be read. An earlier one is, see Versions."
)

// FilesOnlyDamagedSome is about a selection of which only damaged tapes have a part.
func FilesOnlyDamagedSome(tapes string) string {
	return "Some of it is only on " + tapes + ", marked as damaged. The restore asks before it reads that."
}
func FilesMovedTo(path string) string        { return "moved to " + path }
func FilesVersion(n string) string           { return "Version " + n }
func FilesVersionOf(n, all string) string    { return "Version " + n + " of " + all }
func FilesBlock(block string) string         { return "block " + block }
func FilesInPackAt(offset string) string     { return "in a pack, at byte " + offset }
func FilesPart(size string) string           { return "a part of it, " + size }
func FilesWritten(date string) string        { return "written " + date }
func FilesWrittenBy(date, job string) string { return "written " + date + ", job #" + job }
func FilesSeen(at string) string             { return "seen " + at }
func FilesChecked(date string) string        { return "checked " + date }
func FilesShowOn(tape string) string         { return "Show on " + tape }

func FilesCopiesOf(have, wanted string, enough bool) string {
	if enough {
		return have + ", as the collection asks"
	}
	return have + " of " + wanted
}

// What a tape has.
const (
	TapeFilesOn       = "On this tape"
	TapeFilesOrder    = "Order"
	TapeFilesByFolder = "By folder"
	TapeFilesWritten  = "In the order written"
	TapeFilesPath     = "Path"
	TapeFilesWhere    = "Where on tape"
	TapeFilesOwn      = "/_tapeshelf/"
	TapeFilesOwnNote  = "tapeshelf's own files: README, manifest, catalog copy"
	TapeFilesEmpty    = "This tape has no files in this folder."
	TapeFilesFoot     = "Every tape holds one collection, shown on the right, plus tapeshelf's own folder."
	TapeFilesAll      = "All of the tape"
	TapeFilesUsed     = "Used"
	TapeFilesFull     = "full, closed"
	TapeFilesOpen     = "open"
	TapeFilesDate     = "Written"
	TapeFilesCopies   = "Copies"
	TapeFilesChecked  = "Checked"
	TapeFilesNever    = "not since it was written"
	TapeFilesRestore  = "Restore from this tape"
	TapeFilesCheck    = "Check now"
	TapeFilesSame     = "Same list without tapeshelf"
	TapeFilesSameFile = "/_tapeshelf/manifest.csv.zst"
	TapeFilesSameText = "has one line per file with path, size, date, sha256, item, block or pack and offset."
	TapeFilesLost     = "This tape is lost. The list says what was on it. Nothing can be restored from it."
	TapeFilesDamaged  = "This tape is marked as damaged, so nothing on it counts. What no other tape has can still be restored from it, after a question."
	TapeFilesOut      = "This tape does not count any more. The list says what was written to it. Nothing is restored from it."
	TapeFilesShown    = "shown in the order written"
	TapeFilesSnapshot = "The list has every file once. A snapshot tape can have earlier versions of it too."
)

func TapeFilesAt(place string) string { return "at " + place }
func TapeFilesOnWay(to string) string { return "on the way to " + to }
func TapeFilesUnknown(id string) string {
	return "There is no tape " + id + "."
}
func TapeFilesOlder(n string) string           { return "version " + n + ", not the last one" }
func TapeFilesSince(first, last string) string { return first + " – " + last }
func TapeFilesWanted(n string) string          { return "none, the collection keeps " + n }
func TapeFilesAllOK(date string) string        { return date + ", all files OK" }
func TapeFilesItemsOf(n, all string) string    { return n + " of " + all }

// Find and restore.
const (
	RestoreForm        = "Find files and restore them"
	RestoreFind        = "Title, name, folder or part of a path"
	RestoreFindFiles   = "Name, folder or part of a path" // where no summary has a title
	RestoreAll         = "All collections"
	RestoreInclude     = "Include"
	RestoreGoneToo     = "Also files deleted from the NAS"
	RestoreNASOnly     = "Only files still on the NAS"
	RestoreResults     = "Results"
	RestoreBrowsing    = "Files"
	RestoreNoTape      = "searched the catalog, no tape needed"
	RestorePreviews    = "photo previews come from tapeshelf"
	RestoreHow         = "Type a part of a name, or choose a collection to go through its folders. What you tick stays selected while you look for more."
	RestoreNothing     = "No file matches. Every word must be somewhere in the path; capital letters and accents do not matter."
	RestoreNothingGone = "Files that are deleted from the NAS are left out."
	RestoreLooking     = "Still looking. Nothing found so far."
	RestoreStop        = "Stop"
	RestoreStopped     = "Nothing found so far, but not everything has been searched."
	RestoreColumnPick  = "Select"
	RestoreNeeds       = "What the restore needs"
	RestoreColumnPath  = "Path"
	RestoreSelectShown = "Select all shown"
	RestoreOpen        = "Open"
	RestoreUp          = "Up"
	RestoreEverywhere  = "Look everywhere"
	RestoreClear       = "Select nothing"

	RestoreSame         = "still on the NAS"
	RestoreOnlyTape     = "deleted from the NAS"
	RestoreNotYet       = "not on tape yet, so there is nothing to restore"
	RestoreKeptForLater = "kept for later, so no tape has it"
	RestoreLostTapes    = "cannot be restored: no tape that can be read has it"
	RestoreDamagedMark  = "marked as damaged"
	RestoreNothingHere  = "no tape has anything under this path"

	// The hits in the summaries, above the files.
	FoundInSummaries = "In summaries"
	FoundPartly      = "Not everything is here yet: after an update, tapeshelf prepares the summaries for the search, which takes a minute or two."
	FoundDetails     = "Details"
	FoundSelectAll   = "Select all"
	FoundNotOnTape   = "not on tape yet"
	FoundForLater    = "kept for later"
	FoundNoCopy      = "no tape that can be read has it"
	FoundElsewhere   = "on tape under another path"
	FoundGone        = "deleted from NAS"
	FoundAbove       = "above, in summaries"
	FoundAboveTicked = "selected above, in summaries"
	RestoreGoTo      = "Go to the restore"
	RestoreGo        = "Restore"

	RestoreAlso     = "Also selected"
	RestoreInPhotos = "already in the selected months"
	RestoreGiveUp   = "Cannot be restored"
	RestorePanel    = "What to restore"
	RestoreNone     = "Nothing selected"
	RestoreTick     = "Tick files or folders to restore them."
	RestoreTo       = "Where to"
	RestoreOwnNote  = "Nothing on the NAS is touched. You move the files yourself."
	RestoreOriginal = "Back where they were"
	// RestoreConflict is a sentence with RestoreConflictEnd in it, which is a name.
	RestoreConflict      = "A file that's already there is kept; the restored one gets"
	RestoreConflictEnd   = ".restored"
	RestoreConflictAdded = "added."
	RestoreInDrive       = "in the drive"
	RestoreCannotRead    = "no drive here can read it"
	RestoreTape          = "Tape needed"
	RestoreTapes         = "Tapes needed"
	RestoreEstimate      = "The size is an estimate, because the catalog keeps only totals for folders with deleted or older files."
	RestoreButton        = "Restore · add to queue"
	RestoreChecking      = "Looking at the drives and at the folder…"
	RestoreLatest        = "Take the last versions instead"
	// RestoreDate begins the reason why a date is refused, such as "is before the first snapshot".
	RestoreDate = "The date"
	// RestoreOtherMissing is the error next to the field for another folder.
	RestoreOtherMissing = "Type the folder to which the files go."
	RestoreSnapshots    = "Snapshot collections"
	RestoreSnapshotHow  = "What each snapshot changed and deleted is on the page of the collection."
	RestoreAsOfNote     = "Files that the snapshot does not have are left out, and others come back in their version of that day. The exact numbers are next to the tapes."
)

// FoundSome is one of these states for some of the versions of a thing.
func FoundSome(n, state string) string { return n + " " + state }

// FoundVersions counts the versions of a thing.
func FoundVersions(n string) string { return n + " versions" }

// FoundVersionsOf is the same for somebody who does not see the thing next to it.
func FoundVersionsOf(title string) string { return " of " + title }

// FoundAllIn leads to all hits of a collection. n is how many there are, or "" if nobody knows.
// The first one of several begins with "All".
func FoundAllIn(n, collection string, one, more, first bool) string {
	switch {
	case n == "":
		return "More in " + collection
	case more && first:
		return "More than " + n + " in " + collection
	case more:
		return "more than " + n + " in " + collection
	case first && !one:
		return "All " + n + " in " + collection
	}
	return n + " in " + collection
}

// RestoreFound counts the results of a page. later says that others came before it.
func RestoreFound(n string, later, goesOn bool) string {
	text := n + " results"
	if n == "1" {
		text = "1 result"
	}
	switch {
	case later:
		return text + " on this page"
	case goesOn:
		return text + " so far"
	}
	return text
}
func RestoreIn(path string) string     { return "in " + path }
func RestoreOnTape(tape string) string { return "on " + tape }
func RestorePacked(size string) string {
	return "inside a pack: only these " + size + " are read, not the whole pack"
}
func RestoreMoved(to string) string { return "moved on the NAS to " + to }

// RestoreNeverHere is for a catalog.File.NeverHere.
func RestoreNeverHere(to string) string {
	return RestoreMoved(to) + ", and " + RestoreNothingHere + ". Select it there"
}
func RestoreWholeItem(files string) string {
	return "the whole item these files belong to, " + files
}
func RestoreEarlier(n, date string) string {
	return "only version " + n + " of " + date + " is on a tape, not the last one"
}
func RestoreVersion(n string) string   { return "version " + n }
func RestoreWithin(path string) string { return "already in " + path }
func RestoreSelect(path string) string { return "Select " + path }
func RestoreWhat(files string) string  { return "Restore " + files }
func RestoreAbout(size string) string  { return "about " + size }
func RestoreSelected(files, size string) string {
	return "Selected: " + files + ", " + size
}
func RestoreUnknown(n string, one bool) string {
	if one {
		return "1 of the selected entries is not in the catalog any more."
	}
	return n + " of the selected entries are not in the catalog any more."
}
func RestoreTooMany(max string) string {
	return "At most " + max + " files and folders can be selected one by one. Select a whole folder or whole months of photos instead, or restore in two steps. Nothing is restored as it is."
}

// RestorePhotos says which months of a collection are selected. A month or a tape can be "".
func RestorePhotos(collection, first, last, tape string) string {
	text := collection
	switch {
	case first == "" && last == "":
		text = "Everything in " + collection
	case first == last:
		text += ", " + first
	case first == "":
		text += ", until " + last
	case last == "":
		text += ", since " + first
	default:
		text += ", " + first + " to " + last
	}
	if tape != "" {
		text += ", on " + tape
	}
	return text
}

// RestoreExcept counts the photos that were taken out of whole months.
func RestoreExcept(n string) string { return "without " + n }

// RestorePicked are many photos that were selected one by one on the page Photos.
func RestorePicked(n string) string { return n + " photos picked on the page Photos" }
func RestorePickedNone(n string, one bool) string {
	if one {
		return "1 of them is on no tape that can be read"
	}
	return n + " of them are on no tape that can be read"
}
func RestoreOther(root string) string     { return "Another folder in " + root }
func RestoreOtherPath(root string) string { return "The folder, such as " + root + "/from-tape" }
func RestoreFree(size, folder string) string {
	return size + " free at " + folder
}
func RestoreMissing(n string, one bool) string {
	if one {
		return "1 of the selected entries is left out, because no tape that can be read has it."
	}
	return n + " of the selected entries are left out, because no tape that can be read has them."
}
func RestoreNotAll(max string) string {
	return "Nothing more was selected: with what the page shows, there would be more than the " + max + " files and folders that can be selected one by one, or their names would be too long. Select a whole folder instead."
}
func RestorePathUnknown(path string) string {
	return "The catalog has nothing at " + path + ". Below is what the search finds for the last part of it."
}
func RestorePathCannot(path, why string) string {
	return path + ": " + why + "."
}

// RestoreOnlyThere is about tapes that are too old or too new for the drives.
func RestoreOnlyThere(tapes string, one bool) string {
	if one {
		return "No drive here can read " + tapes + ", so what only this tape has does not come back."
	}
	return "No drive here can read " + tapes + ", so what only these tapes have does not come back."
}

// RestoreNever takes the place of the button if no drive here can read any of the tapes.
func RestoreNever(tapes string, one bool) string {
	if one {
		return "No drive here can read " + tapes + ", and only this tape has what is selected. To restore it, connect a drive that can read the tape."
	}
	return "No drive here can read " + tapes + ", and only these tapes have what is selected. To restore it, connect a drive that can read them."
}

// RestoreOnlyDamaged is the note of a file or a folder that no other tape has. tapes are such as "T001 and T004".
func RestoreOnlyDamaged(tapes string, one bool) string {
	if one {
		return "only on " + tapes + ", which is marked as damaged"
	}
	return "only on " + tapes + ", which are marked as damaged"
}

// RestoreDamagedTitle is above the question whether to read them all the same. files are such as "3 files".
func RestoreDamagedTitle(files, tapes string, oneFile, oneTape bool) string {
	is := " are "
	if oneFile {
		is = " is "
	}
	return files + is + RestoreOnlyDamaged(tapes, oneTape) + "."
}

// RestoreDamagedMeans says what it means to read a damaged tape.
const RestoreDamagedMeans = "Some of these files may not be readable. Each file is compared with its checksum, and one that is not right does not come back. Nothing counts as safe again until you archive it anew."

// RestoreDamagedOnly is the button if nothing else is selected, and RestoreDamagedToo the one next to the button
// for everything that other tapes have.
func RestoreDamagedOnly(tapes string) string { return "Restore from " + tapes + "…" }
func RestoreDamagedToo(tapes string) string  { return "Restore all, also from " + tapes + "…" }

// RestoreDamagedAsk is the question after both buttons.
func RestoreDamagedAsk(tapes string, one bool) string {
	is, read := " are ", "Read them all the same?"
	if one {
		is, read = " is ", "Read it all the same?"
	}
	return tapes + is + "marked as damaged. Some of the files may not be readable. Each file is compared with its checksum, and one that is not right does not come back. Nothing counts as safe again until you archive it anew. " + read
}

// RestoreDamagedNow is for a tape that was marked while the page was open.
func RestoreDamagedNow(tapes string, one bool) string {
	return "What is selected is " + RestoreOnlyDamaged(tapes, one) + " by now. Select it again, and the page says what you can do."
}

// RestoreWhen says what happens after the button. tapes are those that are in no drive.
func RestoreWhen(tapes, takes string) string {
	if tapes == "" {
		return "It goes into the queue. When it's its turn it begins by itself, because the tape is in the drive; finding and reading the files takes " + takes + "."
	}
	return "It goes into the queue. When it's its turn you get a notification to insert " + tapes + "; finding and reading the files takes " + takes + "."
}

// RestoreOwnSnapshot is the choice of a new folder for a snapshot, in the folder for restored files.
func RestoreOwnSnapshot(folder string) string { return "A folder for this snapshot in " + folder }
func RestoreExact(files, size, at string) string {
	return files + ", " + size + " from the snapshot of " + at + "."
}
func RestoreLeftOut(n string, one bool) string {
	if one {
		return "1 file is not in the snapshot: it could not be read, or was changed, when that was taken. It does not come back."
	}
	return n + " files are not in the snapshot: they could not be read, or were changed, when that was taken. They do not come back."
}
func RestoreLeftOutFirst(n string) string { return "The first " + n }
func RestoreOnNoTape(n string, one bool) string {
	if one {
		return "1 file of the snapshot does not come back, because no tape that can be read has it any more."
	}
	return n + " files of the snapshot do not come back, because no tape that can be read has them any more."
}

func RestoreAsOf(date string) string { return "As it was on " + date }
