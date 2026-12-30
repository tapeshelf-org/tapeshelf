package copy

import "strings"

// The pages about collections.
const (
	CollectionNew      = "New collection"
	CollectionSettings = "Collection settings"
	CollectionChoose   = "Choose items"
	Changes            = "What changed"
)

// The list of collections.
const (
	CollectionsIntro    = "Your collections and their tapes. The settings of each one are on its own page."
	CollectionsList     = "Your collections"
	CollectionsNone     = "No collections yet"
	CollectionsNoneNote = "A collection is a set of folders that have their own tapes. Nothing is archived before there is one."

	CollectionFiles     = "Files"
	CollectionOpen      = "Open"
	CollectionBrowse    = "Browse"
	CollectionJob       = "Job"
	CollectionItem      = "item"
	CollectionItems     = "items"
	CollectionFile      = "file"
	CollectionFileMany  = "files"
	CollectionUnpacked  = "small files not packed"
	CollectionNewWait   = "new items wait until you tick them"
	CollectionOnlyDiffs = "only changes"
	CollectionFullEach  = "a full copy each time"
)

// CollectionKind names a kind, which is a collection.Kind.
func CollectionKind(kind string) string {
	switch kind {
	case "snapshot":
		return "Snapshot"
	case "photos":
		return "Photos"
	}
	return "Archive"
}

func CollectionMoreFolders(count string) string { return "+ " + count + " more folders" }

func CollectionDepth(levels string, one bool) string { return "items " + CollectionLevels(levels, one) }
func CollectionLevels(levels string, one bool) string {
	if one {
		return levels + " level deep"
	}
	return levels + " levels deep"
}

func CollectionCopies(count string, one bool) string {
	if one {
		return count + " copy"
	}
	return count + " copies"
}
func CollectionKeeps(copies string) string { return "keeps " + copies }

// CollectionCopyAt is where a copy belongs: "copy 2 at Family house".
func CollectionCopyAt(copy, place string) string { return "copy " + copy + " at " + place }

func CollectionEvery(months string, one bool) string {
	if one {
		return "every month"
	}
	return "every " + months + " months"
}

// CollectionChain is for a chain of snapshots that may take more than one tape.
func CollectionChain(tapes string) string { return "up to " + tapes + " tapes for a chain" }

// CollectionPreviews says which previews stay on the NAS: "previews: last 10 years kept here,
// 160 MB". code is the value of the setting, and label its name from CollectionKeep. size is
// "" if nobody knows it.
func CollectionPreviews(code, label, size string) string {
	text := "previews: " + strings.ToLower(label) + " kept here"
	if code == "none" {
		text = "previews: none kept here, read from tape"
	}
	if size != "" {
		text += ", " + size
	}
	return text
}

// CollectionKeep says which previews stay on the NAS.
func CollectionKeep(keep string) string {
	switch keep {
	case "10y":
		return "Last 10 years"
	case "5y":
		return "Last 5 years"
	case "1y":
		return "Last year"
	case "none":
		return "None, read from tape"
	}
	return "All"
}

// What a collection is waiting for, and why.
const (
	CollectionNothingNew     = "Nothing new"
	CollectionNothingWaits   = "Nothing waiting"
	CollectionNothingChanged = "Nothing changed"
	CollectionUnscanned      = "Not scanned yet"
	CollectionUnscannedNote  = "the next scan counts its files"
	CollectionStopped        = "Stopped"
	CollectionLater          = "Later"
	CollectionLaterSnapshot  = "no snapshot is taken until you start it"
	CollectionNoSnapshot     = "no snapshot is scheduled"
	// CollectionFirstSnapshot is for a collection without a tape, whose first one has no date.
	CollectionFirstSnapshot = "there is no snapshot yet"
	CollectionInTurn        = "waits for its turn"
	CollectionSnapshotNow   = "Snapshot now"
)

// CollectionsUnscanned and CollectionsScanning say why numbers are missing. names are those of
// collections.
func CollectionsUnscanned(names string) string {
	return "No scan has gone through all folders of " + names + " yet, so some numbers here are missing."
}
func CollectionsScanning(names string) string {
	return "A scan goes through the folders of " + names + " now. The numbers here are complete when it ends."
}

// CollectionsOthers comes after the names of some collections.
func CollectionsOthers(count string, one bool) string {
	if one {
		return "1 other"
	}
	return count + " others"
}

// CollectionForLater is a link to the choice of the items.
func CollectionForLater(items string) string      { return items + " for later" }
func CollectionNewSince(size, date string) string { return size + ", new since " + date }

func CollectionWaiting(size string) string    { return size + " waiting" }
func CollectionChanged(size string) string    { return size + " changed" }
func CollectionNextSnap(date string) string   { return "next snapshot " + date }
func CollectionOver(size string) string       { return "more than " + size + ", so it's queued" }
func CollectionStartsAfter(job string) string { return "starts when " + job + " is done" }

