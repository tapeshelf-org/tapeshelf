package copy

// The page Collection settings. The fields are in collections.go.
const (
	CollectionSettingsIntro  = "Collection settings. Changes apply to what's written from now on."
	CollectionSettingsSave   = "Save"
	CollectionSettingsCancel = "Cancel"
	CollectionSettingsForm   = "Settings"
	CollectionSettingsReader = "Your access allows you to look at the settings, but not to change them."

	CollectionSettingsKind        = "Name and kind"
	CollectionSettingsKindOpen    = "Nothing is on tape yet, so the kind can still change. A new kind takes the settings that you see below."
	CollectionSettingsPreviewsOff = "only for the kind Photos"
	CollectionSettingsNoPreviews  = "Small pictures of images and videos come with the kind Photos, and this collection has another one."

	CollectionSettingsItems     = "Items"
	CollectionSettingsItemsNote = "what is kept whole on one tape"
	CollectionSettingsItemsPart = "Another level or size counts for what isn't on tape yet. An item of which a tape has something stays together, and nothing is written again."
	CollectionSettingsFolder    = "<folder>"
	CollectionSettingsItem      = "<item>"
	CollectionSettingsEach      = "each folder" // in place of the name of one, if there are several
	CollectionSettingsPack      = "Pack files smaller than"
	CollectionSettingsPackMax   = "into packs up to"

	CollectionSettingsFill          = "Filling tapes"
	CollectionSettingsNewItems      = "New items"
	CollectionSettingsNewNow        = "go on tape by themselves"
	CollectionSettingsNewLater      = "wait until I tick them"
	CollectionSettingsStart         = "Start a new volume when"
	CollectionSettingsKeepOpen      = "Keep a volume open while more than"
	CollectionSettingsKeepOpenAfter = "is free · below that it is closed for good and can be copied"
	CollectionSettingsGaps          = "If the next item doesn't fit, fill the gap with smaller items of this collection first"
	CollectionSettingsBig           = "Files bigger than a whole tape"
	CollectionSettingsBigNote       = " are the only thing that is ever split: such a file continues on the next volume, and both tapes say so."
	CollectionSettingsFillPart      = "This counts for the next time that tapeshelf writes. A volume that is closed already stays closed."

	CollectionSettingsSnapshots     = "Snapshots"
	CollectionSettingsSnapshotsPart = "This counts for the next snapshot. Those that are on tape stay as they are."

	CollectionSettingsCopies      = "Copies"
	CollectionSettingsCopiesHow   = "Full volumes are copied from tape to tape, and an open one when it is full."
	CollectionSettingsCopiesChain = "The second copy of a snapshot collection is a chain of its own. Each snapshot is written there from the NAS, after the first copy. It begins with the next snapshot, so the older ones stay on one tape."
	CollectionSettingsCopiesFewer = "With 1 copy, tapes that exist stay and still count. Only missing copies are no longer made."

	// The suggestion of a second copy, for the kinds that get one (collection.SuggestedCopies).
	CollectionSuggestTwo    = "Suggested: 2 copies."
	CollectionSuggestTwoWhy = "What this collection keeps may exist nowhere else. A second copy in another place protects against a broken tape, fire or theft."

	CollectionSettingsPlaces    = "Places of the copies"
	CollectionSettingsPlaceOpen = "not chosen yet"

	CollectionSettingsPreviews     = "Previews"
	CollectionSettingsPreviewsNote = "small pictures, so that you can find files by looking at them"
	CollectionSettingsPreviewsPart = "Each tape also gets the previews of its files. One that is no longer in tapeshelf can be loaded from there on the page Photos."

	CollectionSettingsLabels     = "Labels"
	CollectionSettingsLabelName  = "Name on the labels"
	CollectionSettingsLabelsNext = "next label:"
	CollectionSettingsLabelsPart = "New tapes get this name. Tapes that are formatted keep theirs, and printed labels keep their color, until you print them again."
)

// CollectionSettingsFor says what a kind is for, once it cannot change any more.
func CollectionSettingsFor(kind string) string {
	what := "You mostly add files."
	switch kind {
	case "snapshot":
		what = "You edit and delete files."
	case "photos":
		what = "An Archive that you can see."
	}
	return what + " The kind can't change any more, because something is on tape, and each kind writes its tapes in another way."
}

