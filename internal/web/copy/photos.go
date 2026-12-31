package copy

// The page with the photos of a collection. The texts of the grid itself are in
// static/photogrid.js, because that script is also on every tape with photos. The page
// gives it only PhotosOnTape, PhotosMaybeOnTape and the functions after it.
const (
	Photos       = "Photos"
	PhotosSearch = "find what you need by looking, then insert the tape it's on."
	PhotosLook   = "find what you need by looking. Nothing is on tape yet."
	PhotosOne    = "photo or video"
	PhotosMany   = "photos and videos"
	PhotosSet    = "Settings"

	PhotosNone     = "No photos yet"
	PhotosNoneText = "Photos and videos are here as soon as a scan has found them in the folders of this collection."
)

func PhotosIntro(size, files, years string) string {
	return size + " · " + files + " · " + years + " · "
}

// PhotosGone counts those that the NAS does not have any more.
func PhotosGone(n string) string { return n + " more only on tape · " }

// The filter.
const (
	PhotosFilter    = "Filter"
	PhotosJump      = "Jump to"
	PhotosTape      = "Tape"
	PhotosTapeAll   = "All tapes"
	PhotosTapeNone  = "Not on tape yet"
	PhotosText      = "Folder or name"
	PhotosTextEg    = "e.g. 2019/12"
	PhotosGrid      = "Grid"
	PhotosGridSmall = "Small"
	PhotosGridMid   = "Medium"
	PhotosGridLarge = "Large"
	PhotosWhole     = "Select whole"
)

func PhotosTapeName(tape, name string) string { return tape + " · " + name }

// PhotosOnTape is where the previews of some months are. The script puts the number of the
// tape in the place of {tape}.
const PhotosOnTape = "These previews are only on {tape}. Load them from there, and they stay here for at least 30 days."

// What the photos that are on no tape wait for.

// PhotosMaybeOnTape is there if nobody knows what the tape has.
const PhotosMaybeOnTape = "Some of these photos are not on the NAS any more. {tape} may have their previews."

func PhotosLoad(tape string) string { return "Load from " + tape }

// What is selected.
const (
	PhotosSelection    = "Selection"
	PhotosNoSelection  = "Nothing selected"
	PhotosSelectHow    = "Click a photo, or go to it with the arrow keys and press Space. For a whole month or year, use the buttons above the photos. What you select stays selected while you look at other months and tapes."
	PhotosRestore      = "Restore"
	PhotosRestoreOrder = "Picks from different tapes are restored in one job, one tape after another."
)

// How far the previews of all collections are, while some are missing.
const (
	PhotosProgress      = "Previews"
	PhotosProgressRetry = " previews are still missing, because some files could not be read. tapeshelf tries again after the next scan."
	PhotosProgressWaits = " previews are still missing. The work goes on after "
	PhotosProgressAfter = ", so that both do not need the disk at once."
)

func PhotosProgressMaking(done, files string) string {
	return "Making previews: " + done + " of " + files + " photos and videos. They appear here by themselves, the newest first."
}
func PhotosProgressNoRoom(free, floor string) string {
	return " previews are still missing. The disk with the catalog has only " + free + " free, and " + floor + " have to stay free for the catalog itself. Make room there. tapeshelf looks again every hour."
}
func PhotosProgressJob(job string) string { return "job #" + job }

// The previews.
const (
	PhotosPreviews       = "Previews"
	PhotosPreviewsFor    = "for this collection"
	PhotosPreviewsChange = "Change"
	PhotosPreviewsSize   = "Size"
	PhotosPreviewsKeep   = "Kept here"
	PhotosPreviewsGPS    = "GPS location"
	PhotosPreviewsGPSOn  = "saved"
	PhotosPreviewsGPSOff = "not saved"
	PhotosPreviewsHere   = "In tapeshelf"
	PhotosPreviewsNone   = "none yet"
	PhotosPreviewsOnTape = "On tape"
	PhotosPreviewsNoTape = "nothing yet"
	PhotosPreviewsFile   = "/_tapeshelf/previews.zip"
	PhotosPreviewsDelete = "Delete these previews from tapeshelf"
	PhotosPreviewsHint   = "A new size is made from the NAS right away. Tapes already written keep the size they have, also when you load previews from them. Deleting only frees space here; the copies on tape stay. A video shows one frame."

	PhotosWithout     = "Without tapeshelf"
	PhotosWithoutHas  = "Each Photos tape has"
	PhotosWithoutFile = "/_tapeshelf/index.html"
	PhotosWithoutHow  = "Open it in any browser after mounting the tape with LTFS: the same grid, by month, with file names."
)

func PhotosPixels(n string) string { return n + " px" }
func PhotosPreviewsMaybe(tape string) string {
	return "Some photos are only on tape, and tapeshelf does not know which previews " + tape + " has. It may have those that are missing here."
}
func PhotosPreviewsUse(size, of string) string { return size + " · " + of }

// The dialog that deletes the previews of one collection.
const (
	PhotosDeleteGo      = "Deleted here"
	PhotosDeleteStay    = "Stay here"
	PhotosDeleteStayWhy = "No tape that tapeshelf can rely on has them, so nobody could load them back."
	PhotosDeleteNoneGo  = "No tape that tapeshelf can rely on has these previews, so they all stay. Write the photos to a tape first."
	PhotosDeleteEmpty   = "There are no previews of this collection in tapeshelf."
	PhotosDeleteAfter   = "The photos and the tapes stay as they are. Until you load the previews from a tape again, the page Photos shows only names for them."
	PhotosDeleteYes     = "Delete from tapeshelf"
	PhotosDeleteNo      = "Keep them"
	PhotosDeleteFailed  = "Delete previews"
)

func PhotosDeleteTitle(collection string) string {
	return "Delete the previews of " + collection + "?"
}

// PhotosDeleteMany has "12,000 previews" and their size.
func PhotosDeleteMany(previews, size string) string { return previews + " · " + size }

func PhotosDeleteLoading(job string) string {
	return "Job #" + job + " loads previews of this collection. Cancel it first, or wait until it has ended."
}
