package copy

import "strings"

// The last step of the setup.
const (
	FirstTapeIntro = "Push it into the drive until it pulls itself in. tapeshelf looks at it before anything is written."
	// The title is DecideTape while a tape with data is in the drive, and FirstTapeYours once there is a
	// job for tape 1.
	FirstTapeIntroUsed = "The tape in the drive has data on it. Nothing on it is changed until you decide."
	FirstTapeYours     = "Your first tape"
	FirstTapeYoursHow  = "This page says what becomes of tape 1."

	FirstTapeSkip  = "Skip, I'll insert it later"
	FirstTapeStart = "Start writing tape 1"
	// FirstTapeNotYet says why the button to start cannot be used.
	FirstTapeNotYet = "You can start when a blank tape is in the drive."
	// FirstTapeNotDecided is in its place while the tape in the drive can be decided about.
	FirstTapeNotDecided = "Decide about the tape in the drive, or insert a blank one."
	// FirstTapeLeave is in place of FirstTapeSkip when the setup has ended already.
	FirstTapeLeave = "Go to Overview"
)

// What is in the drive: a pill, and what the user does about it.
const (
	FirstTapeFound       = "Blank tape found"
	FirstTapeFoundFacts  = "no data, no LTFS · not write-protected"
	FirstTapeNone        = "No tape in the drive"
	FirstTapeMoving      = "Drive is busy"
	FirstTapeMovingHow   = "It loads or ejects a tape, or looks at what is on it. That takes up to a minute."
	FirstTapeDriveGone   = "Drive not connected"
	FirstTapeDriveFind   = "Check its power and its cable. This page goes on by itself when it is back."
	FirstTapeUsed        = "Tape is not blank"
	FirstTapeUsedOther   = "It has data that tapeshelf does not know."
	FirstTapeUsedHow     = "Nothing on it is changed. Take it out and insert a blank one."
	FirstTapeUsedAsk     = "Insert a blank one, or decide about this one."
	FirstTapeUsedKept    = "tapeshelf never erases a tape that the catalog counts on. Take it out and insert a blank one."
	FirstTapeUsedLocked  = "It is write-protected too, so nothing can change it. Take it out and insert a blank one. If this one may be erased, slide the red tab on the cartridge back and insert it again."
	FirstTapeNoChip      = "The chip in the cartridge cannot be read, so tapeshelf cannot tell this tape from others."
	FirstTapeProtected   = "Tape is write-protected"
	FirstTapeProtectedBy = "Take it out, slide the red tab on the cartridge back and insert it again."
	FirstTapeUnreadable  = "Tape cannot be read"
	FirstTapeUnreadHow   = "The drive cannot say what is on it, so it may hold data. Nothing on it is changed. Take it out and insert a blank one."
	FirstTapeWrongKind   = "Wrong kind of tape"
)

func FirstTapeInsertBlank(generation string) string { return "Insert a blank " + generation + " tape." }

// FirstTapeUsedLibrary is about a tape of the library, such as "T007".
func FirstTapeUsedLibrary(tape string) string { return "It is " + tape + " of your library." }
func FirstTapeUsedVolume(name string) string  { return "It has the LTFS volume “" + name + "”." }

// What DecideTape does on this page.
const (
	FirstTapeDecideHow = "That starts the job for tape 1 and ends the setup. The job looks at what is on the tape, shows it here and asks. Nothing is erased unless you type ERASE."
	// FirstTapeOtherFirst is for a second drive that is empty.
	FirstTapeOtherFirst = "A job takes an empty drive first, so it asks for a tape there. Then you can insert this one there."
)

// FirstTapeUsedByJob is about a drive that works.
func FirstTapeUsedByJob(job string) string { return "Job #" + job + " is using the drive." }

// FirstTapeRefusedHow comes after the reason.
const FirstTapeRefusedHow = "Nothing on it is changed."

// Of several drives, the one that this is about.
func FirstTapeInDrive(drive string) string { return "in " + drive }

// What happens to the tape.
const (
	// The number of the tape is after it, and the name of the volume after that.
	FirstTapeBecomes = "It becomes"
	FirstTapeWill    = "A blank tape becomes"
	FirstTapeWhy     = "The first collection in your plan goes first."

	FirstTapeCalibrate  = "Calibrate the new tape"
	FirstTapeFormat     = "Format and name the tape"
	FirstTapeWrite      = "Write the files"
	FirstTapeWriteFull  = "Write the full copy"
	FirstTapeRead       = "Read it back"
	FirstTapeReadHow    = "every file is compared with its sha256"
	FirstTapeFinish     = "Write /_tapeshelf/"
	FirstTapeFinishWhat = "README, manifest and the catalog, so the tape explains itself"
)

