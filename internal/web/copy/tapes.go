package copy

// The tabs of the pages Tapes, Places & trips and Print labels.
const (
	TapesGroup = "Tapes and labels" // read out by screen readers
	TapesAll   = "All tapes"
)

// The line under the title of Tapes.
const (
	TapesNone       = "No tapes yet"
	TapesNumberNote = "Blank tapes get their number when they are first written."
)

// TapesVolumes has the number of tapes with a first copy and of those with another one.
func TapesVolumes(volumes, copies string) string {
	if copies == "" {
		return volumes
	}
	return volumes + " and " + copies
}

// TapesNotFinished is about tapes that are a copy which does not count yet. copies is "1 copy".
func TapesNotFinished(copies string) string { return copies + " not finished" }

// TapesNotCounted has the number of tapes that are lost, replaced and so on.
func TapesNotCounted(tapes string) string { return tapes + " not in use any more" }

// The filter of the list.
const (
	TapesFilter         = "Filter the tapes" // read out by screen readers
	TapesFind           = "Find a tape"
	TapesFindSample     = "Number, volume or note"
	TapesAnyCollection  = "All collections"
	TapesAnyPlace       = "All places"
	TapesAnyState       = "Any status"
	TapesOnTheWay       = "On the way"
	TapesFilterShow     = "Show"
	TapesFilterAll      = "Show all tapes"
	TapesFilterNone     = "No tape is like that."
	TapesFilterOnePlace = "Place"
	TapesFilterOneState = "Status"
)

// TapesFiltered has how many tapes the filter leaves, and how many there are.
func TapesFiltered(shown, all string) string { return shown + " of " + all }

// The list without any tape.
const (
	TapesEmpty      = "Nothing is on tape yet"
	TapesEmptyQueue = "See the queue"
	TapesEmptyNext  = "The first job that writes gives a blank tape its number, and then the tape is here."
)

func TapesEmptyBlank(tapes string) string { return "You have " + tapes + " on the shelf." }

const (
	TapesEmptyNoBlank   = "You have no blank tapes on the shelf either."
	TapesEmptyUncounted = "Nobody has counted the blank tapes yet. Say at the top how many you have."
)

// The columns of the list.
const (
	TapesColumnTape    = "Tape"
	TapesColumnVolume  = "Volume"
	TapesColumnUsed    = "Used"
	TapesColumnCopies  = "Copies"
	TapesColumnWhere   = "Where"
	TapesColumnWritten = "Written"
	TapesColumnStatus  = "Status"
)

// TapesVolume is the second part of the name of a volume.
func TapesVolume(number string) string   { return "Vol. " + number }
func TapesPacked(items string) string    { return items + ", packed" }
func TapesCopyNumber(copy string) string { return "copy " + copy }
func TapesCopyOf(original string) string { return "of " + original }
func TapesReplaces(tape string) string   { return "takes the place of " + tape }

// TapesCopies is how many of the copies there are. note says what is missing, or is "".
func TapesCopies(have, wanted, note string) string {
	text := have + "/" + wanted
	if note != "" {
		text += " · " + note
	}
	return text
}

// What becomes of a copy that is missing.
const (
	TapesCopyQueued   = "queued"
	TapesCopyWhenFull = "when full"
	TapesCopyNoTape   = "no tape"
	TapesCopyNoJob    = "not queued"
	TapesCopySoon     = "soon"
	TapesCopyMaking   = "being made"
	TapesCopyRests    = "job waits"
	TapesCopyBegun    = "not finished"
	TapesFirstFiles   = "being written"
	TapesFirstNone    = "nothing yet"
	TapesNothing      = "–"
)

// Where a tape is.
const TapesInDrive = "in the drive"

func TapesOnTheWayTo(place string) string { return "on the way to " + place }
func TapesLastAt(place string) string     { return "last at " + place }

