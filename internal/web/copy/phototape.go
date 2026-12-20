package copy

// The page on a tape with photos. Whoever reads it may know nothing about tapeshelf, and may
// have found the tape many years later, so it has plain words and no name of a button that is
// not on the page itself.
const (
	PhotoTapeIntro = "These are small previews of the photos and videos on this tape. The tape has each of them in its original quality. Click one to see where."

	PhotoTapeSummary  = "What the exporter of the collection says about these files"
	PhotoTapeHelp     = "What this is, and how to get a photo back"
	PhotoTapeWhat     = "This tape was written by tapeshelf, a program that keeps an archive on LTO tapes. You need no program for this page but a browser, and no internet. It is part of the tape and shows only what is on it."
	PhotoTapeBack     = "To get a photo back:"
	PhotoTapeSelect   = "Find it by its month, or search for a part of its name or of its folder. Then click it."
	PhotoTapeCopy     = "The page shows its place on the tape. Copy that file from the tape to your computer like any other file. The folder _tapeshelf, which this page is in, is at the top of the tape."
	PhotoTapePack     = "Some files are inside a file whose name ends with .tar. Every computer can open it, or a free program such as 7-Zip can. The page says which name the photo has in it."
	PhotoTapeAll      = "To get many files back, or all of them, follow"
	PhotoTapeAllAfter = ". It has the commands, and a way to check that every file is right."
	PhotoTapeReadme   = "README.txt"
	PhotoTapeSlow     = "A tape is slow at jumping back and forth, so pictures can take a minute to appear. It is faster if you first copy index.html and the folder photos next to it to a folder on your computer, and open the page there. The links to the photos work only on the tape itself."

	PhotoTapeShow        = "Show"
	PhotoTapeShowAll     = "All"
	PhotoTapeSelected    = "Place on the tape"
	PhotoTapeSelectHow   = "Click a photo, or go to it with the arrow keys and press Space. Its place on the tape is shown here."
	PhotoTapeNoScript    = "The photos need JavaScript, which is switched off in this browser. Without it, README.txt and the list manifest.csv.zst next to this page say where every file is."
	PhotoTapeNoPreviews  = "no previews"
	PhotoTapeMorePlaces  = "and {n} more. The list in manifest.csv.zst has all of them."
	PhotoTapePacked      = "In this file, its name is {name}."
	PhotoTapePart        = "This is one part of it, because it is larger than a tape. README.txt says how to put the parts together."
	PhotoTapeMissingNone = "There is no preview of it, but the tape has the photo or video itself."
)

// PhotoTapeSub says what the tape is.
func PhotoTapeSub(tape, files, years, at string) string {
	return "Tape " + tape + " · " + files + " · " + years + " · as of " + at
}

func PhotoTapeShowMissing(n string) string { return "Without a preview (" + n + ")" }

// PhotoTapeMissing says how many photos have no preview. The reasons follow it.
func PhotoTapeMissing(n string, one bool) string {
	if one {
		return "1 " + PhotosOne + " on this tape has no preview. The tape has the original all the same."
	}
	return n + " " + PhotosMany + " on this tape have no preview. The tape has the originals all the same."
}

func PhotoTapeNotMade(n string) string {
	return n + " had none when the tape was written: tapeshelf had not made it yet, or does not read that storage for previews."
}
func PhotoTapeUnreadable(n string) string {
	return n + " that cannot be shown as a picture, because the file is damaged or of a kind that tapeshelf does not know."
}
func PhotoTapeElsewhere(n string) string {
	return n + " with a preview that was only on another tape at that time."
}
func PhotoTapeNoRoom(n string) string {
	return n + " for which the tape had no room, because it was almost full."
}