// FirstTapeCalibrateHow has a generation and a time, such as "2 h".
func FirstTapeCalibrateHow(generation, longest string) string {
	return "the drive does that by itself, once for each new " + generation + " tape, and it can take up to " + longest
}

func FirstTapeFormatAs(name string) string {
	return "LTFS, and “" + name + "” in the cartridge chip"
}

// FirstTapeTakes has an estimate, such as "about 2 h".
func FirstTapeTakes(about string) string { return "This one takes " + about + " including the check." }

// FirstTapeFrom has the amount and the folders.
func FirstTapeFrom(size, folders string) string { return size + " from " + folders }

// FirstTapeFolders names a few folders, and counts more.
func FirstTapeFolders(paths []string, n string) string {
	switch len(paths) {
	case 0, 1:
		return strings.Join(paths, "")
	case 2, 3:
		last := len(paths) - 1
		return strings.Join(paths[:last], ", ") + " and " + paths[last]
	}
	return n + " folders"
}

// FirstTapeRest is about a collection that does not fit on one tape.
func FirstTapeRest(total string) string {
	return "The collection has " + total + ", so the rest goes on the next tapes."
}

// What is planned cannot be written.
const (
	FirstTapeBlockedTooLarge = "What waits in it is larger than a tape, so it cannot be written. Put another collection first in the plan, or skip this step."
)

// The first tape has begun.
const (
	FirstTapeUnderWay    = "Tape 1 is under way"
	FirstTapeWaits       = "Tape 1 waits for you"
	FirstTapePrepares    = "Tape 1 is being prepared"
	FirstTapePreparesHow = "The job looks at the tape in the drive before it writes. If there is data on it, it asks here."
	FirstTapeUnderWayHow = "You can close this page. Jobs shows how far it is, and asks for a blank tape if it needs one."
	FirstTapeSeeJob      = "See the job"
	FirstTapeBegun       = "You have your first tape"
	FirstTapeBegunHow    = "From now on tapeshelf adds the jobs by itself when enough waits. Overview shows what comes next."
)

// FirstTapeJob is such as "Job #1 writes T001."
func FirstTapeJob(job, tape string) string { return "Job #" + job + " writes " + tape + "." }

// FirstTapeJobWill is about a job that has written nothing yet.
func FirstTapeJobWill(job, tape string) string {
	return "Job #" + job + " is going to write " + tape + "."
}

// Without something to write, or without a drive.
const (
	FirstTapeNothing    = "Nothing is planned for tape 1"
	FirstTapeNoneYet    = "There is no collection yet. Go back and pick your folders first, or do it later on Collections."
	FirstTapeNotScanned = "Your collections are there, but no scan has looked into their folders yet. Scan now, and wait here until it has ended."
	FirstTapeNoFiles    = "Your collections have no files. Choose other folders, or skip this step."
	FirstTapeYourData   = "Your data"
	FirstTapeAllLater   = "You have kept every collection for later. Start one from Overview whenever you like, or change the plan."
	FirstTapeChangePlan = "Change the plan"

	FirstTapeNoDrive    = "No drive that writes tapes"
	FirstTapeNoDriveHow = "Connect a drive or switch it on. It appears here by itself. You can also skip this step: the plan stays, and you start tape 1 later, here or from Overview."
	FirstTapeSeeDrive   = "Check the drive"
)

// FirstTapeNoDriveIn is for another computer that is connected and has no drive. there is
// SetupDriveNoneIn.
func FirstTapeNoDriveIn(there string) string {
	return there + " Switch the drive on there, and check its cable. It appears here by itself. You can also skip this step: the plan stays, and you start tape 1 later, here or from Overview."
}

// The side column.
const (
	FirstTapeLabel      = "Label"
	FirstTapeLabelFrom  = "Comes with the PDF from"
	FirstTapeLabelStick = "(A4 label sheets). Stick it on before the tape goes back in its case."

	FirstTapeElse    = "Inserted something else?"
	FirstTapeElseHow = "A tape with data on it is never overwritten without you typing ERASE. This page leads to the question. A write-protected one is ejected with a note about the red tab. A cleaning cartridge just cleans."

	FirstTapeDone      = "Then setup is done"
	FirstTapeDoneHow   = "Starting tape 1 ends setup and opens Overview, where you can watch it. With a used tape, you decide about it here first. tapeshelf tells you when it's done, also on your phone if you have set that up. Then you put the tape away, and tape 2 goes in whenever you like."
	FirstTapeNoBlank   = "No blank tape at hand?"
	FirstTapeNoBlankIs = "Skip it. Setup ends too, the plan stays, and nothing is written until you start tape 1, here or from Overview."
)
