package copy

// The page for a job that needs a tape. Somebody reads it next to the drive, often on a
// phone, so each sentence says what is there or what to do.
const (
	InsertTape      = "Insert a tape"
	InsertExample   = "An example from a few minutes later: the job before this one is done."
	InsertWhich     = "This page says which tape the job needs, and what to do about the one in the drive."
	InsertNothing   = "There is nothing to insert now"
	InsertNotYet    = "Not yet"
	InsertOwn       = "Insert the tape of this job"
	InsertAnyBlank  = "Insert a blank tape"
	InsertCleaning  = "Insert a cleaning cartridge"
	InsertCleans    = "The drive is cleaning itself"
	InsertInside    = "There is a tape in the drive"
	InsertMoving    = "The drive is moving a tape"
	InsertBackToJob = "Go to this job on the page Jobs"
)

// The title of the page follows what somebody has to do: InsertTape is only right while the drive
// is empty or has a wrong tape in it.
const (
	DecideTape    = "Decide about this tape" // also the button that leads to the page
	CleanTheDrive = "Clean the drive"
	TapeOfJob     = "The tape of this job"
)

// InsertNamed has the number of a tape, and InsertBlank a generation.
func InsertNamed(tape string) string       { return "Insert " + tape }
func InsertBlank(generation string) string { return "Insert a blank " + generation + " tape" }

// Why no tape is needed now.
const (
	InsertJobQueued    = "This job waits for its turn. tapeshelf tells you when it needs a tape."
	InsertJobRuns      = "The job is working with the drive. If it needs another tape, this page says so by itself."
	InsertJobPaused    = "The job is paused. Resume it first."
	InsertJobStopped   = "The job has stopped with a problem."
	InsertJobOver      = "The job is over."
	InsertCleaningNote = "The drive asks for a cleaning. The job goes on by itself after it."
	InsertCleansNote   = "Leave the cartridge in the drive, which ejects it after some minutes. Then the job goes on by itself."
	InsertInsideNote   = "If it is the one that the job needs, the job goes on by itself in a moment. If not, this page says so."
	InsertMovingNote   = "In a moment, this page says whether the job needs another one."
)

func InsertFor(title string) string { return "For “" + title + "”." }

// InsertForCopy is InsertFor for a new tape that becomes copy 2 or 3 of a volume.
func InsertForCopy(volume, copy, place string) string {
	return "For copy " + copy + " of “" + volume + "”" + belongsAt(place)
}

// InsertIsCopy comes after InsertFor. Copies of a volume have the same name, so it tells them
// apart.
func InsertIsCopy(tape, copy, place string) string {
	return " " + tape + " is copy " + copy + belongsAt(place)
}

func belongsAt(place string) string {
	if place == "" {
		return "."
	}
	return ", which belongs at " + place + "."
}

// QuestionChoice has what the job needs: "insert a blank LTO-5 tape".
func QuestionChoice(instead string) string {
	return "The job needs a blank tape. Eject this one and " + instead + ", or erase this one."
}

// QuestionDrive is for a household with several drives.
func QuestionDrive(model, serial string) string {
	return "It is in this drive: " + model + ", serial number " + serial + "."
}

// InsertBecomes comes before the number that a blank tape gets.
const (
	InsertBecomes    = "The tape becomes"
	InsertLabelReady = "Its label is printed already."
	InsertLabelTodo  = "Its label is not printed yet. The tape works without it, and you can print it later."
	InsertPrintLabel = "Print labels"
)

// InsertBlankLeft has the number of blank tapes on the shelf.
func InsertBlankLeft(n string) string { return n + " on the shelf." }

const InsertNoBlank = "No blank tape is left, as far as tapeshelf knows. The job waits until you have one; nothing is lost in the meantime."

// Where the tape is.
const (
	InsertPlaceUnknown = "It should be in its case, which has the same number."
	InsertGone         = "It is marked as lost, damaged or retired, so the job cannot use it. If you have it and it is fine, change that on its page."
	InsertOtherDrive   = "As far as tapeshelf knows, it is in a drive already."
	InsertOpenTape     = "About this tape"
	InsertOpenTrips    = "Places & trips"
)

func InsertAtHome(place, tape string) string {
	return "It is here (" + place + "), in the case marked " + tape + "."
}

// InsertElsewhere has a distance, such as "102 km away", or "".
func InsertElsewhere(place, distance string) string {
	if distance != "" {
		place += ", " + distance
	}
	return "It is not here. It is at " + place + ", so somebody has to bring it first."
}
func InsertDistance(km string) string { return km + " km away" }