// The states of a tape.
const (
	TapesOpen      = "Open"
	TapesFull      = "Full"
	TapesCheckDue  = "Check due"
	TapesLost      = "Lost"
	TapesDamaged   = "Damaged"
	TapesDestroyed = "Destroyed"
	TapesReplaced  = "Replaced"
	TapesRetired   = "Retired"
	TapesStandby   = "Not in use yet"
	TapesSuspect   = "Suspect"
	TapesLacks     = "Lacks files"
)

// The details of one tape.
const (
	TapeDetails     = "Details of the tape" // read out by screen readers
	TapeChoose      = "Choose a tape to see its copies, where it is and what is on it."
	TapeBackToList  = "All tapes"
	TapeNowInDrive  = "In the drive now"
	TapeSeeJob      = "See the job"
	TapeSayArrived  = "Say where it is"
	TapeSeeNew      = "Show the new tape"
	TapeGoneTitle   = "Does not count any more"
	TapeCollection  = "Collection"
	TapeLastCheck   = "Last check"
	TapeNeverRead   = "not read back yet"
	TapeNotWhole    = "none of the whole tape yet" // of a suspect one, nobody knows more
	TapeReadOnce    = TapeNotWhole + "; each file was read back after it was written"
	TapeBarcode     = "Barcode"
	TapeNote        = "Note"
	TapeBrowse      = "Browse files"
	TapeCheckAdd    = "Add a check to the queue"
	TapePrintLabel  = "Print label"
	TapeMarkFound   = "Mark it as found"
	TapeKeep        = "I still have this tape"
	TapeMarkLost    = "Mark as lost or damaged…"
	TapeCopyThis    = "Copy just this tape"
	TapeCopyDetails = "See the copy"
	TapeCopyMake    = "Make the copy"
)

// TapeCannotCheck takes the place of the button for a check, on every page that has one.
func TapeCannotCheck(tape string) string {
	return "No drive here can read " + tape + ", so it cannot be checked."
}

func TapeUnknown(tape string) string { return "tapeshelf knows no tape " + tape + "." }

// TapeInDriveWorks is for a job that uses the tape.
func TapeInDriveWorks(job string) string { return "Job #" + job + " uses it, so leave it there." }

const TapeInDriveIdle = "No job uses it. You can eject it on the page " + Jobs + "."

func TapeOnTheWay(from, to string) string { return "On the way from " + from + " to " + to }

func TapeOnTheWayNote(since, to string) string {
	return "It left on " + since + ". Until somebody confirms that it is at " + to + ", it counts in both places."
}

// A tape about which something is wrong that came after its last check.
const (
	TapeSuspect     = "Check this tape first"
	TapeSuspectNote = "Something on it could not be written or read. Until a check has read the whole tape without a problem, nothing more is written to it, and nothing is copied from it."
)

// The copies of the volume on a tape. copies is "2 copies".

const TapeOneCopy = "One copy, as the collection asks"

func TapeCopiesComplete(copies string) string { return copies + ", as the collection asks" }

// An old first copy that a recovery of the catalog has kept beside a newer tape.
func TapeKept(by string) string { return "Still counts beside " + by }
func TapeKeptNote(by string) string {
	return "The catalog does not have every file of this tape on " + by + ", which is newer."
}

// TapeLeft is about an old tape that still counts, while the newer one does not. is is why, such as "lost".
func TapeLeft(by string) string { return "Still counts without " + by }
func TapeLeftNote(by, is string) string {
	return by + ", which is newer, is " + is + ". This tape has files of the same volume, but maybe not all of them."
}

func TapeCopiesMore(copies string) string { return copies + ", more than the collection asks for" }

func TapeCopyAt(tape, place string) string { return tape + " at " + place }

func TapeOneCopyNote(collection, place string) string {
	return collection + " is set to keep 1 copy. With 2, this full volume would be copied to a new tape for " + place + "."
}

func TapeOneCopyOpen(collection string) string {
	return collection + " is set to keep 1 copy. With 2, this volume would be copied to a new tape when it is full."
}

