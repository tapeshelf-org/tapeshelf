package copy

import "strconv"

// The pages about a lost or damaged tape of a chain on several tapes.
const (
	LostChainWhole     = "Whole"
	LostChainSaved     = "Whole on another chain"
	LostChainSavedNote = "This chain lacks files of them, and another one has these."
	LostChainLack      = "Lack files"
	LostChainLackMost  = "Lack most of their files"
	LostChainLackNote  = "The rest of each one still comes back."
	LostChainLackLess  = "Another chain has some of what is missing."
	LostChainGone      = "Gone"

	LostChainEnd      = "End this chain."
	LostChainHasEnded = "This chain has ended."

	LostChainElsewhereAll = "Another chain has all of them."
)

// LostChainSnapshotsWithout is "The 9 snapshots without T010".
func LostChainSnapshotsWithout(all int, tape string) string {
	if all == 1 {
		return "The snapshot without " + tape
	}
	return "The " + strconv.Itoa(all) + " snapshots without " + tape
}

// LostChainWhereFiles is "Where the 6,575 files of T010 still are".
func LostChainWhereFiles(files, tape string) string {
	return "Where the " + files + " of " + tape + " still are"
}

// LostChainLacks has what is missing in all snapshots together, such as "1,204 files (31 GB)".
func LostChainLacks(files string) string { return "this chain lacks " + files }

// LostChainWhen is "Mar 31 to May 30, on T009". Without inARow, there are other snapshots between these.
func LostChainWhen(first, last string, inARow bool, tapes []string) string {
	on := ", on " + And(tapes...)
	switch {
	case first == last:
		return first + on
	case inARow:
		return first + " to " + last + on
	}
	return "Some from " + first + " to " + last + on
}

// LostChainOfTape is "tape 2 of 3 of its chain".
func LostChainOfTape(place, tapes int) string {
	return "tape " + strconv.Itoa(place) + " of " + strconv.Itoa(tapes) + " of its chain"
}

func TapeOfChain(tape string, place, tapes int) string {
	return tape + " is " + LostChainOfTape(place, tapes) + "."
}

// LostOfChain is the first thing on the page. most means that each of lacking lacks most of its files.
func LostOfChain(tape string, all, gone, lacking int, most bool) string {
	of := " of the " + strconv.Itoa(all) + " snapshots"
	begin := "Without " + tape + ", "
	lack := LostChainLackFiles(lacking)
	if most {
		lack = oneOrMore(lacking, "lacks most of its files", "lack most of their files")
	}
	switch {
	case gone == 0 && lacking == 0:
		return begin + "every snapshot is still whole."
	case gone == 0:
		return begin + strconv.Itoa(lacking) + of + " " + lack + "."
	case lacking == 0:
		return begin + strconv.Itoa(gone) + of + " " + LostChainAreGone(gone) + "."
	}
	return begin + strconv.Itoa(gone) + of + " " + LostChainAreGone(gone) + ", and " + strconv.Itoa(lacking) + " " + lack + "."
}

// LostNowhere has the files that nothing else has, such as "2,833 files (508 GB)".
func LostNowhere(files string, one bool) string {
	if one {
		return files + " exists nowhere else."
	}
	return files + " exist nowhere else."
}

// LostFromAnotherChain says how many snapshots need another chain without the tape.
func LostFromAnotherChain(n int) string {
	return strconv.Itoa(n) + " " + oneOrMore(n, "comes", "come") + " back only with the files of another chain."
}

// What snapshots are without a tape, after "6 snapshots on T010 and T011".
func LostChainAreWhole(n int) string  { return oneOrMore(n, "is whole", "are whole") }
func LostChainAreGone(n int) string   { return oneOrMore(n, "is gone", "are gone") }
func LostChainLackFiles(n int) string { return oneOrMore(n, "lacks files", "lack files") }

func LostChainPart(snapshots string, tapes []string, are string) string {
	return snapshots + " on " + And(tapes...) + " " + are
}

func LostChainWithout(parts []string) string { return "Without it, " + And(parts...) + "." }

// LostChainTogether has what all snapshots of the chain lack.
func LostChainTogether(files string) string { return "This chain then lacks " + files + "." }

func LostChainElsewhere(files string) string { return "Another chain has " + files + " of these." }

// LostChainOver is about a tape of a chain after which another one has begun.
func LostChainOver(tape string) string {
	return "This chain had ended before, and a new one has begun. " + SnapshotsGoOn(tape)
}

// LostChainNext says what the next snapshot is. day is empty if nothing is scheduled, now means that somebody can take
// one, and only that no other tape has the last one with all of its files.
func LostChainNext(day string, now, only bool) string {
	text := "The next snapshot is a full copy on a new tape"
	if !only {
		text = "The next one begins a new chain with a full copy on a new tape"
	}
	switch {
	case day != "" && now:
		text += ", on " + day + " or when you take one now."
	case day != "":
		text += ", on " + day + "."
	case now:
		text += ", when you take one. It has no date yet."
	default:
		text += ". It has no date yet."
	}
	if only {
		text += " Until then, only your NAS is sure to have your folders."
	}
	return text
}

// LostStepMarkShort is LostStepMark for a tape that is no copy by itself.
func LostStepMarkShort(tape, reason string) string {
	return "Mark " + tape + " as " + reason + ". Restores do not ask for it."
}

// LostChainKeep is about the other tapes of the chain. rest means that no snapshot is whole any more.
func LostChainKeep(tapes []string, rest bool) string {
	text, them := "Keep "+And(tapes...)+". ", oneOrMore(len(tapes), "it", "them")
	if rest {
		return text + "What is left of the older snapshots is on " + them + "."
	}
	return text + "The older snapshots still need " + them + "."
}

// LostChainPutsOnTape is about the files that the NAS still has.
const LostChainPutsOnTape = "The next snapshot puts them on tape again."

// LostChainKeepsCopies says why no other tape has the files. copies is "1 copy".
func LostChainKeepsCopies(collection, copies string) string {
	return collection + " keeps " + copies + "."
}

func oneOrMore(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}
