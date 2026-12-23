package copy

// The first step of the setup. The names of the TapeAlert flags are in settings.go.

// What is found, below the title.
const (
	SetupDriveSearching = "tapeshelf has not found a tape drive yet. You can go on without one and connect it later."
	SetupDriveRefused   = "tapeshelf found no drive that it can use. You can go on without one and connect it later."
	SetupDriveNext      = "Next: storage"
	SetupDriveOne       = "tapeshelf found one drive. Nothing below writes to it until you say so."
)

// SetupDriveThere is in place of SetupDriveSearching when other computers are connected, and no drive
// of theirs can be used.
func SetupDriveThere(computers string, several bool) string {
	return computers + are(several) + " connected, but tapeshelf can use no drive there yet. You can go on without one and connect it later."
}

// SetupDriveNoneThere is the title of the help then, and SetupDriveNoneIn what the later steps say.
func SetupDriveNoneThere(computers string, several bool) string {
	if several {
		return computers + " are connected, but have no tape drive yet"
	}
	return computers + " is connected, but has no tape drive yet"
}
func SetupDriveNoneIn(computers string, several bool) string {
	return SetupDriveNoneThere(computers, several) + "."
}

func are(several bool) string {
	if several {
		return " are"
	}
	return " is"
}

// The row of another computer, next to SetupDriveLTFS.
func SetupComputerOn(name string) string         { return name + " is connected" }
func SetupComputerConnecting(name string) string { return name + " is connecting" }
func SetupComputerAway(name string) string       { return name + " is not connected" }
func SetupComputerOff(name string) string        { return name + " is switched off" }

const (
	SetupComputerSettings = "More in Settings › Drives"
	SetupComputerNoLTFS   = "LTFS is not installed there, and no real drive can be used without it. The container image of tapeshelf has it."
)

// SetupComputerDrives names the drives of a computer.
func SetupComputerDrives(names []string) string {
	if len(names) == 1 {
		return "Its tape drive is " + names[0] + "."
	}
	return "Its tape drives are " + ElsewhereJoin(names) + "."
}

// SetupDriveGoneWith is a drive whose computer is not connected.
func SetupDriveGoneWith(computer string) string {
	return "The drive is in " + computer + ", which is not connected. It comes back by itself when that computer is on and connects."
}

// SetupDriveLTFSOn is for a tapeshelf without LTFS and a computer with a drive that has it.
func SetupDriveLTFSOn(computer string) string { return SetupDriveLTFS + " on " + computer }

const SetupDriveLTFSOnly = "The computer that runs tapeshelf has none, and needs it only for a tape drive of its own."

func SetupDriveSeveral(n string) string {
	return "tapeshelf found " + n + " drives. Nothing below writes to them until you say so."
}

// Without a drive.
const (
	SetupDriveChecks  = "What tapeshelf has found" // read out by screen readers
	SetupDriveNone    = "No tape drive found"
	SetupDriveNoneNow = "With TAPESHELF_DRIVE_DEVICE: auto in compose.yml, it appears here by itself, within a few seconds after tapeshelf can see it. If it does not:"
	SetupDriveNotSet  = "TAPESHELF_DRIVE_DEVICE is not set, so tapeshelf does not look for a drive. To let it look:"
	SetupDrivePower   = "Switch the drive on and check its cable, best before the computer starts."
	// SetupDriveHost is followed by three commands or paths; see drive.templ.
	SetupDriveHost    = "Look on the host whether there are devices such as"
	SetupDriveModule  = "If not, load the kernel module with"
	SetupDriveCompose = "Pass the tape devices into the container, and let tapeshelf look for drives. compose.yml needs these lines:"
	SetupDriveRestart = "After a change of compose.yml, start the container again with"

	// The two ways to a drive.
	SetupDriveWhere     = "“This computer” is the one that runs tapeshelf. Where is the drive?"
	SetupDriveHere      = "The drive is in this computer"
	SetupDriveElsewhere = "The drive is in another computer"
	// SetupDriveReturn is above the steps of Settings › Drives.
	SetupDriveReturn = "The compose.yml of tapeshelf needs nothing for it, and the setup does not have to be finished first. Make the token now and come back here: the other computer appears on this page by itself when it connects."

	// Another computer is connected, and has no drive. SetupDriveThereLoad has two commands after it.
	SetupDriveThereDo   = "What to do at that computer:"
	SetupDriveThereHost = "Look there whether there are devices such as"
	SetupDriveThereLoad = "If not, load the kernel module and restart the drive agent, in the folder with compose.agent.yml:"
	SetupDriveThereUp   = "sudo modprobe sg\ndocker compose -f compose.agent.yml restart"
	SetupDriveThereWait = "The drive then appears here by itself, within a few seconds. The compose.yml of tapeshelf needs nothing for it."
	SetupDriveHereToo   = "The drive is in this computer after all"

	SetupDriveHostPath   = "/dev/sg0"
	SetupDriveHostLoad   = "modprobe sg"
	SetupDriveHostUp     = "docker compose up -d"
	SetupDriveNeeds      = "What you need"
	SetupDriveNeedsDrive = "A drive of the generation LTO-5 or newer, from HP, HPE, IBM or Quantum, on SAS or Fibre Channel. Older ones cannot use LTFS, in which tapeshelf keeps everything. LTO-10 drives have to be from IBM."
	SetupDriveNeedsTapes = "Tapes of the same generation as the drive. tapeshelf says which ones when it has found the drive."
	SetupDriveWithout    = "Without a drive, you can set up everything except the first tape. Nobody can say then how many tapes you need."
)