// TapeOneCopyChain is about a chain of snapshots. several means that it can be on more than one tape.
func TapeOneCopyChain(collection string, several bool) string {
	if several {
		return collection + " is set to keep 1 copy. With 2, every snapshot would also be written to a second chain, which lives in another place."
	}
	return collection + " is set to keep 1 copy. With 2, every snapshot would also be written to a second tape, which lives in another place."
}

// TapeAnotherPlace stands for a place when there is only the one with the drive.
const TapeAnotherPlace = "another place"

func TapeKeepTwo(collection string) string { return "Keep 2 copies of " + collection }

// What follows when a collection keeps two copies. It is a question, so each is a sentence.

func KeepTwoAsk(collection string) string { return "Keep 2 copies of " + collection + "?" }

func KeepTwoPlace(place string) string { return "Copy 2 goes to " + place + "." }

const KeepTwoNoPlace = "There is no other place yet, so copy 2 stays with the first one until you add a place."

// KeepTwoNoTape is for volumes whose copies a job has begun already.
const KeepTwoNoTape = "no blank tape"

// KeepTwoFull is about the volumes that are copied at once. takes is an estimate, or "".
func KeepTwoFull(volumes, tapes, takes string, one bool) string {
	text := volumes + " are copied next. That needs " + tapes
	if one {
		text = volumes + " is copied next. That needs " + tapes
	}
	if takes != "" {
		text += " and " + takes + " of the drive"
	}
	return text + "."
}

func KeepTwoEnough(blank string) string {
	return "You have " + blank + ", which is enough."
}

func KeepTwoBuy(blank, buy string) string {
	return "You have " + blank + ". With everything else that waits, buy " + buy + " more."
}

const KeepTwoNotCounted = "Nobody has counted the blank tapes, so see whether you have enough."

// KeepTwoLater is about the volumes that come later.
func KeepTwoLater(others bool) string {
	if others {
		return "Every other volume is copied when it is full."
	}
	return "Each volume is copied when it is full, to a blank tape of its own."
}

func TapeCopyMissing(copy string) string { return "Copy " + copy + " is missing" }

// TapeCopyMissingNote has the reason as on the page Jobs, or "".
func TapeCopyMissingNote(collection, copies, why string) string {
	text := collection + " keeps " + copies + ", and no job makes this one"
	if why != "" {
		text += ": " + why
	}
	return text + "."
}

func TapeCopyNoBlankNote(collection, copies string) string {
	return collection + " keeps " + copies + ", and no job makes this one. No blank tape is left that isn't planned, so buy one more."
}

func TapeCopyUnderWay(copy string) string { return "Copy " + copy + " is being made" }

func TapeCopyUnderWayNote(tape string) string {
	return "It is on " + tape + ", and does not count until everything on it was read back."
}

// TapeCopyRestsNote is for a copy whose job waits, is paused or has stopped.
func TapeCopyRestsNote(tape, job string) string {
	return "It is on " + tape + ", and does not count until everything on it was read back. Job #" + job + " does that when it goes on."
}

// What a tape says that was formatted and on which nothing counts yet.
const (
	TapeFirstFiles = "The first files are being written"
	TapeFirstNone  = "Nothing is on it yet"
)

func TapeFirstFilesNote(job string) string {
	return "Job #" + job + " writes them. They count as soon as they are safely on the tape, and then this page says how many copies there are."
}

func TapeFirstWaitsNote(job string) string {
	return "Job #" + job + " formatted it and waits now, is paused, has stopped, or has not had its turn. It writes the first files when it goes on."
}

func TapeFirstNoneNote(collection string) string {
	return "A job has formatted it and ended before any file was safely on it. The next files of " + collection + " go on it."
}

func TapeCopyBegun(copy string) string { return "Copy " + copy + " is not finished" }

func TapeCopyBegunNote(tape, why string) string {
	text := "It is on " + tape + ", and does not count because something on it is missing or was not read back"
	if why != "" {
		text += ": " + why
	}
	return text + "."
}

