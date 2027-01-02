package copy

// The page for developers at /dev/drive.
const (
	DevDrive        = "Simulated drive"
	DevDriveIntro   = "What a person does with the drive, and what can go wrong. A minute of a real drive takes a second here."
	DevDriveRefresh = "Refresh"

	DevDriveSeen      = "What the application knows"
	DevDriveSeenNote  = "It asks the drive every two seconds, but not while a job uses it. This page does not update itself."
	DevDriveNotFound  = "The application has not found the drive yet."
	DevDriveModel     = "Drive"
	DevDriveRole      = "Role"
	DevDriveTape      = "Tape"
	DevDriveJob       = "Job"
	DevDriveAlerts    = "TapeAlert"
	DevDriveHealth    = "Health"
	DevDriveNone      = "none"
	DevDriveEject     = "Eject"
	DevDriveEjectNote = "Through the application, as the button of the Insert tape screen will do. It is refused while a job uses the drive."
	DevDriveTest      = "Test the drive"
	DevDriveTestNote  = "Adds a job that writes to a blank tape, reads it back and erases the tape. The page Jobs shows it."

	DevDriveRoom      = "At the drive"
	DevDriveRoomNote  = "by hand, so the application must notice it by itself"
	DevDrivePower     = "Power"
	DevDriveOn        = "on"
	DevDriveOff       = "off"
	DevDriveSlot      = "In the slot"
	DevDriveEmpty     = "nothing"
	DevDriveTakeOut   = "Take the ejected tape out"
	DevDriveSwitchOff = "Switch off"
	DevDriveSwitchOn  = "Switch on"
	DevDrivePullOut   = "Pull the tape out by force"
	DevDriveEndLTFS   = "End LTFS"

	DevDriveTapes     = "Tapes"
	DevDriveNoTapes   = "The shelf is empty. Add a tape below."
	DevDriveContent   = "Content"
	DevDriveWhere     = "Where"
	DevDriveShelf     = "on the shelf"
	DevDriveInDrive   = "in the drive"
	DevDriveEjected   = "ejected, still in the slot"
	DevDriveInsert    = "Insert"
	DevDriveProtect   = "Write-protect"
	DevDriveUnprotect = "Allow writing"
	DevDriveProtected = "write-protected"
	DevDriveDamaged   = "damaged"

	DevDriveNew        = "New tape"
	DevDriveKind       = "Kind"
	DevDriveGeneration = "Generation"
	DevDriveAdd        = "Add to the shelf"

	DevDriveDamage     = "Damage a tape"
	DevDriveDamageNote = "stays with the tape, also after a restart"
	DevDriveFault      = "Fault"
	DevDrivePath       = "File on the tape"
	DevDrivePathTip    = "Only for the faults of a file. If it does not exist yet, the next file with this path is damaged."
	DevDriveOffset     = "Byte"
	DevDriveOffsetTip  = "A tape has a millionth of the real capacity, such as 1.5 million with LTO-5."

	DevDriveFaults     = "Faults of the drive"
	DevDriveFaultsNote = "also while a job runs"
	DevDriveTrigger    = "Trigger"

	DevDriveAll         = "Simulated drives"
	DevDriveAnother     = "Connect another drive"
	DevDriveAnotherNote = "tapeshelf finds it within some seconds and asks on Overview what it is for. It stays, also after a restart; switch it off to see what happens without it."
	DevDriveConnect     = "Connect"
)

func DevDriveTab(generation, serial string) string { return generation + " · " + serial }

// DevDriveInAnother is where a tape is that another drive has.
func DevDriveInAnother(serial string) string { return "in the drive " + serial }

// DevDriveGenerationTip has the generation of the drive.
func DevDriveGenerationTip(drive string) string {
	return "This drive is " + drive + ". TAPESHELF_DEV_DRIVE_GENERATION sets that of the first one. A blank LTO-9 tape is calibrated first, which takes 40 seconds here."
}

// The faults.
const (
	DevDriveCut             = "Cut the power during a write"
	DevDriveCutNote         = "after this many more bytes"
	DevDriveCutBefore       = "Cut the power in a sync, before the index is written"
	DevDriveCutBeforeNote   = "in this sync from now on; the sync is lost"
	DevDriveCutAfter        = "Cut the power in a sync, after the index is written"
	DevDriveCutAfterNote    = "in this sync from now on; the data is on the tape, but the job does not know it"
	DevDriveCutNoEnd        = "Cut the power so that the tape loses its end"
	DevDriveCutNoEndNote    = "after this many more bytes of a write; a real drive can leave a tape without an end of data then, which LTFS does not mount any more"
	DevDriveEndHidden       = "This drive cannot say whether the end is there"
	DevDriveEndHiddenNote   = "stays so after a restart; with a real drive like that, tapeshelf goes by what the job has recorded about the power cut, or by what LTFS finds"
	DevDriveEndHide         = "Turn on"
	DevDriveEndShow         = "Turn off"
	DevDriveSlow            = "Write more slowly"
	DevDriveSlowNote        = "takes this many times as long; 1 is normal"
	DevDriveAlert           = "Raise a TapeAlert flag"
	DevDriveAlertNote       = "a request for cleaning stays until a cleaning cartridge has done its work, the others until the next tape is loaded"
	DevDriveReads           = "Correct read errors"
	DevDriveReadsNote       = "this many more; they count for the job that has a tape mounted now"
	DevDriveCleanNow        = "20 · Clean Now"
	DevDriveCleanPeriodic   = "21 · Clean Periodic"
	DevDriveCleaningExpired = "22 · Expired Cleaning Media"
	DevDriveReadFailure     = "5 · Read Failure"
	DevDriveWriteFailure    = "6 · Write Failure"
	DevDriveBadSpot         = "Writing fails from a byte on"
	DevDriveShort           = "The tape ends early, at a byte"
	DevDriveShortFinal      = "The same, and then nothing can be deleted from it"
	DevDriveSmaller         = "It has room for only so many bytes"
	DevDriveNoMount         = "LTFS cannot read it"
	DevDriveNoIndex         = "The volume loses its index"
	DevDriveUnreadable      = "A file cannot be read from a byte on"
	DevDriveCorrupt         = "A file has one wrong byte"
	DevDriveRepair          = "Repair everything"
)

// What a tape is.
const (
	DevDriveBlank         = "Blank"
	DevDriveForeign       = "LTFS volume that tapeshelf did not write"
	DevDriveOther         = "Data of another program"
	DevDriveCleaning      = "Cleaning cartridge"
	DevDriveNotReadable   = "Not readable in this drive"
	DevDriveAnyGeneration = "unknown generation"
)

// The states of a drive, and its counters.
const (
	DevDriveIdle         = "Idle"
	DevDriveBusy         = "Busy"
	DevDriveDirty        = "Needs cleaning"
	DevDriveNewDrive     = "New"
	DevDriveGone         = "Gone"
	DevDriveHour         = "power-on hour"
	DevDriveHours        = "power-on hours"
	DevDriveLoad         = "tape loaded"
	DevDriveLoads        = "tapes loaded"
	DevDriveCleaningOne  = "cleaning"
	DevDriveCleaningMany = "cleanings"
)

// DevDriveLoaded describes the tape that the application sees.
func DevDriveLoaded(content, generation, cartridge string) string {
	return content + " · " + generation + " · " + cartridge
}

func DevDriveHealthOf(hours, loads string) string { return hours + " · " + loads }
func DevDriveCleanings(left string) string        { return left + " left" }
func DevDriveVolume(name string) string           { return "LTFS volume " + name }
func DevDriveTapeRow(generation, size string) string {
	return generation + " · " + size
}