func InsertOnTheWay(place string) string {
	if place == "" {
		return "It is not here. It is on the way, and nobody has said yet that it has arrived."
	}
	return "It is not here. It is on the way to " + place + ", and nobody has said yet that it has arrived."
}

const InsertSkipMeanwhile = "Until it is here, you can skip this job, so that others use the drive."

func InsertIntoDrive(model, serial string) string {
	return "Use this drive: " + model + ", serial number " + serial + "."
}

// InsertNamedToo is the title of the second part if a job needs tapes in two drives at once.
func InsertNamedToo(tape string) string { return "Insert " + tape + " too" }

// InsertBothStatus is read out then. title and too are the titles of the parts.
func InsertBothStatus(title, too string) string { return title + ". " + too }

// The buttons, and what each does.
const (
	JobSkip       = "Skip, run the next job"
	JobSnooze     = "Remind me in 1 h"
	DriveEject    = "Eject now"
	DriveKeep     = "Keep it in"
	JobOpenInsert = "Insert the tape"

	InsertSnoozeNote = "Remind me: the job goes on waiting, and the reminder comes in an hour. You can insert the tape at any time."
	InsertAside      = "This job does not keep the drive while it waits, so that no other job has to wait for it. It goes on by itself when you insert its tape while no job is running in the drive. If another tape is in the drive, eject that one first."
	InsertBothAside  = "This job needs both tapes at once, each in its drive. It does not keep the drives while it waits, so that no other job has to wait for it. It goes on by itself when both tapes are inside and no job is running in these drives."
	InsertSkipped    = "You have skipped this job, so others may use the drive. It goes on by itself when you insert its tape while no job is running in the drive."
)

// InsertSkipNote has the title of the next job, or "" if the queue is empty.
func InsertSkipNote(next string) string {
	what := "Skip: no other job is in the queue, so the drive is only free again."
	if next != "" {
		what = "Skip: the drive is free for the next job in the queue, “" + next + "”."
	}
	return what + " This job is not lost. It goes on when you insert its tape later."
}

// A tape that is in the drive and is not the right one.

func WrongNamed(tape, name string) string { return "That's " + tape + ", " + name + "." }
func WrongOther(name string) string       { return "That was “" + name + "”, not the right tape." }

const (
	WrongNotBlank      = "It isn't blank."
	WrongIsBlank       = "That's a blank tape."
	WrongForeign       = "That tape is not in your catalog, and it is not blank."
	WrongProtected     = "This tape is write-protected."
	WrongCatalogNote   = "tapeshelf never writes over a tape from your catalog."
	WrongBlankNote     = "The job needs a tape that has something on it already."
	WrongForeignNote   = "It may hold data that exists nowhere else."
	WrongProtectedNote = "Eject it, slide the red tab on the cartridge back, and insert it again."
	WrongEjected       = "It was ejected."
	WrongRefused       = "tapeshelf cannot write to this tape."
	WrongUntouched     = "Nothing was written."
	WrongStays         = "It stays in the drive until you eject it."
)

// A tape that is in the drive because a job has used it, and not because somebody has made a mistake.

func OtherInside(tape string) string { return tape + " is still in the drive." }
func OtherOut(tape string) string    { return tape + " is out of the drive." }
func OtherNamed(tape, name string) string {
	if tape == "" {
		return "“" + name + "”"
	}
	return tape + ", " + name + ","
}

const OtherNote = "That is all right: this job needs another one."

// OtherNoEnd and OtherNoRepair are around the sentence that says where the tape goes, if it has no end of data.
const (
	OtherNoEnd    = "The power was gone while it was written, so tapeshelf writes nothing to it any more, and this job needs another one."
	OtherNoRepair = "Do not repair it with another program: that can make files on it unreadable."
)

// EraseLabel names what is erased: the name of the tape, and the number that the cartridge has
// from the factory.
func EraseLabel(name, cartridge string) string {
	if cartridge != "" && cartridge != name {
		name += "” with the cartridge number “" + cartridge
	}
	return "To erase the tape “" + name + "”, type ERASE"
}

func EraseButton(name string) string { return "Erase “" + name + "” and use it" }

func WrongPutBack(tape string) string { return "It goes back into the case marked " + tape + "." }