func TapeCopyWaits(copy string) string { return "Copy " + copy + " is in the queue" }

func TapeCopyWaitsNote(from, to, place string) string {
	return "A blank tape becomes " + to + ", with everything that is on " + from + ". It goes to " + place + "."
}

func TapeCopyLater(copy string) string { return "Copy " + copy + " comes when this volume is full" }

func TapeCopyLaterNote(collection, copies string) string {
	return collection + " keeps " + copies + ". A tape is copied as a whole, when nothing is added to it any more."
}

// TapeCopyChain is about the newest snapshot on a tape, which copy 2 or 3 does not have.
func TapeCopyChain(copy string) string { return "Copy " + copy + " lacks the last snapshot here" }

// TapeCopyChainNote has why no job writes it, or "" if one does or if it is too late for it.
func TapeCopyChainNote(collection, copies, why string) string {
	text := collection + " keeps " + copies + ". Each is a chain of its own, which is written from the NAS after the first one"
	if why != "" {
		return text + ": " + why + "."
	}
	return text + ", and only the newest snapshot of the collection still goes there."
}

// The facts about a tape in a chain on several tapes.
const (
	TapeChain    = "Chain"
	TapeNeeds    = "Also needs"
	TapeNeededBy = "Needed by"
)

func TapeInChain(place, tapes string) string { return "tape " + place + " of " + tapes }

func TapeNeededByNote(tapes []string) string { return "the snapshots on " + ElsewhereJoin(tapes) }

// TapeNext is the volume after the one on the tape.
func TapeNext(volume, tape string) string { return volume + " queued as " + tape }

// TapeChecked has when the whole tape was read back, and what. What is wrong with a tape
// is in its state, so this line is only about tapes without a problem. items is empty if
// nobody has counted them.
func TapeChecked(day, items string, withWrite bool) string {
	text := day + " · read back"
	if withWrite {
		text = day + " · written and read back"
	}
	if items != "" {
		text += ", " + items + " OK"
	}
	return text
}

func TapeItemsOfItems(count, items string) string { return count + " of " + items }

func TapeCheckDue(since string) string { return "The next one has been due since " + since + "." }

// TapeCheckFailed adds the day of a check that has failed after the last one that passed, such
// as "Mar 2 · read back · failed on Jul 3". The Files pages say it in the same way.
func TapeCheckFailed(last, day string) string { return last + " · failed on " + day }

// What is on the tape for a time without tapeshelf. The names are those of the files in
// /_tapeshelf/; see docs/product.md, "What is on every tape".
const (
	TapeReadable        = "Readable without tapeshelf"
	TapeReadableFolder  = "/_tapeshelf/"
	TapeReadme          = "README.txt"
	TapeReadmeNote      = "what this is, how to get files back"
	TapeManifest        = "manifest.csv.zst"
	TapeCatalog         = "catalog.db.zst"
	TapeReadableNote    = "Kept in the tape's small index area, so it reads in seconds. The cartridge chip also says"
	TapeReadableNothing = "The first job that writes to this tape puts a description, a list of the files and a copy of the catalog into this folder."
)

// TapeManifestNote has the files, and the items and packs if there are any.
//
// files is empty for a tape that does not count any more: the catalog does not add it up.
func TapeManifestNote(files, items, packs string) string {
	text := files
	if files == "" {
		text = "the list of its files"
	}
	switch {
	case items != "" && packs != "":
		text += " in " + items + " and " + packs
	case items != "":
		text += " in " + items
	}
	return text + ", with sha256"
}

func TapeCatalogNote(tapes, day string) string { return tapes + ", as of " + day }

// The form for the place and the note of a tape.
const (
	TapeEdit          = "Change the place or the note"
	TapeEditPlace     = "It is at"
	TapeEditNote      = "Note"
	TapeEditNoteHint  = "For example what is special about this cartridge."
	TapeEditSave      = "Save"
	TapeEditInDrive   = "It is in the drive, so its place is known."
	TapeEditGone      = "Nobody knows where this tape is."
	TapeEditDestroyed = "This tape is nowhere any more."
)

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

