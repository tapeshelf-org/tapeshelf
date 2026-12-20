package copy

// The page Summary of a collection, around the frame with the view. The texts in the frame of
// tapeshelf itself are in static/summaryview, because they go onto tapes.
const (
	Summary         = "Summary"
	SummaryOpen     = "Open the summary"
	SummarySettings = "Settings"
	SummaryNoOne    = "Summary. This collection has no exporter."

	SummaryTryAgain = "Try again"
	SummaryGoesOn   = "Until it answers again, you see its last good summary. Writing to tape goes on without it."

	SummaryKept = "This collection has no exporter any more"

	SummaryFirst       = "There is no summary yet"
	SummaryFirstText   = "tapeshelf asks the exporter before the next write to tape, or when you press “Update now”. Then its answer is here."
	SummaryFirstFailed = "The exporter has not given a summary yet"
	SummaryFirstGoesOn = "Writing to tape goes on without it."

	SummaryNone     = "Nothing describes these files yet"
	SummaryNoneText = "An exporter is a small program that runs beside tapeshelf and knows what your files are: the titles and covers of games from RomM, or the rows of a spreadsheet. " +
		"tapeshelf asks it before every write, shows its answer here, and puts it on each tape, so that you can look through the tape in a browser years from now."
	SummaryNoneHow     = "The file docs/exporters.md of tapeshelf says how exporters work."
	SummaryAdd         = "Add an exporter"
	SummaryNotForKind  = "A collection of snapshots cannot have an exporter"
	SummaryNotForKind2 = "An exporter describes the files of a collection of the kind Archive or Photos."

	SummaryRestore = "Find and restore"
)

// SummarySub says whose summary it is, such as "Summary. 1,790 games from the exporter romm,
// Dec 18, 19:00".
func SummarySub(entries, exporter, when string) string {
	return "Summary. " + entries + " from the exporter " + exporter + ", " + when
}

// SummaryNothingOnTape is for a collection without any tape. volume and tape are "" if no
// write is queued.
func SummaryNothingOnTape(volume, tape string) string {
	if tape == "" {
		return "None of it is on tape yet."
	}
	return "None of it is on tape yet: Vol. " + volume + " is queued as " + tape + ", and the tape gets this summary too."
}

func SummaryAsking(since string) string { return "The exporter is being asked since " + since }

func SummaryFrom(day string) string { return "The summary is from " + day }

func SummaryFailed(day, message string) string {
	return "The exporter failed on " + day + ". " + message
}

func SummaryKeptText(entries string, one bool) string {
	if one {
		return "Nobody describes its files now. " + entries + " stays, because a tape has its files."
	}
	return "Nobody describes its files now. " + entries + " stay, because a tape has their files."
}

// SummaryChoose is in the place where the path of a chosen entry will be.
func SummaryChoose(one string) string { return "Choose a " + one + " to see here where its files are." }

// SummaryFrame names the frame for somebody who cannot see it.
func SummaryFrame(collection string) string { return "Summary of " + collection }
