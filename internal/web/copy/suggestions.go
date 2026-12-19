package copy

// The suggestions, and the guesses for folders without a collection.

const (
	SuggestHow    = "How we suggest"
	SuggestHowAll = "Only names, sizes and dates are read. The numbers decide, never the name of a folder:"
	SuggestHowNot = "The type of a file alone never decides. Where the numbers say little, we don't guess. Nothing is created or left out before you say so."

	SuggestTitle      = "Suggested from the scan"
	SuggestOne        = "suggestion"
	SuggestMany       = "suggestions"
	SuggestAdd        = "Add"
	SuggestUndo       = "Undo"
	SuggestScanning   = "We suggest collections when the scan has ended."
	SuggestOlder      = "These are from the scan before. They can change when this one ends."
	SuggestNever      = "After the first scan, we suggest collections here."
	SuggestUnfinished = "The first scan did not get to its end, so there is nothing to suggest collections from. Scan again."
	SuggestNothing    = "The scan has found nothing that is clear enough to suggest a collection. Below is what we know about each folder."
)

// SuggestRules explain the rules that lead to something, in the order in which they are
// asked. docs/product.md, "Suggestions", has their limits.
var SuggestRules = []struct{ Seen, Then string }{
	{"Nearly everything is from the last three months, and nothing stays", "leave out"},
	{"Mostly images, and some videos", CollectionKind("photos")},
	{"Old folders and large files stay as they are while new ones arrive", CollectionKind("archive")},
	{"Nothing new for a year, or very many small files that nobody touches", CollectionKind("archive")},
	{"New files lie among old ones, and none is large", CollectionKind("snapshot")},
}

// Measured has the numbers of a folder for SuggestReason, as they are shown.
type Measured struct {
	Files string // "1,204 files"
	// Share is the part that the reason is about, such as "93 %".
	Share string
	// Videos is the part of the videos, or "" without any.
	Videos string
	// NewItems and Changed are "9 items" and "2". OldItems are the others, as "203".
	NewItems, OldItems, Changed string
	// Newest is the month of the last change, or "" if nobody knows it.
	Newest string
	// Recent is how many files are from the last year, or "" without any.
	Recent string
	// InFolders means that people work in several folders, and not in most of the files.
	InFolders bool
}

// SuggestReason says why tapeshelf suggests something, or why it does not. reason is a
// collection.Reason.
func SuggestReason(reason string, m Measured) string {
	switch reason {
	case "short_lived":
		return m.Share + " of the files are newer than 3 months, so hardly anything stays here."
	case "pictures":
		text := m.Share + " of the files are images"
		if m.Videos != "" {
			text += " and " + m.Videos + " are videos"
		}
		return text + "."
	case "small_files":
		return m.Files + ", " + m.Share + " of them below 1 MB, and the old ones stay as they are. Packing them keeps the tape streaming and the LTFS index small."
	case "growing_items":
		if m.Changed == "" {
			return m.NewItems + " added in the last year, none of the old ones changed."
		}
		return m.NewItems + " added in the last year, only " + m.Changed + " of the " + m.OldItems + " old ones changed."
	case "quiet":
		switch {
		case m.Recent != "":
			return "Only " + m.Recent + " of " + m.Files + " changed in the last year."
		case m.Newest != "":
			return "Nothing has changed since " + m.Newest + "."
		}
		return "Nothing has changed for a year."
	case "often_changed":
		if m.InFolders {
			return "In " + m.Changed + " of " + m.OldItems + " older folders, something changed in the last 3 months. All folders are written as they are on the same day."
		}
		return m.Share + " of the files changed in the last 3 months, next to older ones. All folders are written as they are on the same day."
	case "partly_changing":
		return m.Share + " of the files have not changed for a year, and the rest is newer."
	case "small_folders":
		return "Each of these folders is too small for tapes of its own, and the same kind fits all of them."
	case "few_files":
		return "There are too few files to say what this is."
	case "same_date":
		return "Nearly all files are from the last month, as after copying them here. So their dates say nothing yet."
	case "mixed":
		return "The folders inside say more than all of it together."
	case "unclear":
		return "The sizes and dates don't say what this is."
	case "not_scanned":
		return "No scan has looked into it."
	}
	return ""
}

// The guess after the reason.
const (
	GuessLeaveOut  = "Our guess: leave it out."
	GuessAfterScan = "Our guess: decide after a scan."
)

func GuessAddTo(collection string) string { return "Our guess: " + collection + "." }
func GuessNew(kind string) string         { return "Our guess: a new collection, " + kind + "." }

// GuessInside lists the guesses for the folders inside, each from one of the next three.
func GuessInside(parts string) string                 { return "Our guess: " + parts + "." }
func GuessInsideLeaveOut(folder string) string        { return "leave out " + folder }
func GuessInsideAdd(folder, collection string) string { return folder + " to " + collection }
func GuessInsideNew(folder, kind string) string       { return folder + " as " + kind }
func GuessInsideMore(count string) string             { return count + " more" }

// What a suggested collection would have, besides what the list of collections shows too.

// SuggestPacks is for a collection with packs.
func SuggestPacks(size string) string {
	return "files below " + size + " in packs"
}

// SuggestStart says when a volume begins. size is "" if it needs no minimum.
func SuggestStart(size string) string {
	if size == "" {
		return "a tape starts with any amount"
	}
	return "a tape starts when " + size + " wait"
}
