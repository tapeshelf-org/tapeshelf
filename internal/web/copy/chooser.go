package copy

// The dialog that chooses folders for a collection.
const (
	FoldersClose  = "Close"
	FoldersCancel = "Cancel"
	FoldersAdd    = "Add folders to a collection"

	// The buttons that open it.
	FoldersAddButton = "+ Add folders"
	FoldersAddThis   = "Add to collection…"

	FoldersFilter     = "Filter by name, or type a path"
	FoldersFilterEg   = "such as cps or /storage/home"
	FoldersTree       = "Folders"
	FoldersReading    = "Reading the folder…"
	FoldersNoneHere   = "There is no folder in it."
	FoldersNoneFits   = "No folder here has that in its name. Only folders that are open are searched."
	FoldersNoMount    = "Nothing is mounted under /storage, so there is no folder to choose."
	FoldersHow        = "A folder has everything in it, except the parts that belong to another collection. To move such a part, tick its own folder. With Shift, a click ticks all folders since the last one."
	FoldersIncluded   = "This folder comes with the ticked folder around it. To leave it out, untick that one, and tick the others in it."
	FoldersWhyLeftOut = "Somebody has left this folder out on purpose. Put it back first, under “Not in a collection”."

	FoldersNotScanned   = "not scanned"
	FoldersNoCollection = "no collection"
	FoldersLeftOut      = "left out"
	FoldersNoSize       = "size not known" // the scan has counted nothing and could not read everything

	FoldersChosenTitle = "Chosen folders"
	FoldersNone        = "No folder is ticked"
	FoldersNoneNew     = "Tick the folders on the list. A collection can also begin without any, and get them later."
	FoldersNoneAdd     = "Tick the folders on the list. Then you see what is in them."
	FoldersNoneTo      = "Tick the folders on the list. Then you see what is in them, and which collections can have them."
	FoldersFolder      = "folder"
	FoldersFolders     = "folders"
	FoldersTakeOut     = "Take out"
	FoldersTakeOutAll  = "Take all out"
	FoldersKinds       = "Kinds of files by size"
	FoldersOther       = "other"
	FoldersTo          = "Add to"
	FoldersToNew       = "New collection…"
	FoldersToNewHow    = "With its own tapes"
	FoldersOthers      = "Other collections:"
	FoldersGuess       = "our guess"
	FoldersMoreOptions = "More settings"
	FoldersInclude     = "Include the subfolders"
	FoldersIncludeNot  = "Without this, only the files directly in the chosen folders belong to the collection."
	FoldersCreate      = "Create collection"
	FoldersAddWhich    = "Add"
	FoldersLookOnly    = "Your access allows you to look, but not to change a collection."

	FoldersEmpty     = "Empty. Files that appear in it later go on tape."
	FoldersUnseen    = "Not scanned yet. The next scan counts it."
	FoldersUnread    = "The last scan could not read everything in it, so its size is not known."
	FoldersCloud     = "On a cloud mount. Everything has to be downloaded to write it on tape, which is slow and can cost money."
	FoldersDeep      = "Counted together with the folder around it."
	FoldersFitsOn    = "It fits without another tape."
	FoldersNothing   = "Nothing is written yet, and nothing on the NAS changes."
	FoldersInTheWay  = "One of the folders cannot be added. The list says why."
	FoldersUncounted = "not counted yet"
)

// What the last scan could not read. at is when it tried, such as "at 03:13", because nobody knows
// whether it is still so. A share that is away and a missing right need different things.

func FoldersUnreachable(at string) string { return "could not be reached " + at }
func FoldersForbidden(at string) string   { return "could not be read " + at + ", no permission" }
func FoldersNotMounted(at string) string  { return "was not mounted " + at }

const (
	FoldersScanAgain = "The last scan could not read some folders. The list says when that was, and it can be otherwise now. Scan again to find out."
	FoldersScanBegun = "A scan has begun. When it has ended, open this dialog again to see what it has found."
)

func FoldersAddTo(folders, collection string) string { return "Add " + folders + " to " + collection }
func FoldersTitle(collection string) string          { return "Add folders to " + collection }
func FoldersMore(count string) string                { return "Show " + count + " more" }
func FoldersInside(names string) string              { return "parts in " + names }
func FoldersAnd(note, names string) string           { return note + ", parts in " + names }
func FoldersLastChange(month string) string          { return "last change " + month }
func FoldersShare(kind, percent string) string       { return kind + " " + percent + " %" }

// FoldersAll is the line that ticks everything in a folder. fitting says that a filter is on.
func FoldersAll(count, folder string, fitting bool) string {
	text := "Tick all " + count + " in " + folder
	if fitting {
		text += " that fit"
	}
	return text
}

// FoldersNowhere is for a typed path.
func FoldersNowhere(path string) string { return "There is no folder " + path + " under /storage." }

func FoldersWhyOf(collection string) string {
	return "This folder belongs to " + collection + ". Remove it there first."
}
func FoldersWhyIn(collection string) string { return "This folder is in " + collection + " already." }

// FoldersNotShown is for a long list of folders.
func FoldersNotShown(count string) string { return "and " + count + " more" }

// FoldersSum is such as "4 folders · 48 GB".
func FoldersSum(folders, size string) string { return folders + " · " + size }

// FoldersSumWithout is for folders of which some have no size yet.
func FoldersSumWithout(sum, uncounted string) string {
	return sum + ", without " + uncounted + " that no scan has counted"
}

// FoldersMoves is for a folder within one of another collection.
func FoldersMoves(from, of string) string {
	return "Moves from " + from + ", where it is a part of " + of + ". What is on tape stays on tape."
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

// FoldersTakes says how many tapes more the folders take. tapes is "1 more tape".
func FoldersTakes(tapes string) string { return "It takes about " + tapes + "." }

const (
	FoldersTape  = "more tape"
	FoldersTapes = "more tapes"
)
