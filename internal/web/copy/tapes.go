package copy

// The pages about tapes.
const TapeCopy = "Copy a tape"

// The page that the code on a case opens.
const (
	CaseIsAt        = "It was last seen at"
	CaseIsInDrive   = "It is in the drive now."
	CaseOnTheWay    = "On the way"
	CaseBelongs     = "It should be at"
	CaseRight       = "It is where it should be."
	CaseHere        = "It is here now"
	CaseElsewhere   = "Is it at another place?"
	CaseReadOnly    = "You may only look, so you cannot say where it is."
	CaseNoTape      = "There is no tape yet"
	CaseNotThere    = "There is no such tape"
	CaseBroken      = "Something went wrong"
	CaseContents    = "On the tape"
	CaseWrittenLast = "Last written"
	CaseNote        = "Note"
	CaseEmpty       = "nothing yet"
)

// CaseLabel says which cartridge belongs into the case. The code has 8 characters.
func CaseLabel(tape, barcode string) string {
	return "The cartridge in this case must have the label " + tape + " or " + barcode + "."
}

// CaseCopyOf describes a copy. The original is empty if there is none any more.
func CaseCopyOf(volume, copy, original string) string {
	text := volume + " · copy " + copy
	if original != "" {
		text += " of " + original
	}
	return text
}

func CaseArrived(tape, place string) string {
	return "Done. tapeshelf knows now that " + tape + " is at " + place + "."
}

func CaseConfirmed(at string) string { return "Confirmed " + at + "." }

const CaseNeverConfirmed = "It was written there, and nobody has confirmed it since."

func CaseRoute(from, to string) string { return from + " → " + to }

func CasePacked(since, to string) string {
	return "Packed on " + since + ". Until somebody confirms that it is at " + to + ", tapeshelf treats it as on the way."
}

// Why a tape belongs somewhere.
const (
	CaseForCopy  = "The collection keeps this copy there."
	CaseForCheck = "It has to be read back in the drive soon."
	CaseForMore  = "It is not finished: more files go on it, or some were not read back yet."
)

func CaseForJob(job string) string { return "Job #" + job + " needs it in the drive." }

// What a tape is that does not count any more.
const (
	CaseLost      = "This tape is marked as lost. If you have it in your hand, mark it as found in tapeshelf. Until then, its files do not count as archived."
	CaseDestroyed = "This tape is marked as destroyed or erased. Nothing on it counts any more, and a label with this number can go."
	CaseDamaged   = "This tape is marked as damaged, so its files do not count as archived."
	CaseRetired   = "Nobody needs this tape any more. Its cartridge can be used again."
)

func CaseReplaced(by string) string {
	if by == "" {
		return "Another tape has taken the place of this one."
	}
	return by + " has taken the place of this tape. It does not count any more."
}

// What a number is that has no tape.
func CaseReserved(tape, volume string) string {
	return "The number " + tape + " is kept for a job that will write " + volume + ". Put this label on the blank tape that the job asks for."
}

func CasePrinted(tape string) string {
	return "This label was printed in advance. Put it on a blank tape: the next new tapes get these numbers, and then this page says what is on " + tape + "."
}

func CaseUnused(tape string) string {
	return "The number " + tape + " was given to a tape, but the tape could not be formatted. No other tape gets this number, so this label can go."
}

func CaseUnknown(tape string) string {
	return "tapeshelf does not know the number " + tape + ". The label may come from another tapeshelf, or from a catalog that was lost since. If there is a tape in the case, insert it into the drive: tapeshelf then says what it is."
}
