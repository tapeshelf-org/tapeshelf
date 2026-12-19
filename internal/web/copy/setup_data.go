package copy

// The step Your data.
const (
	DataIntro        = "Everything on tape belongs to a collection: a few folders from"
	DataIntroEnd     = "that share their own tapes and one way of writing."
	DataIntroSuggest = "We suggested collections from the scan. Rename them, move folders between them, or make new ones."
	DataIntroMake    = "Make one for each kind of thing that you want to keep. Everything that you change here is saved at once."
	DataNext         = "Next: plan"

	DataScan         = "Scan"
	DataMountOne     = "mount"
	DataMountMany    = "mounts"
	DataScanNow      = "Scan now"
	DataScanAgain    = "Rescan"
	DataScanStop     = "Stop the scan"
	DataScanMounts   = "Mounts & speeds"
	DataScanOnly     = "names, sizes and dates only"
	DataScanNever    = "Nothing is scanned yet. A scan finds out what is there. It reads only names, sizes and dates."
	DataScanning     = "Scanning"
	DataScanMore     = "You can choose meanwhile. The numbers grow until the scan ends."
	DataScanReading  = "Everything is listed. A few files are read, because their name, size and date don't say enough."
	DataScanBar      = "Files found, compared with the scan before"
	DataScanProblems = "The scan could not look at everything:"

	DataCollections    = "Collections"
	DataCollectionOne  = "collection"
	DataCollectionMany = "collections"
	DataCollectionNew  = "+ New collection"
	DataNone           = "No collection yet."
	DataNoneHow        = "Make the first one from a folder: your photos, your games, or the documents that you work on."
	DataSuggested      = "Suggested"
	DataMadeByYou      = "Made by you"
	DataAddFolder      = "+ Add folder"
	DataAddTo          = "Add to collection…"
	DataUnfinished     = "Folders without a collection are listed here when the first scan has ended."
	DataCloud          = "On a cloud mount, not scanned yet: reading it is slow."
	DataAllDecided     = "Every folder has a place"

	DataKinds     = "Kinds of collection"
	DataKindsHow  = "Archive and Snapshot both add to a tape until it's full. Pick Archive if you only add, and Snapshot if you need to go back to an earlier state."
	DataItem      = "What is an item"
	DataItemIs    = "A file or folder at the level you pick. An item is never split across tapes, however many files it holds. To keep a folder together at any depth, put an empty"
	DataItemIsEnd = "file in it."
	DataItemFill  = "Filling a tape."
	DataItemFillI = "When the next item doesn't fit, smaller items of the same collection fill the gap. Only a single file bigger than a whole tape is ever split."
	DataItemPacks = "Packs"
	DataItemPackI = "are plain tar, not compressed. The manifest keeps where each file starts, so one file is restored by reading just its bytes, not the whole pack."
	DataSuggest   = "How we suggest"
	DataSuggestIs = "Only names, sizes and dates are read. Old files that never change while new ones arrive: Archive. Most files touched in recent months: Snapshot. Folders where nothing stays longer than a few months: leave out. The type of a file alone never decides."
)

func DataMounts(mounts, files string) string  { return mounts + ", " + files }
func DataScanned(at string) string            { return "scanned " + at }
func DataScanFound(files, size string) string { return files + " so far, " + size }
func DataScanOf(files, before string) string  { return files + " of about " + before }
func DataScanWaits(job string) string {
	return "The scan waits until job #" + job + " ends, because both would slow each other."
}
func DataScanMoreProblems(count string) string { return "and " + count + " more" }

// DataScanEnded says how the last scan ended, which is a scan.Result, or "" if it was as it
// should be.
func DataScanEnded(result string) string {
	switch result {
	case "cancelled":
		return "The last scan was stopped, so something may be missing here."
	case "interrupted":
		return "The last scan was interrupted, so something may be missing here."
	case "failed":
		return "The last scan failed, and the log says why."
	}
	return ""
}

// DataUndecided counts the folders that still need a decision.
func DataUndecided(count string, one bool) string {
	if one {
		return count + " folder still undecided"
	}
	return count + " folders still undecided"
}

