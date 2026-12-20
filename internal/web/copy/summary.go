package copy

import "strings"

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

	// The panel of a chosen entry.
	SummaryPanelClose     = "Close"
	SummaryPanelOnTape    = "On tape"
	SummaryRestore        = "Restore"
	SummaryRestoreVersion = "Restore this version"
	SummaryShowInFiles    = "Show in Files"
	SummaryFound          = "mark it as found"
	SummaryMoreVersions   = "There are more versions, which are not in this list."
	SummaryUnderOther     = "Nothing to restore here: its files are on tape, but they were written under another path."

	// The menu above the frame, and what it says about the chosen tape.
	SummaryTape         = "Tape"
	SummaryAllTapes     = "All tapes"
	SummaryShow         = "Show"
	SummaryTapeLost     = "is lost"
	SummaryTapeGone     = "was destroyed"
	SummaryTapeReplaced = "was replaced"
	SummaryTapeRetired  = "is not used any more"
	SummaryTapeDamaged  = "is damaged"
	SummaryTapeStandby  = "is not in use yet"
	SummaryOnlyHere     = "This summary is only in tapeshelf. The tape was written before it existed."
	SummaryTapeNone     = "The tape itself has no summary yet."
	SummaryTapeNext     = "It gets this one when something is written to it the next time."
	SummaryTapeKeeps    = "A full tape keeps the one it was closed with."
)

// SummarySub says whose summary it is, such as "Summary. 1,790 games from the exporter romm,
// Dec 18, 19:00".
func SummarySub(entries, exporter, when string) string {
	return "Summary. " + entries + " from the exporter " + exporter + ", " + when
}

// SummaryVersions is for a summary in which some entries are versions of one thing. things has
// its noun, such as "1,594 games".
func SummaryVersions(things, versions string) string { return things + ", " + versions + " versions" }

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

func SummaryPanelVersions(n string) string { return n + " versions" }

// The selection of several entries. The rest of its texts are those of the page Photos.
const (
	SummarySelect    = "Select"
	SummarySelectAll = "Select all"
)

func SummarySelectOne(title string) string { return "Select " + title }
func SummarySelected(n string) string      { return n + " selected" }

// SummaryCannotNow is about selected entries whose tapes were lost since then.
func SummaryCannotNow(n string, one bool) string {
	if one {
		return "1 of them cannot be restored now: no tape that can be read has it."
	}
	return n + " of them cannot be restored now: no tape that can be read has them."
}

// SummaryNotMore says why a tick was not taken.
func SummaryNotMore(max string) string {
	return "Nothing more was selected. At most " + max + " entries can be selected one by one, and fewer if their paths are long. Restore these first."
}

// SummaryNotOn is above the versions that the chosen tape does not have.
func SummaryNotOn(tape string) string { return "Not on " + tape }

// SummaryAsksFor says for which tapes a restore asks, in their order.
func SummaryAsksFor(tapes []string) string {
	return "A restore asks for " + strings.Join(tapes, ", then ") + "."
}

// SummaryTurnsUp is before SummaryFound.
func SummaryTurnsUp(tape string) string { return "If " + tape + " turns up, " }

// SummaryNoLongerListed is about an entry that the last answer of the exporter did not have.
func SummaryNoLongerListed(tapes []string) string {
	if len(tapes) == 0 {
		return "The exporter no longer lists it."
	}
	if len(tapes) == 1 {
		return "The exporter no longer lists it. The entry stays because " + tapes[0] + " has the files."
	}
	return "The exporter no longer lists it. The entry stays because tapes have the files: " + strings.Join(tapes, ", ") + "."
}

// SummaryNewer is about files on the NAS that no tape has yet, beside others that are on tape.
func SummaryNewer(n string, one bool) string {
	if one {
		return "1 file is new on the NAS, and no tape has it yet."
	}
	return n + " files are new on the NAS, and no tape has them yet."
}

// SummaryFrame names the frame for somebody who cannot see it.
func SummaryFrame(collection string) string { return "Summary of " + collection }

// SummaryTapeAt, SummaryTapeOnWay and the constants above follow the number of a tape.
func SummaryTapeAt(place string) string     { return "is at " + place }
func SummaryTapeOnWay(place string) string  { return "is on the way to " + place }
func SummaryTapeLostAt(place string) string { return SummaryTapeLost + ", last seen at " + place }
func SummaryTapeReplacedBy(tape string) string {
	return SummaryTapeReplaced + " by " + tape
}

// SummaryTapeOwn says which summary the tape itself has, such as "from Dec 12, with 1,604 games".
func SummaryTapeOwn(day, entries string) string {
	return "The tape itself has the summary from " + day + ", with " + entries + "."
}

func SummaryTapeCopy(n string) string { return "copy " + n }

// SummaryTapeEmpty and SummaryTapeEmptyText are for a tape without any entry.
func SummaryTapeEmpty(tape string) string { return "Nothing describes what " + tape + " has" }
func SummaryTapeEmptyText(exporter string) string {
	return "None of the entries from the exporter " + exporter + " is about a file on this tape."
}
