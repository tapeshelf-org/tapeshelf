package copy

import "strings"

// The last step of the setup.
const (
	FirstTapeIntro = "Push it into the drive until it pulls itself in. tapeshelf looks at it before anything is written."

	FirstTapeSkip  = "Skip, I'll insert it later"
	FirstTapeStart = "Start writing tape 1"
	// FirstTapeNotYet says why the button to start cannot be used.
	FirstTapeNotYet = "You can start when a blank tape is in the drive."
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

// FirstTapeUsedByJob is about a drive that works.
func FirstTapeUsedByJob(job string) string { return "Job #" + job + " is using the drive." }
func FirstTapeWrongKindIs(tape, drive string) string {
	return "It is an " + tape + " tape, and this drive writes " + drive + ". Nothing on it is changed."
}

// Of several drives, the one that this is about.
func FirstTapeInDrive(drive string) string { return "in " + drive }

// What happens to the tape.
const (
	// The number of the tape is after it, and the name of the volume after that.
	FirstTapeBecomes = "It becomes"
	FirstTapeWill    = "A blank tape becomes"
	FirstTapeWhy     = "The first collection in your plan goes first."

	FirstTapeFormat     = "Format and name the tape"
	FirstTapeWrite      = "Write the files"
	FirstTapeWriteFull  = "Write the full copy"
	FirstTapeRead       = "Read it back"
	FirstTapeReadHow    = "every file is compared with its sha256"
	FirstTapeFinish     = "Write /_tapeshelf/"
	FirstTapeFinishWhat = "README, manifest and the catalog, so the tape explains itself"
)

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

// Without something to write, or without a drive.
const (
	FirstTapeNothing    = "Nothing is planned for tape 1"
	FirstTapeNoneYet    = "There is no collection yet. Go back and pick your folders first, or do it later on Collections."
	FirstTapeAllLater   = "You have kept every collection for later. Start one from Overview whenever you like, or change the plan."
	FirstTapeChangePlan = "Change the plan"

	FirstTapeNoDrive    = "No drive that writes tapes"
	FirstTapeNoDriveHow = "Connect a drive or switch it on. It appears here by itself. You can also skip this step: the plan stays, and a blank tape starts it later."
	FirstTapeSeeDrive   = "Check the drive"
)

// The side column.
const (
	FirstTapeLabel      = "Label"
	FirstTapeLabelFrom  = "Comes with the PDF from"
	FirstTapeLabelStick = "(A4 label sheets). Stick it on before the tape goes back in its case."

	FirstTapeElse    = "Inserted something else?"
	FirstTapeElseHow = "A tape with data on it is never overwritten without you typing ERASE. A write-protected one is ejected with a note about the red tab. A cleaning cartridge just cleans."

	FirstTapeDone      = "Then setup is done"
	FirstTapeDoneHow   = "Starting tape 1 ends setup and opens Overview, where you can watch it. tapeshelf tells you when it's done, also on your phone if you have set that up. Then you put the tape away, and tape 2 goes in whenever you like."
	FirstTapeNoBlank   = "No blank tape at hand?"
	FirstTapeNoBlankIs = "Skip it. Setup ends too, the plan stays, and Overview asks for a blank tape to start."
)