// CollectionSettingsLevels is an answer to how deep items are, with an example.
func CollectionSettingsLevels(levels, example string) string { return levels + " · " + example }

func CollectionSettingsWaiting(size string) string {
	return "is waiting · " + size + " is waiting now"
}

// CollectionSettingsTicked says how many of the items that wait go on tape.
func CollectionSettingsTicked(waiting string, one bool) string {
	if one {
		return "the only one that waits is ticked, none is kept for later"
	}
	return "all " + waiting + " that wait are ticked, none is kept for later"
}
func CollectionSettingsNoneWaits() string { return "no item waits now" }

// CollectionSettingsLater is for items that are kept for later. waiting is "" if no other
// item waits.
func CollectionSettingsLater(waiting, later, size string) string {
	kept := later + " kept for later, " + size
	if waiting == "" {
		return kept
	}
	return waiting + " that wait are ticked, " + kept
}

// CollectionSettingsVolumes is for more volumes than a sentence can name.
func CollectionSettingsVolumes(count string) string { return count + " volumes" }

// The places of the copies.
func CollectionSettingsOnlyAt(place string) string { return "Only at " + place + "." }
func CollectionSettingsAt(places string) string    { return "The tapes are at " + places + "." }
func CollectionSettingsPlace(copy string) string   { return "Copy " + copy + " belongs at" }

// CollectionSettingsCopyWork says what a second copy means for volumes that are full.
func CollectionSettingsCopyWork(volumes string, one bool, size string) string {
	if one {
		return "With 2 copies, the volume that is full already needs a second tape too: " + volumes + ", " + size + "."
	}
	return "With 2 copies, the volumes that are full already need a second tape each: " + volumes + ", " + size + "."
}

// CollectionSettingsCopyMissing is the same for a collection that keeps two already.
func CollectionSettingsCopyMissing(volumes string, one bool, size string) string {
	if one {
		return "Still without a second copy: " + volumes + ", " + size + "."
	}
	return "Still without a second copy: " + volumes + ", " + size + " together."
}

// What the settings make of the files.
const (
	CollectionCountsLabel    = "What these settings give"
	CollectionCountsLoading  = "Counting the items…"
	CollectionCountsRefresh  = "Refresh"
	CollectionCountsUnsaved  = "With the settings as you have changed them here. They are not saved yet."
	CollectionCountsMarked   = " marked "
	CollectionCountsUnknown  = "No scan has gone through all folders yet, so nobody knows the items."
	CollectionCountsTooLarge = "A larger number of levels helps, or a file "
	CollectionCountsTooEnd   = " in the folders inside."
	CollectionSmallFile      = "small file"
	CollectionSmallFiles     = "small files"
)

func CollectionCountsItems(items, largest string) string { return items + " · largest " + largest }

// CollectionCountsPacks gets a CollectionSmallFile or CollectionSmallFiles with its number.
func CollectionCountsPacks(files, packs string) string {
	return files + " → " + packs + " · a pack never mixes items"
}

func CollectionCountsTapes(size, tapes string) string {
	return size + " not on tape yet, for which one copy takes " + tapes
}
func CollectionCountsTooBig(items string, one bool) string {
	if one {
		return items + " is too large for every tape and is left out."
	}
	return items + " are too large for every tape and are left out."
}

// The folders of a collection, which change without Save.
const (
	CollectionFoldersTitle    = "Folders"
	CollectionFoldersNote     = "a change here counts at once, without Save"
	CollectionFoldersNone     = "No folder yet, so nothing is archived."
	CollectionFoldersRemove   = "Remove"
	CollectionFoldersOnlyTop  = "without subfolders"
	CollectionFoldersUnsaid   = "The next scan counts the files of a new folder. Nothing on the NAS is changed."
	CollectionFoldersUnassign = "In no collection yet:"
)

func CollectionFoldersAdd(folder string) string { return "Add " + folder }
func CollectionFoldersRemoveAsk(folder, collection string) string {
	return "Remove " + folder + " from " + collection + "? Nothing on the NAS is deleted, and what is on tape stays there. What isn't on tape yet is no longer archived."
}

