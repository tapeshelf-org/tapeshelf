package copy

import "strings"

// The page What changed. Files that are gone from the NAS and safe on tape are the normal
// case, and the words say so.
const (
	ChangesIntro     = "Your collections compared with the tapes"
	ChangesIntroEnd  = "New versions never replace old ones on tape."
	ChangesNeverRead = "no scan has gone to its end yet"
	ChangesBack      = "Back to Overview"
	ChangesNumbers   = "What changed, in numbers"

	ChangesNew            = "New or changed"
	ChangesNewNone        = "everything is on tape"
	ChangesNewNobody      = "there is no collection yet"
	ChangesNewUnseen      = "nobody knows before the first scan"
	ChangesMoved          = "Moved or renamed"
	ChangesMovedNone      = "nothing since the last tapes"
	ChangesDeleted        = "Deleted from the NAS"
	ChangesUndecided      = "Not in a collection"
	ChangesUndecidedNone  = "Every folder is in a collection, or left out on purpose."
	ChangesFolderWord     = "folder"
	ChangesFolderWords    = "folders"
	ChangesUndecidedSort  = "Sort them out"
	ChangesUndecidedSizes = "not all of them were scanned"

	ChangesByCollection     = "By collection"
	ChangesByCollectionNote = "what is still missing on tape"
	ChangesByCollectionMore = "Moved and deleted files count from the last tape of each collection. What is on tape stays there."
	ChangesNoCollection     = "There is no collection yet, so there is nothing to compare."

	ChangesColumnCollection = "Collection"
	ChangesColumnNew        = "New / changed"
	ChangesColumnMoved      = "Moved"
	ChangesColumnDeleted    = "Deleted"
	ChangesColumnWaits      = "Not on tape yet"
	ChangesColumnCopy       = "Copy 2"

	ChangesNoneWaits    = "none"
	ChangesKeepsOne     = "keeps 1 copy"
	ChangesAllCopied    = "every volume has it"
	ChangesNoVolume     = "no volume yet"
	ChangesQueued       = "queued"
	ChangesStopped      = "archiving is stopped"
	ChangesAfterOthers  = "starts after the other collections"
	ChangesEnough       = "enough for a new volume"
	ChangesNextSnapshot = "goes into the next snapshot"
	ChangesProblems     = "See why"
	ChangesNotScanned   = "Not all of its folders were scanned yet."
)

func ChangesScanned(when string) string { return "scanned " + when }

// ChangesWhat says what the new files are, apart for archives and for snapshots. Each is ""
// for none.
func ChangesWhat(archives, snapshots string) string {
	var parts []string
	if archives != "" {
		parts = append(parts, archives+" in archives")
	}
	if snapshots != "" {
		parts = append(parts, snapshots+" in snapshots")
	}
	return strings.Join(parts, ", ")
}
func ChangesMovedNote(size string) string {
	return size + " · same content, so what is on tape still counts"
}
func ChangesDeletedNote(size string) string {
	return size + " · still on tape, restore any time"
}

// ChangesDeletedSome is for files of which some are on no tape as they were last.
func ChangesDeletedSome(size, unsaved string) string {
	return size + " · still on tape, except " + unsaved + " in the last version"
}
func ChangesDeletedUnsaved(size string) string {
	return size + " · no tape has the last version of them"
}
func ChangesFolders(sizes, names string) string { return sizes + " · " + names }

// ChangesLoose is about files that are in no folder. It is one of the names in ChangesFolders.
// storage is the storage folder.
func ChangesLoose(files, storage string) string {
	if storage == "" {
		return files + " directly in the storage folder"
	}
	return files + " directly in " + storage
}

func ChangesAndMore(count string) string { return "and " + count + " more" }

func ChangesAmount(amount, size string) string    { return amount + " · " + size }
func ChangesWaits(size, how string) string        { return size + " · " + how }
func ChangesQueuedFor(tape string) string         { return "queued, " + tape }
func ChangesSnapshotOn(date string) string        { return "snapshot " + date }
func ChangesWaitsFor(size string) string          { return "waits for " + size }
func ChangesGoesTo(volume string) string          { return "goes to " + volume }
func ChangesUnsaved(count string) string          { return count + " of them on no tape in the last version" }
func ChangesLastSeen(date string) string          { return "All its folders were last seen " + date + "." }
func ChangesCopyMissing(volumes string) string    { return volumes + " not copied" }
func ChangesCopyLost(volumes string) string       { return volumes + " lost its copy" }
func ChangesCopyQueued(volumes string) string     { return volumes + " copy queued" }
func ChangesCopyUnfinished(volumes string) string { return volumes + " copy not finished" }
func ChangesCopyWhenFull(volumes string) string   { return volumes + " when full" }