// CollectionQueued says when the turn of a job comes: "next" or "2nd".
func CollectionQueued(place string) string { return "Queued · " + place }

const CollectionNext = "next"

// CollectionOf is what screen readers call a link or a button that there is for each
// collection or folder.
func CollectionOf(label, of string) string { return label + ", " + of }

// CollectionStatus is read out when the state of a collection changes.
func CollectionStatus(name, state string) string { return name + ": " + state + "." }

// The volumes of a collection.
const (
	CollectionVolumeFull     = "full"
	CollectionVolumeClosed   = "full · closed"
	CollectionVolumeOpen     = "open"
	CollectionVolumeLost     = "lost"
	CollectionVolumeBeing    = "being written"
	CollectionVolumeWritten  = "the first files are being written"
	CollectionVolumeEmpty    = "nothing on it yet"
	CollectionVolumeReplaced = "replaced by another tape"
	CollectionVolumeLeft     = "left on an old tape" // after its size: the newer tape does not count any more
	CollectionVolumeQueued   = "queued"
	CollectionVolumeEnough   = "enough is waiting"
	CollectionVolumeNextItem = "starts with the next new item"
	CollectionVolumeNextTick = "starts with the next item you tick"
)

func CollectionVolumes(collection string) string    { return "Volumes of " + collection }
func CollectionVolumeName(number string) string     { return "Vol. " + number }
func CollectionVolumeHas(size, state string) string { return size + " · " + state }
func CollectionVolumeUsed(volume string) string     { return "Used on " + volume }
func CollectionVolumeQueuedFor(tape string) string  { return "queued · " + tape }
func CollectionVolumeQueuedOn(tape string) string   { return "queued · new tape " + tape }
func CollectionVolumeAfter(volume string) string    { return "starts when " + volume + " is full" }
func CollectionVolumeAt(size string) string         { return "starts at " + size }

// What becomes of a copy that a volume lacks. copy is its number.

func CollectionVolumeCopyLost(copy string) string    { return "copy " + copy + " lost" }
func CollectionVolumeCopyQueued(copy string) string  { return "copy " + copy + " queued" }
func CollectionVolumeCopyMaking(copy string) string  { return "copy " + copy + " being made" }
func CollectionVolumeCopyBegun(copy string) string   { return "copy " + copy + " not finished" }
func CollectionVolumeCopyLater(copy string) string   { return "copy " + copy + " when full" }
func CollectionVolumeCopyMissing(copy string) string { return "copy " + copy + " missing" }
func CollectionVolumeCopyRests(copy string) string {
	return CollectionVolumeCopyWhy(CollectionVolumeCopyBegun(copy), "its job waits")
}

// CollectionVolumeCopyNextSnap is for a tape of snapshots.
func CollectionVolumeCopyNextSnap(copy string) string {
	return "copy " + copy + " comes with the next snapshot"
}

// CollectionVolumeCopy goes on with why no job makes a copy: "copy 2 needs a blank tape".
func CollectionVolumeCopy(copy, why string) string { return "copy " + copy + " " + why }

// CollectionVolumeCopyWhy adds that to one of the texts above: "copy 2 lost (needs a blank tape)".
func CollectionVolumeCopyWhy(copy, why string) string { return copy + " (" + why + ")" }

const (
	CollectionVolumeCopySoon  = "queued in a moment"
	CollectionVolumeCopyCheck = "waits for a check of the first one"
)

// CollectionVolumesLack is "Vol. 2: copy 2 queued", also for several volumes.
func CollectionVolumesLack(volumes, what string) string { return volumes + ": " + what }

// CollectionVolumeOfSnapshots marks the note of a tape of snapshots: "0.38 TB · open · snapshots".
func CollectionVolumeOfSnapshots(note string) string { return note + " · snapshots" }

// ChainOf is for a tape that goes on with the chain of another one.
func ChainOf(first string) string { return "chain of " + first }

// CollectionVolumeSnapshots adds how many snapshots a tape has: "1 copy · 3 snapshots".
func CollectionVolumeSnapshots(copies, n string, one bool) string {
	if one {
		return copies + " · " + n + " snapshot"
	}
	return copies + " · " + n + " snapshots"
}

func CollectionVolumesMore(count string, one bool) string {
	if one {
		return count + " older volume, complete"
	}
	return count + " older volumes, complete"
}

// The folders that belong to nobody.
const (
	CollectionUndecidedTitle    = "Not in a collection"
	CollectionUndecidedNote     = "nothing in these folders is archived until you decide"
	CollectionUndecidedNone     = "The last scan found no folder without a collection."
	CollectionUndecidedLeaveOut = "Leave out"
	CollectionUndecidedPutBack  = "Put back"
	CollectionUndecidedRest     = "only what no collection has of it"
)