// What is next to the settings: the tapes, and how the collection ends.
const (
	CollectionSideTapes     = "Tapes"
	CollectionSideNoTape    = "Nothing is on tape yet."
	CollectionSideOpenTapes = "Open in Tapes"

	CollectionSideFull   = "full"
	CollectionSideQueued = "queued · new tape"

	CollectionSideStop        = "Stop archiving"
	CollectionSideStopText    = "New files stop going to tape. Tapes already written stay in the catalog and can still be restored and checked. Nothing on the NAS changes, and you can go on later."
	CollectionSideStopped     = "Archiving is stopped"
	CollectionSideStoppedText = "New files don't go to tape. The tapes are in the catalog and can be restored and checked."
	CollectionSideGoOn        = "Archive again"
	CollectionSideLater       = "Later"
	CollectionSideLaterText   = "This collection waits until the others are on tape."
	CollectionSideNow         = "Don't wait for the others"

	CollectionSideDelete     = "Delete"
	CollectionSideDeleteText = "Nothing of this collection is on tape, so it can be deleted. The files on the NAS stay, and its folders are in no collection then."
	CollectionSideKeep       = "It can't be deleted, because tapes belong to it."
)

func CollectionSideMore(count string, one bool) string {
	if one {
		return count + " older volume, and"
	}
	return count + " older volumes, and"
}
func CollectionSideJobs(jobs string, one bool) string {
	if one {
		return "Job " + jobs + " stays. If you don't want it, cancel it on"
	}
	return "Jobs " + jobs + " stay. If you don't want them, cancel them on"
}
func CollectionSideStopLabel(collection string) string { return "Stop archiving " + collection }
func CollectionSideStopAsk(collection string) string {
	return "Stop archiving " + collection + "? New files no longer go to tape. Files on the NAS and tapes stay as they are."
}
func CollectionSideDeleteLabel(collection string) string { return "Delete " + collection }
func CollectionSideDeleteAsk(collection string) string {
	return "Delete the collection " + collection + " with its settings? The files on the NAS stay."
}

// CollectionSettingsSaved is next to the form after it was saved.
func CollectionSettingsSaved(time string) string { return "Saved at " + time + "." }

// CollectionSettingsKindFixed is for a page that is older than the first tape. reason is a
// sentence.
func CollectionSettingsKindFixed(reason, kind string) string {
	return reason + " It is still " + kind + ", and nothing is saved yet. Your other changes are in the form below. Look at them and press Save again."
}

// QuickClash says that two people have changed the same fields of a form that saves each
// change at once. name is the one that the user has typed, or "".
func QuickClash(fields, name string) string {
	text := "Somebody else has changed this in the meantime: " + fields + ". Your change was not saved, and the page shows theirs."
	if name != "" {
		text += " You had typed “" + name + "”."
	}
	return text + " Change it again if yours is the right one."
}

// CollectionSettingsClash says that somebody has saved other settings since the page was
// loaded. fields are those that are different there.
func CollectionSettingsClash(fields string) string {
	return "Somebody else has saved this page in the meantime and changed: " + fields + ". Nothing of yours is lost, and nothing is saved yet. Fields that you have changed have your value, the others have the new one. Look at them and press Save again."
}

// A collection with a few of its settings, in the setup.
const (
	QuickNoFolder = "no folder yet"
	QuickFolder   = "folder"
	QuickFolders  = "folders"
	QuickLeftOut  = "left out"
	QuickMore     = "More"
	QuickAll      = "All settings"
	QuickInsideOf = "Inside, but not a part of it:"
	QuickCommand  = "Before each one:"
	QuickPlaces   = "Add a place"
	QuickNotSaved = "Nothing that you change in this card is saved until the name is right."
	QuickWhy      = "Why:"
	QuickWaits    = "is waiting"
)

func QuickSoFar(size string) string { return size + " so far" }
func QuickWithout(size, folders string) string {
	return size + " without " + folders + " not scanned yet"
}
func QuickInside(collection string) string { return "in " + collection }

// QuickGrows says how a collection that nobody suggested fills its volumes, where a suggestion
// says why. this is the number of the volume that new files go to, and next the one after it.
func QuickGrows(kind, this, next string) string {
	if kind == "snapshot" {
		return "Vol. " + this + " starts with a full copy, then gets only the changes. When the next snapshot doesn't fit, Vol. " + next + " starts with a full copy again."
	}
	return "New files are added to Vol. " + this + " until it's full, then Vol. " + next + " continues with new files only."
}