// The question about a tape that is not blank. It is the same on the page of the job, on the page
// Jobs and in the setup.
const (
	QuestionTitle   = "The tape in the drive has data on it"
	QuestionWaits   = "Nothing is written until you decide."
	QuestionStep    = "Waits for your decision. Nothing is written until then."
	EraseFoundName  = "Name of the tape"
	EraseFoundFiles = "What LTFS finds on it"
	EraseFoundTop   = "Folders"
	EraseHint       = "Everything on the tape is gone then, and nobody can bring it back. If you are not sure, eject it and look at it first."
	EraseWord       = "ERASE"
	EraseUnreadable = "nothing that LTFS can read"

	EraseFoundArchive = "Written by tapeshelf as"
	EraseFoundOnly    = "Files that exist nowhere else"
	EraseFoundNotSeen = "Files not seen on the NAS again"

	EraseForeignNote = "It may hold data that exists nowhere else."
	EraseOther       = "tapeshelf has written that tape, but it is not in your catalog."
	EraseOtherNote   = "It belongs to another tapeshelf, or to a catalog that was lost, or it was written after a backup that you have restored. If it is yours, do not erase it: tapeshelf can read it and add its files to the catalog."
	EraseGivenUpNote = "You have given it up, so it can be used again."
	// EraseAgain is for a second question about the same tape, after an answer.
	EraseAgain = "More may be lost with the tape now than the last question said. So nothing was erased, and tapeshelf asks again."
	// EraseNoEnd is about a tape of which a power cut has taken the end.
	EraseNoEnd = "The tape has no end of data after a power cut, so nothing can be added to it, and no program should repair it. To use it here, it has to be erased."
	// EraseNotSeen is about the files of EraseFoundNotSeen.
	EraseNotSeen = "Since the catalog came back from the tapes, no scan has found the folders of these files, so nobody knows whether they still exist on the NAS. If you are not sure, eject the tape, and let a scan look first."
)

// EraseGivenUp has the number of a tape and its condition, such as "destroyed".
func EraseGivenUp(tape, condition string) string {
	return "That's " + tape + ", which is marked as " + condition + "."
}

// EraseArchive has the number of a tape, its collection, and the number of the volume or "".
func EraseArchive(tape, collection, volume string) string {
	if collection != "" {
		tape += ", " + collection
	}
	if volume != "" {
		tape += " Vol. " + volume
	}
	return tape
}

// What happens with each kind of tape.
const (
	KindsTitle = "What happens with each tape you insert"

	KindBlank         = "A blank tape"
	KindBlankNote     = "Formatted and named in the cartridge chip, then writing starts."
	KindBlankWrong    = "Ejected, nothing written. tapeshelf asks for the right one again."
	KindCatalog       = "A tape from your catalog"
	KindCatalogNote   = "Stays in the drive, nothing written. Eject it, and insert the right one."
	KindOther         = "Another tape from your catalog"
	KindProtected     = "Write-protected"
	KindProtectedNote = "Ejected, nothing written. The red tab on the cartridge is set. Slide it back and insert it again."
	KindProtectedOwn  = "Fine if the job only reads it. If it has to write, the tape is ejected: slide the red tab on the cartridge back and insert it again."
	KindForeign       = "Data from another program"
	KindForeignAsk    = "Not in your catalog and not blank. tapeshelf shows what LTFS finds on it and erases it only if you type ERASE."
	KindForeignNote   = "Not in your catalog and not blank: ejected, nothing written."
	KindCleaning      = "A cleaning cartridge"
	KindCleaningNote  = "Cleans the drive. Then tapeshelf asks for the tape again."
	KindNewerNote     = "This drive can't use it. Ejected."
)

func KindRight(tape string) string { return "The right one, " + tape }

const KindRightNote = "tapeshelf recognises it by its chip, and the job goes on by itself."

func KindNewer(generation string) string { return generation + " or newer" }

// The side column.
const (
	InsertNotified    = "The notification you got"
	InsertOthers      = "Another drive waits too"
	InsertNotifiedWho = "tapeshelf"
)

// InsertWrongSends is below the notification. InsertWrongSendsOne quotes what the second one says
// about a tape of the catalog: instead is InsertNotBlank or InsertNot.
const InsertWrongSends = "A wrong tape sends a second one."

func InsertWrongSendsOne(tape, instead string) string {
	return "A wrong tape sends a second one: “That's " + tape + ", " + instead + ". " + WrongPutBack(tape) + "”"
}

const InsertNotBlank = "not blank"

func InsertNot(tape string) string { return "not " + tape }

func InsertBefore(job, title, at, result string) string {
	return "Job #" + job + ", " + title + ", finished on " + at + ", " + result + "."
}

const (
	InsertBeforeVerified = "read back and verified"
	InsertBeforeBadTape  = "and the tape is not healthy"
	InsertBeforeWarned   = "but not without a problem"
	InsertBeforeDone     = "without a problem"
)