func CollectionUndecidedMore(count string, one bool) string {
	if one {
		return "And 1 smaller folder, which appears here when one of these has a place."
	}
	return "And " + count + " smaller folders, which appear here when some of these have a place."
}

// CollectionUndecidedLoose is about files next to the folders. amount is such as
// "4.0 GB · 1 file".
func CollectionUndecidedLoose(amount string, one bool) string {
	if one {
		return amount + " directly in /storage, next to the folders. No collection can have it there. Move it into a folder to archive it."
	}
	return amount + " directly in /storage, next to the folders. No collection can have them there. Move them into a folder to archive them."
}

func CollectionUndecidedLeftOut(count string, one bool) string {
	if one {
		return count + " folder left out on purpose"
	}
	return count + " folders left out on purpose"
}

// What the last scan could not read. at is when it tried, such as "at 03:13". They are also for
// the folders in the dialog of the chooser, which can belong to a collection.

func FolderUnreachable(at string) string { return "could not be reached " + at }
func FolderForbidden(at string) string {
	return "could not be read " + at + ", because tapeshelf has no right to it"
}

// FolderSizeUnknown is about a folder that is left out. why is one of the texts above.
func FolderSizeUnknown(why string) string { return why + ". So its size is not known." }

// FolderPartUnknown is the same if only something in the folder was not read.
func FolderPartUnknown(why string) string {
	return "a part of it " + why + ". So its size is not known."
}

const (
	CollectionNotReadNone = "The last scan found no folder without a collection among those that it could read."
	CollectionNotReadHow  = "Nobody knows what is in these folders. If you want them on tape, make them readable and scan again. If not, leave them out."
)

// CollectionNotRead counts the folders in no collection that could not be read.
func CollectionNotRead(count string, one bool) string {
	if one {
		return count + " folder could not be read"
	}
	return count + " folders could not be read"
}

func CollectionNotReadMore(count string) string { return "and " + count + " more" }

// How volumes work. The bold part comes first.
const (
	CollectionVolumesHow = "How volumes work"

	CollectionVolumesItem       = "An item"
	CollectionVolumesItemText   = " is a file or folder at the level the collection sets, or any folder with a file "
	CollectionVolumesItemMarker = ".tapeshelf-item"
	CollectionVolumesItemEnd    = ". An item is never split between tapes."

	CollectionVolumesChoose     = "Choosing."
	CollectionVolumesChooseText = " Everything in an Archive or Photos collection goes on tape, unless you keep items for later with “" + CollectionChoose + "”. They stay in the collection, and no tape is planned for them."

	CollectionVolumesFill     = "Filling a tape."
	CollectionVolumesFillText = " If the next item doesn't fit, smaller items of the same collection fill the gap first. A volume stays open while it has more free space than the collection sets. Then it's closed for good and can be copied."

	CollectionVolumesOne     = "One collection per tape."
	CollectionVolumesOneText = " Duplicates are skipped only inside a collection, so restoring one collection never needs a tape of another."

	CollectionVolumesSplit = "The only thing ever split is a single file bigger than a whole tape."
)

// A new collection.
const (
	CollectionNewItemsNote  = "If they wait, the page Choose items comes next, and nothing goes on tape until you tick it."
	CollectionNewUnscanned  = "not scanned yet"
	CollectionNewFolderWord = "The folder"
)

// CollectionKindFor, CollectionKindText and CollectionKindWhen explain a kind.
func CollectionKindFor(kind string) string {
	switch kind {
	case "snapshot":
		return "you edit and delete"
	case "photos":
		return "an Archive you can see"
	}
	return "you mostly add"
}

func CollectionKindText(kind string) string {
	switch kind {
	case "snapshot":
		return "How the folders looked on each date, deletions included. One full copy, which must fit on one tape, then only changes."
	case "photos":
		return "Written like an Archive, plus a small preview of every image and video, 96 to 400 px, in tapeshelf and on each tape."
	}
	return "Every file that ever appeared is kept. New files go to the open volume until it's full, then Vol. 2 starts."
}

func CollectionKindWhen(kind string) string {
	switch kind {
	case "snapshot":
		return "For work in progress you may want to roll back."
	case "photos":
		return "For photos and home videos you'll look for by eye."
	}
	return "For things that arrive and don't change."
}