// A drive.
const (
	SetupDriveOn       = "On"
	SetupDriveSerial   = "serial number"
	SetupDriveFirmware = "firmware"

	SetupDriveGone     = "The drive was here before, but it is not connected now. Check its power and its cable."
	SetupDriveNew      = "The drive is new, so it gets no jobs until you decide what it is for."
	SetupDriveSecond   = "Another drive gets the jobs. This one gets none."
	SetupDriveChoose   = "No drive gets jobs yet. You choose which one does."
	SetupDriveReadOnly = "The drive is set to only read, so tapeshelf writes no tape with it. Change that, or connect another drive."
	SetupDriveRoles    = "Settings for drives"

	SetupDriveHealthy   = "Drive looks healthy"
	SetupDriveUsed      = "Used drives often have many more."
	SetupDriveNoWarning = "The drive itself reports no problem."
	SetupDriveUnknown   = "No numbers from the drive yet"
	SetupDriveAsks      = "tapeshelf asks it every few seconds, but not while a job uses it. Some drives never say anything about their health."
	SetupDriveNoHealth  = "The drive does not say whether it is healthy"
	SetupDriveTestTells = "Test it with a blank tape to find out how it works."
	SetupDriveDirty     = "The drive asks for cleaning"
	SetupDriveClean     = "Insert a cleaning cartridge (LTO Universal). The drive cleans itself and ejects it."
	SetupDriveCleans    = "The drive is being cleaned"
	SetupDriveWait      = "It ejects the cleaning cartridge when it is done."
	SetupDriveProblem   = "The drive reports a problem"
	SetupDriveReports   = "It says:"
	SetupDriveTestFirst = "Test it with a blank tape before you trust it with your data."

	SetupDriveLTFS       = "LTFS is installed"
	SetupDriveLTFSOpen   = "Tapes are formatted so any computer with LTFS and a drive that takes them can open them like a USB disk, without tapeshelf."
	SetupDriveNoLTFS     = "LTFS is not installed"
	SetupDriveNoLTFSNote = "No real drive can be used without it. The container image of tapeshelf has it; other installations need the program ltfs."

	SetupDriveCleaning     = "Keep a cleaning tape nearby"
	SetupDriveCleaningNote = "The drive tells you when it needs cleaning. Don't clean it more often than that: it wears the head."

	SetupRecovery         = "Your catalog can come back from your tapes"
	SetupRecoveryNote     = "tapeshelf has found a tape from a library that you had before. Rebuild the catalog from it in place of this setup. If you want to begin a new library instead, say so on that page."
	SetupRecoveryLink     = "Rebuild catalog"
	SetupDriveRebuild     = "Already have tapes from tapeshelf?"
	SetupDriveRebuildNote = "If you lost the catalog, rebuild it from the tapes instead of starting over. Each tape carries a copy."
	SetupDriveRebuildLink = "Rebuild catalog →"
)

func SetupDriveLTFSVersion(version string) string { return "ltfs " + version + "." }

// SetupDriveNotAt is for an installation that looks at one device only.
func SetupDriveNotAt(device string) string {
	return "TAPESHELF_DRIVE_DEVICE is " + device + ", and tapeshelf finds no tape drive there. If it is connected and switched on, it may have another name now:"
}

// SetupDriveName is "HP Ultrium 3000 · LTO-5".
func SetupDriveName(model, generation string) string { return model + " · " + generation }

// SetupDriveAbout begins a text about one of several drives.
func SetupDriveAbout(model, text string) string { return model + ": " + text }