// The list of files.
const (
	ChangesFiles         = "Files"
	ChangesFilter        = "Show only some of the files"
	ChangesFilterChange  = "Change"
	ChangesFilterAll     = "All changes"
	ChangesFilterMoved   = "Moved or renamed"
	ChangesFilterGone    = "Deleted"
	ChangesFilterOf      = "Collection"
	ChangesFilterAnyOf   = "All collections"
	ChangesFilterPath    = "Folder"
	ChangesFilterSample  = "A folder, such as /storage/photos"
	ChangesFilterShow    = "Show"
	ChangesFilterReset   = "Show everything"
	ChangesFolderTitle   = "New and changed, by folder"
	ChangesFolderNote    = "the largest first"
	ChangesFolderUp      = "One folder up"
	ChangesEmpty         = "The scans have found nothing that the tapes do not know."
	ChangesEmptyFiltered = "Nothing has changed here since the last tape."
	ChangesNext          = "Next files"
	ChangesFirst         = "Back to the first files"

	ChangesColumnPath   = "Path"
	ChangesColumnChange = "Change"
	ChangesColumnSize   = "Size"
	ChangesColumnOnTape = "On tape"

	ChangeNew     = "New"
	ChangeChanged = "Changed"
	ChangeBoth    = "New and changed"
	ChangeMoved   = "Moved"
	ChangeDeleted = "Deleted from NAS"

	ChangesMixed         = "not the same for all; open the folder to see each"
	ChangesMovedSaved    = "catalog only"
	ChangesMovedUnsaved  = "on no tape yet; it is new in its new place"
	ChangesDeletedNever  = "was never on a tape"
	ChangesDeletedLost   = "its tape is lost"
	ChangesWasLost       = "its tape is lost, so it is written again"
	ChangesUnverified    = "written, but not read back yet"
	ChangesDeletedBefore = "only an older version"
	ChangesRestore       = "Restore"
)

// ChangesShown says how much of the list the page has.
func ChangesShown(files string, more bool) string {
	if more {
		return files + " on this page, and there are more"
	}
	return files
}

// ChangesFoldersMore is below a list with only the largest folders.
func ChangesFoldersMore(shown, others string) string {
	return "These are the " + shown + " largest folders. " + others + " smaller ones also have something."
}

// ChangesAllOf leads to the list of one kind, which is a catalog.ChangeKind.
func ChangesAllOf(kind string) string {
	switch kind {
	case "moved":
		return "All moved files"
	case "deleted":
		return "All deleted files"
	}
	return "All new and changed files"
}

func ChangeVersion(change, version string) string { return change + " · v" + version }
func ChangeMany(change, files string) string      { return change + " · " + files }

// ChangesAtLeast is for the files or the size of a folder whose files go on on the next page.
func ChangesAtLeast(amount string) string             { return amount + " or more" }
func ChangesVersionsOn(versions, tapes string) string { return versions + " on " + tapes }
func ChangesNotYetBecause(how string) string          { return "not yet · " + how }
func ChangesMovedTo(path string) string               { return "now " + path }
func ChangesAlreadyOn(tapes string) string            { return "already on " + tapes }
func ChangesStillOn(tapes string) string              { return "still on " + tapes }
func ChangesStillInSnapshot(date string) string       { return "still in snapshot " + date }

// ChangesJob is what a job does, in the middle of a line: "writing now". state is one of the words
// that all pages have for it.
func ChangesJob(state string) string {
	if state == "" {
		return ""
	}
	return strings.ToLower(state[:1]) + state[1:]
}

// ChangesJobOn is about a file that a job has begun to write: "writing now · T008, job #57". tape is
// "" while the job does not know it.
func ChangesJobOn(state, tape, job string) string {
	text := ChangesJob(state) + " · "
	if tape != "" {
		text += tape + ", "
	}
	return text + "job #" + job
}
func ChangesOpenFolder(folder string) string { return "Show the files in " + folder }