// The page Problems.
const (
	Problems         = "Problems"
	ProblemsIntro    = "When something goes wrong, the job stops in a safe place and waits here for you."
	ProblemsExamples = "These are examples of what that looks like."
	ProblemsNone     = "No problem is open"
	ProblemsNoneNote = "If a job has to stop, or a scan finds a folder that it cannot judge, it is here and says what to do."
	ProblemsScanning = "tapeshelf is looking at the folders again"
	ProblemsScanNote = "What the last scan has found about folders is here again when this one is done, if it is still so."

	ProblemsWhySafe   = "Why nothing is lost"
	ProblemsWhyIndex  = "The tape's index is saved every few minutes, so a stopped job loses at most those minutes, unless a power cut takes the end of data from the tape."
	ProblemsWhyVerify = "The catalog counts a file as archived only after it was read back from the tape."
	ProblemsWhyNAS    = "tapeshelf never deletes files from the NAS. “Free to delete” is a suggestion."

	ProblemsNotify     = "Notifications"
	ProblemsNotifyNote = "Choose in the settings how you hear about a problem. Those that are still open are repeated every morning."
	ProblemsNotifyLink = "Notification settings"

	ProblemsLook    = "Look at them"
	ProblemsLookOne = "Look at it"
	ProblemsSee     = "What a problem looks like"
)

func ProblemsOpen(n string) string { return n + " waiting for you." }
func ProblemsMore(n string) string {
	return "The last scan has " + n + " more of these. They are here when you have dealt with the others."
}

// The titles.
const (
	ProblemPowerCut      = "Stopped by a power cut"
	ProblemSource        = "A folder can't be reached"
	ProblemEmpty         = "A folder is empty, and not everything from it is on tape"
	ProblemMissing       = "A folder is gone, and not everything from it is on tape"
	ProblemFolder        = "A folder could not be scanned"
	ProblemFolderChanged = "A folder has changed during the scan"
	ProblemDirty         = "The drive asks for cleaning"
)

// ProblemWriteError has the number of the tape, or "" if it got none.
func ProblemWriteError(tape string) string {
	if tape == "" {
		tape = "a blank tape"
	}
	return "Write error on " + tape
}
func ProblemVerifyFailed(tape string) string   { return tape + " does not keep what is written to it" }
func ProblemTapeUnreadable(tape string) string { return "LTFS can't read " + tape }
func ProblemTapeTooSmall(tape string) string   { return "Nothing that waits fits on " + tape }
func ProblemTapeCheck(tape string) string      { return tape + " failed its check" }

// ProblemDriveGone has how often a job was interrupted, and how often of these only LTFS had ended.
func ProblemDriveGone(times, ended int) string {
	switch {
	case ended == 0:
		return "The drive was gone several times"
	case ended == times:
		return "LTFS ended several times"
	}
	return "The drive was gone, and LTFS ended"
}

func ProblemCommand(collection string) string {
	return "The command before the snapshot of " + collection + " has failed"
}

// What each is about: "PS5 → T008", "scan, 21:05 · Retro Games".
// The tape can be "".
func ProblemGoesTo(from, tape string) string {
	if tape == "" {
		return from
	}
	return from + " → " + tape
}
func ProblemScan(at string) string { return "scan, " + at }

const ProblemCheck = "check"

// What has happened, and what is safe.

func ProblemPowerCutText(at, safe, tape string) string {
	return "Writing stopped on " + at + ". If the drive kept its power, everything up to the last saved index, on " + safe + ", is safe on the tape. When you insert " + tape +
		", tapeshelf checks the end of the tape and writes what's missing."
}

// What tapeshelf does about a folder that cannot be reached. The sentence before says which.
func ProblemLeftOf(left, total string) string { return left + " of " + total + " are left." }
func ProblemSourceRetry(every, limit string) string {
	return "tapeshelf tries again every " + every + " for " + limit + "."
}
func ProblemSourceGivenUp(limit string) string {
	return "tapeshelf has tried again for " + limit + " and has stopped the job, so the drive is free for others."
}

const ProblemSourceTrying = "tapeshelf is trying again now."

// ProblemTapeCheckText says where files are that exist somewhere else. copyPlace is the place
// of the other tapes, or "" if they are at several ones.
func ProblemTapeCheckText(unreadable, files string, onNAS, onTapes bool, copyPlace string) string {
	text := unreadable + " of " + files + " can't be read. Every one of them still exists on "
	if onNAS {
		text += "the NAS"
	}
	if onNAS && onTapes {
		text += " or on "
	}
	if onTapes {
		text += "another copy"
	}
	if onTapes && copyPlace != "" {
		text += " at " + copyPlace
	}
	return text + "."
}