// SetupDriveHours has a number with its unit, such as "1,284 hours".
func SetupDriveHours(hours string) string { return "Switched on for " + hours + " in its life." }

// What a drive can do.
const (
	SetupDriveCan       = "What this drive can do"
	SetupDriveWrites    = "Writes"
	SetupDriveReads     = "Reads"
	SetupDriveSpeed     = "Speed"
	SetupDriveNoTapes   = "no tapes for tapeshelf"
	SetupDriveKeepTapes = "Store tapes standing up, in their cases, somewhere cool and dry."
)

// SetupDriveCanOf is the title if there are drives of several generations.
func SetupDriveCanOf(generation string) string { return "What an " + generation + " drive can do" }

func SetupDriveTapesEach(generation, capacity string) string {
	return generation + " tapes · " + capacity + " each"
}

// SetupDriveUpTo has an estimate for a tape of the generation of the drive.
func SetupDriveUpTo(rate, about string) string {
	return "up to " + rate + " · " + about + " per full tape"
}

// SetupDriveNeedsSpeed has the lowest speed at which the drive writes a tape without
// stopping, and what a network of one gigabit gives at best.
func SetupDriveNeedsSpeed(generation, slowest, network string, enough bool) string {
	text := "An " + generation + " tape runs without stops when data comes at " + slowest + " or more. "
	if enough {
		return text + "A network of one gigabit gives up to " + network + ", which is enough."
	}
	return text + "A network of one gigabit gives only " + network + ", so files from there go through a buffer in the staging folder."
}

// SetupDriveBuy has the capacity of a tape, and the one that its maker promises.
func SetupDriveBuy(generation, capacity, promised string) string {
	return "Buy " + generation + " tapes labelled " + capacity + ". The “" + promised + "” on the box assumes compression; files that are already compressed don't shrink."
}

// The test.
const (
	SetupTest     = "Optional: test write"
	SetupTestDone = "Test write"
	SetupTestHow  = "tapeshelf writes 2 GB to a blank tape, reads it back, then erases it. About 5 minutes."
	// SetupTestOnly is what keeps the tapes of the user safe.
	SetupTestOnly = "It takes only a tape that is certainly blank. It changes any other one only if you type ERASE for it."

	SetupTestInsert = "Insert a blank tape now, or when the test asks for it."
	SetupTestBlank  = "The test would use the blank tape that is in the drive now."
	SetupTestWrong  = "The tape that is in the drive now is not certainly blank, so the test would change nothing on it: it ejects the tape, or asks whether it may be erased."

	SetupTestRun    = "Run test"
	SetupTestAgain  = "Run again"
	SetupTestCancel = "Cancel test"
	SetupTestSee    = "See it in Jobs"

	SetupTestGone     = "The drive is not connected, so it cannot be tested."
	SetupTestNew      = "Decide first what the drive is for, then test it."
	SetupTestReadOnly = "The drive only reads, and the test writes to a tape."

	SetupTestQueued    = "Waits for its turn"
	SetupTestNext      = "The test begins as soon as the drive is free."
	SetupTestPassed    = "Passed"
	SetupTestFailed    = "Failed"
	SetupTestCancelled = "Cancelled"
	SetupTestWrite     = "Write 2 GB"
	SetupTestRead      = "Read it back and compare"
	SetupTestErase     = "Erase the tape"
	SetupTestLeftovers = "If the tape has test data now, no test and no job takes it as a blank one. To use it again, insert it when a job asks for a blank tape, and type ERASE."
	SetupTestNotRun    = "The test was cancelled."
	SetupTestBroken    = "The test ended with an error. The page Jobs has the details."
	SetupTestSame      = "What was read back is what was written. The tape is blank again."
)

// SetupTestSeeJob is for a test that needs something and does not say what.
func SetupTestSeeJob(job string) string {
	return "Job #" + job + " needs something. The page Jobs says what."
}

func SetupTestJob(job string) string { return "Job #" + job + " is using the drive." }

// SetupTestCancelAsk warns about the tape.
const SetupTestCancelAsk = "Cancel the test? The tape keeps the test data then, so it is not blank any more."

// SetupTestRates has two speeds. One that was not measured is "".
func SetupTestRates(write, read string) string {
	if write == "" || read == "" {
		return ""
	}
	return "Wrote at " + write + ", read at " + read + "."
}

func SetupTestAt(when string) string { return "Tested " + when + "." }

// SetupTestBar names the bar for screen readers.
func SetupTestBar(step string) string { return step + ", progress" }

// SetupTestStatus is read out by screen readers when a state changes.
func SetupTestStatus(drive, state string) string { return "Test of " + drive + ": " + state + "." }
