package copy

// The page with the photos of a collection. The texts of the grid itself are in
// static/photogrid.js, because that script is also on every tape with photos. The page
// gives it only what depends on the collection: PhotosOnTape and the functions after it.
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
)

func PhotosTapeName(tape, name string) string { return tape + " · " + name }

// PhotosOnTape says where the older previews are. keep is the setting, and the script puts
// the number of the tape in the place of {tape}.
func PhotosOnTape(keep string) string {
	which := "These previews are"
	switch keep {
	case "10y":
		which = "Previews older than 10 years are"
	case "5y":
		which = "Previews older than 5 years are"
	case "1y":
		which = "Previews from before last year are"
	}
	return which + " only on {tape}. Insert it to see them, about 10 s."
}

// What the photos that are on no tape wait for.
func PhotosWaitFor(size string) string { return "waits for " + size }
func PhotosGoTo(volume string) string  { return "goes to " + volume }

func PhotosLoad(tape string) string { return "Load from " + tape }

// What is selected.
const (
	PhotosSelection    = "Selection"
	PhotosNoSelection  = "Nothing selected"
	PhotosSelectHow    = "Click a photo, or go to it with the arrow keys and press Space. What you select stays selected while you look at other months and tapes."
	PhotosClear        = "Clear"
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
	return "Making previews: " + done + " of " + files + " photos and videos. They appear here by themselves."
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
	PhotosPreviewsAsk    = "Delete the previews of this collection from tapeshelf? The photos and the copies on tape stay. Until you load the previews again, you only see names here."
	PhotosPreviewsHint   = "A new size is made from the NAS right away; tapes already written get it the next time they're in the drive. Deleting only frees space here; the copies on tape stay. A video shows one frame."

	PhotosWithout     = "Without tapeshelf"
	PhotosWithoutHas  = "Each Photos tape has"
	PhotosWithoutFile = "/_tapeshelf/index.html"
	PhotosWithoutHow  = "Open it in any browser after mounting the tape with LTFS: the same grid, by month, with file names."
)

func PhotosPixels(n string) string             { return n + " px" }
func PhotosPreviewsUse(size, of string) string { return size + " · " + of }