// ProblemTapeCheckThen is before numbers that nobody has looked up again since the check.
const ProblemTapeCheckThen = "The last check has found this, and the NAS or the other tapes may have changed since."

// ProblemTapeCheckLost is about files of which all or some exist nowhere else.
func ProblemTapeCheckLost(unreadable, files, lost string, all bool) string {
	text := unreadable + " of " + files + " can't be read. "
	if all {
		return text + "tapeshelf knows no other place with them."
	}
	if lost == "1" {
		return text + "1 of them exists nowhere else, and the others do."
	}
	return text + lost + " of them exist nowhere else, and the others do."
}

const (
	ProblemShowUnreadable = "Show the files"
	// ProblemTapeDescription is about the folder _tapeshelf on the tape.
	ProblemTapeDescription = "The description that the tape has of itself can't be read completely. tapeshelf doesn't need it, but you would to read the tape without tapeshelf."
)

// The question about a folder without files. The owner empties folders on purpose, so it
// does not sound like an accident.

func ProblemEmptyText(path, onTape, missing string) string {
	return problemSplit(path+" has no files any more.", onTape, missing) + " If you have emptied it on purpose, say so, and tapeshelf does not ask again. " +
		"A share that has lost its disk looks the same, so nothing counts as deleted until then."
}
func ProblemMissingText(path, onTape, missing string) string {
	return problemSplit("There is no folder "+path+" any more.", onTape, missing) + " If you have deleted it on purpose, say so, and tapeshelf does not ask again. " +
		"If it only has another name now, add that folder to the collection. Nothing counts as deleted until then."
}

// problemSplit has "371,540 files" and "41,589 files, 630 GB". onTape may be empty.
func problemSplit(begin, onTape, missing string) string {
	if onTape == "" {
		return begin + " Nothing from it is on tape yet: " + missing + "."
	}
	return begin + " Safe on tape: " + onTape + ". Not on tape: " + missing + "."
}

func ProblemAmount(files, bytes string) string { return files + ", " + bytes }

// What to do with a drive that asks for cleaning.
const (
	ProblemDirtyText = "When no job is using the drive, eject the tape and insert an LTO Universal cleaning cartridge. " +
		"The drive cleans itself in a few minutes and ejects the cartridge, and then this is over. " +
		"If jobs wait in the queue, “Clean the drive first” goes before them: it ejects the tape and asks for the cartridge."
	ProblemDirtyExpired = "The last cleaning cartridge was used up and has not cleaned the drive. Take another one."
)

const ProblemFilesStay = "The files that tapeshelf knows in this folder stay in the catalog as they are."

// ProblemNotFound is about a folder after the catalog came back from the tapes.
const ProblemNotFound = "Files of the recovered catalog are not on the NAS"

// ProblemNotFoundAsk is the question before they count as deleted.
func ProblemNotFoundAsk(path, files, missing string) string {
	return "Did you delete " + files + " in " + path + "? tapeshelf looks at the folder once more and then counts them as deleted. " +
		"If you want to restore them, or if the NAS is not complete yet, cancel this. On no tape: " + missing + ". Nothing is deleted from the NAS or from a tape by this."
}

// ProblemDeletedAsk is the question before files count as deleted.
func ProblemDeletedAsk(path, files, missing string) string {
	return "Did you delete everything in " + path + "? tapeshelf looks at the folder once more and then counts " + files +
		" as deleted. On no tape: " + missing + ". That cannot be restored. Nothing is deleted from the NAS or from a tape by this."
}

// The buttons.
const (
	ProblemResume        = "Continue"
	ProblemTryNow        = "Try now"
	ProblemFinishWithout = "Finish without them, add them later"
	ProblemNoSnapshot    = "Finish without a snapshot"
	ProblemRunAgain      = "Run it again"
	ProblemCommandLog    = "Show its output"
	ProblemLater         = "Later"
	ProblemLookAgain     = "Look again"
	ProblemShowFiles     = "Show the files"
	ProblemDeleted       = "I deleted them"
	ProblemTryAgain      = "Try again"
	ProblemBlankTape     = "Insert a blank tape"
	ProblemClean         = "Clean the drive first"
	ProblemRebuild       = "Rebuild the tape"
	ProblemCheckAgain    = "Check again"
)

func ProblemWithoutTape(tape string) string { return "Go on without " + tape }
func ProblemContinue(tape string) string    { return "Continue · insert " + tape }