// The fields of a collection. The form for a new one, its settings and its card in the setup
// have the same words.
const (
	CollectionFieldKind       = "Kind"
	CollectionFieldName       = "Name"
	CollectionFieldColour     = "Color on the labels"
	CollectionFieldColourAuto = "Automatic"
	CollectionFieldColourNote = "the first one that is free"
	CollectionFieldCopies     = "Copies"

	CollectionFieldPlaces    = "Places of the copies"
	CollectionFieldPlaceOpen = "not chosen yet"

	CollectionFieldDepth         = "Items"
	CollectionFieldFolder        = "<folder>"
	CollectionFieldItem          = "<item>"
	CollectionFieldEach          = "each folder" // in place of the name of one, if there are several
	CollectionFieldPack          = "Pack files smaller than"
	CollectionFieldPackMax       = "into packs up to"
	CollectionFieldPackOff       = "Do not pack"
	CollectionFieldNewItems      = "New items"
	CollectionFieldNewNow        = "go on tape by themselves"
	CollectionFieldNewLater      = "wait until I tick them"
	CollectionFieldStart         = "Start a new volume when"
	CollectionFieldStartAfter    = "is waiting"
	CollectionFieldStartAny      = "Any amount"
	CollectionFieldKeepOpen      = "Keep a volume open while more than"
	CollectionFieldKeepOpenAfter = "is free · below that it is closed for good and can be copied"
	CollectionFieldFill          = "If the next item doesn't fit, fill the gap with smaller items of this collection first"

	CollectionFieldEvery       = "Take a snapshot"
	CollectionFieldMode        = "Each snapshot has"
	CollectionFieldIncremental = "Only what changed"
	CollectionFieldWhole       = "Everything"
	CollectionFieldCommand     = "Command before each snapshot"
	CollectionFieldCommandHint = "Such as a database dump. Empty for none"

	CollectionFieldPreview = "Preview size"
	CollectionFieldKeep    = "Keep in tapeshelf"
	CollectionFieldGPS     = "Keep the place where a photo was taken"
	CollectionFieldGPSNote = "Only in the catalog of tapeshelf. The files on tape always keep it"
)

// CollectionColour names a colour of the palette, which is a label.Colour.
func CollectionColour(name string) string { return strings.ToUpper(name[:1]) + name[1:] }

func CollectionFieldPlace(copy string) string { return "Copy " + copy + " belongs at" }

// CollectionFieldLevels is an answer to how deep items are, with an example.
func CollectionFieldLevels(levels, example string) string { return levels + " · " + example }

// CollectionFieldSnapshots is how often a snapshot is taken, as an answer on its own.
func CollectionFieldSnapshots(months string, one bool) string {
	if one {
		return "Every month"
	}
	return "Every " + months + " months"
}

func CollectionFieldPixels(pixels, size string) string {
	return pixels + " px · about " + size + " each"
}

// CollectionFieldError says what is wrong with a field. reason begins with a verb.
func CollectionFieldError(label, reason string) string { return label + " " + reason }

// What a form for a collection would do.
const (
	CollectionPreviewTitle   = "What this would archive"
	CollectionPreviewShow    = "Work it out"
	CollectionPreviewEmpty   = "Choose a folder, and tapeshelf counts what is in it, with the settings of this form."
	CollectionPreviewUnknown = "No scan has seen all of these folders yet, so nobody knows how much is in them."
	CollectionPreviewGuess   = "Estimated, because no scan has looked at each file yet."
	CollectionPreviewFiles   = "Files"
	CollectionPreviewWaiting = "Not on tape yet"
	CollectionPreviewItems   = "Items"
	CollectionPreviewLargest = "Largest item"
	CollectionPreviewPacks   = "Packed"
	CollectionPreviewTapes   = "For one copy"
	CollectionPreviewTape    = "tape"
	CollectionPreviewTapeN   = "tapes"
	CollectionPreviewPack    = "pack"
	CollectionPreviewPackN   = "packs"
)

func CollectionPreviewAmount(files, size string) string { return files + " · " + size }
func CollectionPreviewMarked(items, marked string) string {
	return items + ", " + marked + " of them marked"
}
func CollectionPreviewInPacks(files, packs string) string    { return files + " in " + packs }
func CollectionPreviewNeeds(tapes, generation string) string { return tapes + ", " + generation }

// What happens after a collection was created.
const (
	CollectionNextTitle = "What happens next"

	CollectionNextPreviews = "Previews are made from the NAS right away, so the grid works before anything is on tape."
	CollectionNextScan     = "The next scan looks at every file. Nothing on the NAS is ever changed."
	CollectionNextVolume   = "The first volume is queued when enough is waiting, or when you start it."
	CollectionNextTicked   = "If you choose the items first, that counts only what you have ticked."
	CollectionNextZip      = "Each tape gets its own previews.zip and index.html."
	CollectionNextSnapshot = "The first snapshot is a full copy on a tape of its own."
	CollectionNextChanges  = "Later ones add only what changed, until the tapes of a chain are full."
)