const (
	CaseNeverConfirmed = "It was written there, and nobody has confirmed it since."
	CaseEmptyThere     = "It was formatted there, and nobody has confirmed it since."
)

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
	CaseStandby   = "The collection moves to this tape, and it has not taken the place of the old ones yet. Until then, only the old tapes count."
)

func CaseReplaced(by string) string {
	if by == "" {
		return "Another tape has taken the place of this one."
	}
	return by + " has taken the place of this tape. It does not count any more."
}

// CaseOlderCopy is about an old tape that still counts, with its role, such as "copy 2 of T012".
func CaseOlderCopy(by, role string) string {
	return by + " has taken the place of this tape. It still counts, as " + role + "."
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

// The page about a copy of one tape.

func CopyTitle(volume string) string { return "Copy " + volume + " to a new tape" }

const (
	CopyNeverChanges = "a full volume, so it never changes"
	CopyStillOpen    = "still open"
)

// The job that makes the copy, or the question whether to make one.

func CopyQueued(place string) string   { return "Queued · " + place }
func CopyMissing(copy string) string   { return "Copy " + copy + " is missing" }
func CopyOneMore(copies string) string { return "One more than " + copies }

func CopyByItself(collection, copies, volume string) string {
	return "Added by itself because " + collection + " keeps " + copies + " and " + volume + " is full."
}

func CopyAddedBy(user string) string { return "Added by " + user + "." }

// CopyStarts says when the job begins. after is the volume before it and in an
// estimate; each can be "". next means that no other job comes before it.
func CopyStarts(after, in string, next bool) string {
	switch {
	case after != "" && in != "":
		return "Starts after " + after + ", " + in + " from now."
	case after != "":
		return "Starts after " + after + "."
	case in != "":
		return "Starts " + in + " from now."
	case next:
		return "It is the next one, and starts when a drive is free."
	}
	return "Starts when the jobs before it are done."
}

func CopyNotice(tape string) string { return "You'll get a notification to insert " + tape + "." }

func CopyUnderWay(job string) string { return "Job #" + job + " makes this copy." }

const CopySeeJob = "See it in " + Jobs

const (
	CopyToFront = "Move to the front"
	CopyRemove  = "Remove"
)

func CopyMissingNote(collection, copies, volume string) string {
	return collection + " keeps " + copies + ", and no job makes this one of " + volume + "."
}

func CopyOneMoreNote(collection, copies, volume string) string {
	return collection + " keeps " + copies + ", and " + volume + " has that. You can still make one more, only of this tape."
}

const CopyWaitsForBlank = "No blank tape is left that isn't planned. This one then waits until you have another."

func CopyMake(place string) string { return "Make a copy for " + place }

// A copy that was begun, and one that cannot be made now.

const (
	CopyGoOn    = "Go on with the copy"
	CopyRefused = "Not possible now"
)

func CopyGoesOnNote(tape string) string {
	return "A job has begun it on " + tape + ", and the next one goes on there."
}

func CopyLeavesNote(tape string) string {
	return "It was begun on " + tape + ", but no drive here can write to that tape. A new tape takes its place."
}

// Why a tape cannot be copied.

func CopyOpenTitle(volume string) string { return volume + " is not full yet" }
func CopyOpenNote(copies string) string {
	text := "More files go on this tape, and a copy would soon lack them. A tape is copied as a whole when it is full."
	if copies != "" {
		text += " That happens by itself, because the collection keeps " + copies + "."
	}
	return text
}

func CopyChainTitle(collection string) string { return collection + " has a chain of snapshots" }

// CopyChainNote is CopyWhyChain without a copy to look at. several means that a chain can be on more than one tape.
func CopyChainNote(several bool) string {
	own := "a tape of its own"
	if several {
		own = "tapes of its own"
	}
	return "Snapshot collections are different: their tapes are never copied. With 2 copies in the settings of the collection, each new snapshot is also written from the NAS to a second chain, on " + own + "."
}

func CopySuspectTitle(tape string) string { return "Check " + tape + " first" }

const CopySuspectNote = "Something on this tape could not be written or read. A copy would have the same problem, so nothing is copied before a check has read the whole tape without one."

func CopyGoneTitle(tape string) string { return tape + " does not count any more" }

const CopyGoneNote = "It is lost, damaged, destroyed, replaced or retired, so nothing is copied from it. Copy another tape with the same volume, or rebuild this one."

// CopyGoneAlone is CopyGoneNote for a tape that nothing rebuilds.
const CopyGoneAlone = "It is lost, damaged, destroyed, replaced or retired, so nothing is copied from it. No new tape is made in its place either."

func CopyStandbyTitle(tape string) string { return tape + " does not count yet" }

func CopyEnoughTitle(volume, copies string) string { return volume + " has " + copies }

const CopyEnoughNote = "A volume cannot have more."

func CopyOlderTitle(tape string) string { return tape + " is an older copy" }
func CopyOlderNote(whole string) string {
	return "Copies are made only of " + whole + ", which is newer. Copy that one when it is full."
}

// CopyLeftNote is about a tape as in TapeLeft.
func CopyLeftNote(whole, is string, rebuild bool) string {
	note := "Copies are made only of " + whole + ", which is newer and is " + is + "."
	if rebuild {
		note += " Rebuild that one: the job takes files from this tape too."
	}
	return note
}

// CopyKeptNote is about a tape as in TapeKept.
func CopyKeptNote(whole string) string {
	return TapeKeptNote(whole) + " Copies are made only of the newer tape, so this one is still needed."
}

const (
	CopyShowTape = "Show the tape"
	CopyRebuild  = "Rebuild it"
	CopySettings = "Settings of the collection"
)

// From which tape to which one.
const (
	CopyFrom   = "Original"
	CopyTo     = "Copy"
	CopyChange = "Change"
)

func CopyStaysAt(place string) string { return "stays at " + place }

func CopyIsAway(place string) string { return "is at " + place + ", so bring it to the drive first" }

func CopyGoesTo(place string) string { return "goes to " + place }

const (
	CopyGoesWhere = "goes where you choose"
	CopyNewTape   = "new tape"
	CopyNoPlace   = "nobody has said where it goes"
)

func CopyPlaceIsSet(collection, copy, place string) string {
	return "Where it lives comes from the " + collection + " settings: copy " + copy + " at " + place + "."
}

func CopyPlaceIsOpen(collection string) string {
	return "The " + collection + " settings have no place for this copy. Choose it with the button."
}

// The steps.

func CopySteps(direct bool) string {
	if direct {
		return "Steps · two drives"
	}
	return "Steps · one drive"
}

func CopyTakes(time string) string { return time + ", mostly unattended" }

func CopyStepRead(tape, folder string) string { return "Insert " + tape + ", it's read into " + folder }

func CopyStepReadNote(room string) string {
	return "Every file is checked against the catalog while it's read. " + room + "."
}

const CopyStepSwap = "Swap tapes"

func CopyStepSwapNote(tape string) string {
	return tape + " comes out, you insert a blank tape."
}

const CopyStepNotice = "You get a notification."

func CopyStepSwapBegun(from, to string) string {
	return from + " comes out, you insert " + to + "."
}

func CopyStepInsert(tape string) string { return "Insert " + tape + " and a blank tape" }

const CopyStepInsertNote = "Each goes into a drive of its own. Both stay there until the copy is done."

const (
	CopyMinute    = "1 min"
	CopyStepWrite = "Write the copy"
	CopyStepCheck = "Check the copy"
)

func CopyStepWriteNote(to, from string) string {
	return "The blank tape becomes " + to + ". Items and packs are written exactly as on " + from + "."
}

func CopyStepGoOnNote(to, from string) string {
	return "The job goes on with " + to + " where the last one stopped. Items and packs are written exactly as on " + from + "."
}

const CopyStepCheckNote = "Read back and compare every file."

func CopyStepCheckStaged(folder string) string {
	return "Read back and compare every file, then " + folder + " is emptied."
}

func CopyStepLabel(tape string) string { return "Stick on label " + tape }

// The last step has links: these texts stand in front of them.
const CopyLabelFrom = "From your next label print in"

func CopyJoins(day string) string { return "It joins the " + day + " trip in" }

func CopyTakeAlong(place string) string { return "Take it to " + place + " with a trip in" }

// The blank tape. docs/product.md, "Writing and verifying", has the rules.
const CopyBlank = "One blank tape"

func CopyBlankShelf(blank, planned string) string {
	return blank + " on the shelf, and the jobs in the queue need " + planned + "."
}

func CopyBlankShelfWithThis(blank, planned string) string {
	return blank + " on the shelf, and the jobs in the queue need " + planned + ", with this one."
}

// CopyBlankUncounted has how many the jobs in the queue need, or "" for none.
func CopyBlankUncounted(planned string) string {
	text := "Nobody has counted the blank tapes on the shelf."
	if planned != "" {
		text += " The jobs in the queue need " + planned + "."
	}
	return text
}

// For a copy that was begun.
const CopyBlankNone = "No blank tape"

func CopyBlankNoneNote(tape string) string { return "The copy goes on with " + tape + "." }

const CopyBlankBuy = "Buy one more before this copy."

func CopyBlankSafe(tape string) string {
	return tape + " is only read, and nothing on it changes. The copy never goes on a tape from your catalog: one that you insert by mistake stays in the drive until you eject it, and the job goes on waiting for a blank one. A tape with data of another program is only erased if you type ERASE."
}

// The staging folder.
const (
	CopyStaging       = "Staging folder"
	CopyStagingKept   = "The files wait here between the two tapes. The job needs this room only until the copy is checked."
	CopyStagingDirect = "With two drives, the tape is copied directly. Nothing goes through this folder."
	CopyStagingUsed   = "How much of the free space the copy needs" // read out by screen readers
)

func CopyStagingRoom(needed, free string) string { return needed + " of " + free + " free" }

func CopyStagingNeeds(needed, free string) string { return needed + " needed of " + free + " free" }

func CopyStagingShort(missing string) string {
	return "This is " + missing + " too little. The job cannot begin before there is more room."
}

// Why.
const (
	CopyWhy      = "Why copy the tape?"
	CopyWhyChain = "Snapshot collections are different: they keep their second copy as a separate chain written from the NAS."
)

func CopyWhyNote(volume string) string {
	return volume + " is full, so it never changes again. A copy of the tape is exactly what writing the files again would give, and it works even for items no longer on your NAS."
}

// TapeMarkTitle has what the chip of an old tape says, such as "PS5 Vol. 1 · replaced by T012".
func TapeMarkTitle(text string) string { return "Note on the tape: " + text }

const (
	TapeMarkWriting = "It is being written now."
	// After an interruption: while the tape is still in the same drive, and at any other time.
	TapeMarkAgain       = "The last try to write it was interrupted. Eject the tape and insert it again, and tapeshelf writes it."
	TapeMarkInterrupted = "The last try to write it was interrupted. It is written the next time the tape is in a drive that has time for it."
	TapeMarkWaiting     = "It is written into the chip and onto the tape the next time the tape is in a drive that has time for it."
)

// TapeMarkDone has the day on which the note was written.
func TapeMarkDone(day string) string { return "In the chip and on the tape since " + day + "." }

// TapeMarkPartly says which part of the note is missing.
func TapeMarkPartly(day string, chip, file bool) string {
	switch {
	case chip && file:
		return "Neither the chip nor the tape could get it on " + day + ": only a sticker can say it."
	case chip:
		return "On the tape since " + day + ", but the chip could not get it."
	}
	return "In the chip since " + day + ". The tape itself could not get the file, because the drive cannot write to it or the tape is write-protected."
}
