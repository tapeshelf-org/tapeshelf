package copy

// The section Exporter of the page Collection settings, and what an exporter has said.
const (
	Exporter     = "Exporter"
	ExporterNote = "a small program beside tapeshelf that knows what your files are"

	ExporterAddress = "Address"
	ExporterExample = "http://films:8080"
	ExporterWait    = "Wait at most"
	ExporterTest    = "Test"

	ExporterUpdate    = "Update now"
	ExporterNever     = "It was not asked yet."
	ExporterNoSummary = "There is no summary yet."
	ExporterStays     = "The summary above stays."
	ExporterProblems  = "What was left out"

	ExporterHow = "tapeshelf asks it before every write, and each tape gets the summary of what is on it. " +
		"If there is no answer in time, the last good summary is used, and the write goes on."
	// ExporterTrust is what no browser prevents: a page can send data away with WebRTC.
	ExporterTrust      = "Use only an exporter that you trust. It can bring a page of its own for the summary, and no browser can keep such a page from sending the titles and paths of this collection to another server."
	ExporterRemove     = "Remove exporter"
	ExporterRemoved    = "The exporter is removed."
	ExporterRemoveNote = "Tapes keep the summary that is on them. docs/exporters.md says how exporters work."
)

func ExporterMinutes(n string, one bool) string {
	if one {
		return n + " minute"
	}
	return n + " minutes"
}

// ExporterAnswered says who has answered a test.
func ExporterAnswered(name, version string) string {
	if version == "" {
		return "✓ " + name + " answered"
	}
	return "✓ " + name + ", version " + version + ", answered"
}

func ExporterAsking(since, limit string) string {
	return "Asking since " + since + ", for at most " + limit
}

// ExporterAsked says when the last good answer came, whether a person has asked, and how long
// it took.
func ExporterAsked(when string, byHand bool, took string) string {
	return "Last asked " + when + ", " + exporterReason(byHand) + " · took " + took
}

func exporterReason(byHand bool) string {
	if byHand {
		return "by hand"
	}
	return "before a write"
}

// ExporterFailed says that the last run has changed nothing.
func ExporterFailed(when string, byHand bool, message string) string {
	return when + ", " + exporterReason(byHand) + ": " + message
}

// ExporterCounts has the entries with their name, such as "1,790 games".
func ExporterCounts(entries, pictures string) string {
	return entries + ", " + pictures + " with a picture"
}

func ExporterItemsWithout(n string, one bool) string {
	if one {
		return "1 item has no entry"
	}
	return n + " items have no entry"
}

// ExporterKept counts entries for what only a tape has.
func ExporterKept(n string) string { return n + " more for what is only on tape" }

func ExporterWithoutPath(n string, one bool) string {
	if one {
		return "1 entry is for a file that the collection does not have"
	}
	return n + " entries are for files that the collection does not have"
}

func ExporterLeftOut(n string, one bool) string {
	if one {
		return "1 entry was left out"
	}
	return n + " entries were left out"
}

// ExporterPicturesLeftOut counts pictures that cannot be used.
func ExporterPicturesLeftOut(n string, one bool) string {
	if one {
		return "1 picture was left out"
	}
	return n + " pictures were left out"
}

// ExporterPicturesWaiting counts those that tapeshelf has not made small yet.
func ExporterPicturesWaiting(n string, one bool) string {
	if one {
		return "1 picture is still to be made"
	}
	return n + " pictures are still to be made"
}

// ExporterPicturesMissing counts those that were lost, such as with previews.db.
func ExporterPicturesMissing(n string, one bool) string {
	if one {
		return "1 picture comes with the next answer"
	}
	return n + " pictures come with the next answer"
}

// ExporterMoreProblems is the end of a list that has only the first ones.
func ExporterMoreProblems(n string) string { return "and " + n + " more" }

func ExporterRemoveAsk(address string) string {
	return "Remove the exporter at " + address + "? What it has said about files that a tape has stays in the catalog, and the rest is deleted."
}