// DataWhy says why a collection was suggested. reason is an app.SuggestionReason. items is
// for growing items, and like is the name of another collection.
func DataWhy(reason, items string, like string) string {
	switch reason {
	case "growing_items":
		return items + " added this year, none of the old ones changed."
	case "like_another":
		return "same pattern as " + like + "."
	case "small_files":
		return "many small files, only added. Packing them keeps the tape streaming and the LTFS index small."
	case "new_folders":
		return "a new folder each month, old ones untouched. Most files are images."
	case "often_changed":
		return "files change every week. All folders are frozen at the same moment."
	}
	return ""
}

// DataFolderIs says what the files of a folder look like.
func DataFolderIs(reason string) string {
	switch reason {
	case "short_lived":
		return "New files every week, almost none older than 3 months."
	case "quiet":
		return "Nothing has changed for almost 2 years."
	case "partly_changing":
		return "Half of it has not changed for years, and the rest changes monthly."
	}
	return ""
}

// The guess for a folder.
const DataGuessLeaveOut = "Our guess: leave it out."

func DataGuessTo(collection string) string { return "Our guess: " + collection + "." }
func DataGuessNew(kind string) string      { return "Our guess: a new collection, " + kind + "." }

// The dialog that adds a folder.
const (
	FoldersClose    = "Close"
	FoldersCancel   = "Cancel"
	FoldersNew      = "New collection"
	FoldersAdd      = "Add a folder to a collection"
	FoldersPath     = "Type a path"
	FoldersPathEg   = "such as /storage/home"
	FoldersGo       = "Go"
	FoldersTree     = "Folders"
	FoldersReading  = "Reading the folder…"
	FoldersNoneHere = "There is no folder in it."
	FoldersNoMount  = "Nothing is mounted under /storage, so there is no folder to choose."
	FoldersHow      = "Files that belong to a collection stay there when you add the folder around them. To move them, choose their own folder."

	FoldersNotScanned   = "not scanned"
	FoldersNoCollection = "no collection"
	FoldersLeftOut      = "left out"
	FoldersUnreadable   = "cannot be read"

	FoldersChoose     = "Choose a folder"
	FoldersChooseHow  = "Then you see what is in it, and which collections can have it."
	FoldersSubfolder  = "subfolder"
	FoldersSubfolders = "subfolders"
	FoldersKinds      = "Kinds of files by size"
	FoldersOther      = "other"
	FoldersTo         = "Add to"
	FoldersToNew      = "New collection…"
	FoldersToNewHow   = "With its own tapes"
	FoldersGuess      = "our guess"
	FoldersInclude    = "Include the subfolders"
	FoldersIncludeNot = "Without this, only the files directly in it belong to the collection."
	FoldersCreate     = "Create the collection"
	FoldersAddWhich   = "Add"

	FoldersEmpty   = "The folder is empty. Files that appear in it later go on tape."
	FoldersUnseen  = "No scan has counted this folder yet. The next one does, and then you see how many tapes it takes."
	FoldersCloud   = "It is on a cloud mount. Everything has to be downloaded to write it on tape, which is slow and can cost money."
	FoldersDeep    = "Its files are counted together with the folder around it."
	FoldersFitsOn  = "It fits without another tape."
	FoldersNothing = "Nothing is written yet, and nothing on the NAS changes."
)

func FoldersAddTo(collection string) string { return "Add to " + collection }
func FoldersTitle(collection string) string { return "Add a folder to " + collection }
func FoldersMore(count string) string       { return "Show " + count + " more" }
func FoldersInside(names string) string     { return "parts in " + names }
func FoldersAnd(note, names string) string  { return note + ", parts in " + names }
func FoldersLastChange(month string) string { return "last change " + month }
func FoldersShare(kind, percent string) string {
	return kind + " " + percent + " %"
}

// FoldersMoves is for a folder within one of another collection.
func FoldersMoves(from, of string) string {
	return "It belongs to " + from + " now, as a part of " + of + ". It moves from there. What is on tape stays on tape."
}

// FoldersKeep is for a folder around those of others.
func FoldersKeep(names string, one bool) string {
	if one {
		return names + " keeps its folder in here."
	}
	return names + " keep their folders in here."
}
func FoldersInLeftOut(folder string) string {
	return folder + " is left out on purpose. This folder in it goes on tape all the same."
}

func FoldersSummary(size, collection string) string {
	return "Adds " + size + " to " + collection + "."
}

// FoldersTakes says how many tapes more the folder takes. tapes is "1 more tape".
func FoldersTakes(tapes string) string { return "It takes about " + tapes + "." }

const (
	FoldersTape  = "more tape"
	FoldersTapes = "more tapes"
)
