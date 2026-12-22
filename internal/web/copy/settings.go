package copy

// The pages of the settings, which are tabs.
const (
	SettingsDrives  = "Drives"
	SettingsNotify  = "Notifications"
	SettingsAccess  = "Access & API"
	SettingsCatalog = "Catalog & previews"
)

// SettingsTitle is the title of the browser tab.
func SettingsTitle(page string) string { return page + " · " + Settings }

// What all pages of the settings have.
const (
	// A value from the environment. The name of its variable is between the last two.
	SettingsLocked     = "🔒 set in compose.yml"
	SettingsLockedFrom = "from"
	SettingsLockedHow  = ". Remove it from compose.yml to change it here."

	SettingsSave     = "Save"
	SettingsReadOnly = "You may look at the settings, but not change them."
	SettingsNoForm   = "tapeshelf does not know this form. Reload the page and try again."

	// A text to copy. A browser allows it only over HTTPS or on the same computer;
	// otherwise the text is selected.
	SettingsCopy     = "Copy"
	SettingsCopied   = "Copied."
	SettingsSelected = "Selected. Press Ctrl+C or ⌘C to copy it."
)

func SettingsSaved(at string) string { return "Saved " + at + "." }

// SettingsFieldError is an error that begins with the name of its field.
func SettingsFieldError(label, reason string) string { return label + " " + reason }

// SettingsFieldName is a field in the middle of an error about another one.
func SettingsFieldName(label string) string { return "“" + label + "”" }

// Drives.
const (
	SettingsDrivesNone    = "No drive is connected"
	SettingsDrivesHow     = "Connect a drive, or switch it on. It appears here within a few seconds. If it does not, tapeshelf may not see the tape devices: the box below has what compose.yml needs, and the log says what is in the way."
	SettingsDrivesNotSet  = "TAPESHELF_DRIVE_DEVICE is not set, so tapeshelf does not look for a drive. The box below has the lines that compose.yml needs. Then start the container again."
	SettingsDrivesChoose  = "none of them gets jobs until you choose one"
	SettingsDrivesUnused  = "it gets no jobs until you choose it"
	SettingsDrivesStaging = "tape copies go through the staging folder"
	SettingsDrivesDirect  = "tape copies go straight from one to the other, no staging folder needed"
	SettingsDrivesNewOne  = "a new drive waits for your decision"
	SettingsDriveBuy      = "What if I buy another drive…"

	SettingsDriveSerial   = "Serial"
	SettingsDriveRefused  = "Cannot be used"
	SettingsDriveDevice   = "Device"
	SettingsDriveFirmware = "Firmware"
	SettingsDriveHours    = "Power-on hours"
	SettingsDriveLoads    = "Tape loads"
	SettingsDriveCleaned  = "Last cleaning"
	SettingsDriveAlerts   = "TapeAlert"
	SettingsDriveWrote    = "Tapes it wrote"
	SettingsDriveErrors   = "Read errors, 90 days"
	SettingsDriveSpeed    = "Max speed"

	SettingsDriveNever    = "never seen"
	SettingsDriveNoAlert  = "none"
	SettingsDriveNoDevice = "–"
	SettingsDriveUnknown  = "unknown" // the drive has not said it

	SettingsDriveNotCounted = "not counted yet"
	SettingsDriveNotRead    = "nothing read"
	SettingsDriveNoCount    = "corrected: unknown"

	SettingsDriveRole       = "Role"
	SettingsDriveRoleAll    = "Write everything"
	SettingsDriveRoleNew    = "Write new volumes"
	SettingsDriveRoleFinish = "Finish open volumes, copy and read"
	SettingsDriveRoleRead   = "Read only"

	SettingsDriveClean      = "The drive asks for cleaning. Insert an "
	SettingsDriveCartridge  = "LTO Universal cleaning cartridge"
	SettingsDriveCleanAfter = "; tapeshelf notes the date."
	SettingsDriveExpired    = "The cleaning cartridge is used up. Clean the drive with another one."

	SettingsDriveGone    = "This drive is not connected, so the numbers are the last known ones. Check its power and its cable. It goes on by itself when it is back. If it is broken, connect another one and choose it here."
	SettingsDriveGoneOld = "This drive is not connected, so the numbers are the last known ones. Nothing waits for it: it gets no jobs any more."

	SettingsDriveIsNew   = "This drive is new. It gets no jobs until you decide what it is for."
	SettingsDriveChanges = "See what changes"
	SettingsDriveUse     = "Use this drive"
	SettingsDriveKeep    = "Keep both drives"
	SettingsDriveKeepAll = "Keep all drives"

	SettingsDriveInstead   = "Use this drive instead"
	SettingsDriveNoneYet   = "No drive gets jobs yet. You choose which one does."
	SettingsDriveCountsNew = "It cannot write the blank tapes that you have counted for the old drive, so count the ones for this drive again."

	SettingsDriveTapeUnread = "This drive cannot read the tape that is in it. tapeshelf changes nothing on such a tape."

	SettingsDriveChecking   = "Checking tapes"
	SettingsDriveCheck      = "Compatibility check"
	SettingsDriveCheckOnce  = "Each tape is checked once, so a drive with slightly different heads is caught now, not on the day you restore."
	SettingsDriveCheckDone  = "This drive can read all of them."
	SettingsDriveCheckStart = "Check the old tapes"

	SettingsDriveStale = "Somebody has changed this drive in the meantime, so nothing was saved. The page shows its role as it is now."

	SettingsDriveQueueNone = "No job in the queue is for this drive."

	// The roles.
	SettingsRoles      = "What each role means"
	SettingsRolesFrom  = "A new role counts from the next job on. A job that has begun to write ends in its drive. One that waits for its first tape goes to a drive whose role allows it, like the jobs in the queue."
	SettingsRolesNoNew = "No drive begins new volumes. What does not fit on the open tapes waits until a drive has the role “Write everything” or “Write new volumes”."
)

// SettingsRoleMeans has the role as the API names it.
func SettingsRoleMeans(role string) string {
	switch role {
	case "all":
		return "Does everything: begins new volumes, adds to open ones, makes copies and reads."
	case "new_volumes":
		return "Begins new volumes, makes copies and reads. It adds to an open volume only if no other drive does that and can write its tape."
	case "finish_volumes":
		return "Adds to open volumes, reads, and makes copies before the other drives do. It begins no new volume."
	case "read_only":
		return "Restores and checks. Nothing is written in this drive."
	}
	return ""
}

// SettingsRolesStuck has open tapes, such as "T008".
func SettingsRolesStuck(tapes string, several bool) string {
	it := "it"
	if several {
		it = "them"
	}
	return "Nothing is added to " + tapes + " any more, because no drive that can write to " + it + " has a role for that. Give one the role “Write everything” or “Finish open volumes, copy and read”."
}

// SettingsRolesNobody has jobs such as "#58 and #59".
func SettingsRolesNobody(jobs string, one bool) string {
	if one {
		return "Job " + jobs + " in the queue waits, because no drive that could run it has a role for it."
	}
	return "Jobs " + jobs + " in the queue wait, because no drive that could run them has a role for them."
}

// SettingsDriveQueue has the jobs that may run in a drive next.
func SettingsDriveQueue(jobs string, one bool) string {
	if one {
		return "In the queue for this drive: job " + jobs + "."
	}
	return "In the queue for this drive: jobs " + jobs + "."
}

func SettingsDrivesSomeUsed(n string, one bool) string {
	if one {
		return "only one of them gets jobs"
	}
	return "only " + n + " of them get jobs"
}

// SettingsDriveToCheck has the tapes that a drive has neither written nor read.
func SettingsDriveToCheck(tapes string) string {
	return "Another drive wrote " + tapes + ". This one has not read them yet. A check reads the index and some files of each tape, so you know now whether it can."
}

// These say what each drive does if all of them work. They have the other drives.

func SettingsDriveKeepNew(others string, several bool) string {
	if several {
		return "Keep them all: this drive begins the new volumes. The " + others + " finish the open ones, make copies and read."
	}
	return "Keep both: this drive begins the new volumes. The " + others + " finishes the open ones, makes copies and reads."
}
func SettingsDriveKeepOld(others string, several bool) string {
	begins := " begins"
	if several {
		begins = " begin"
	}
	return "Keep both: the " + others + begins + " the new volumes. This drive finishes open ones, makes copies and reads."
}
func SettingsDriveKeepSame(others string) string {
	return "Keep both: this drive gets all kinds of jobs, next to the " + others + "."
}

// SettingsDriveSecond is about a drive that gets no jobs, and names the one that gets them.
func SettingsDriveSecond(other string) string {
	return "This drive gets no jobs. They go to the " + other + "."
}

// SettingsDriveMoves says what becomes of the other ones.
func SettingsDriveMoves(others string, several bool) string {
	s := "Use this one instead: it gets all jobs, also those that have begun or wait for the " + others + "."
	if several {
		return s + " Those get none any more until you choose them again."
	}
	return s + " That one gets none any more, also if it comes back, until you choose it again."
}

// These have the numbers of tapes, such as "T001 and T002", or "12 tapes".
func SettingsDriveWritesAll(n string) string  { return "It can read and write all your " + n + "." }
func SettingsDriveWrites(tapes string) string { return "It can read and write " + tapes + "." }
func SettingsDriveOnlyReads(tapes string, several bool) string {
	if several {
		return "It can read " + tapes + ", but cannot write to them."
	}
	return "It can read " + tapes + ", but cannot write to it."
}
func SettingsDriveCloses(tapes, generation string) string {
	return "No more files go on " + tapes + ", which will be closed for good. What waits goes on new " + generation + " tapes."
}
func SettingsDriveCannotRead(tapes string) string {
	return "It cannot read " + tapes + ". Only another drive can read the files there, so keep one that does for as long as you need them."
}

// SettingsDriveBusy is about a job on the other drive.
func SettingsDriveBusy(job string) string {
	return "Job #" + job + " is working on the other drive. Pause or cancel it first. If the drive is gone, tapeshelf notices it within some minutes."
}

func SettingsDriveUsed(hours string) string    { return hours + " (used)" }
func SettingsDriveOf(wrote, all string) string { return wrote + " of " + all }
func SettingsDriveCorrected(n string) string   { return n + " corrected" }
func SettingsDriveFailed(n string) string      { return n + " failed" }
func SettingsDriveSince(n, day string) string  { return n + ", since " + day }

// SettingsDrivesAt is for an installation that looks at one device only.
func SettingsDrivesAt(device string) string {
	return "tapeshelf looks only at " + device + ", as TAPESHELF_DRIVE_DEVICE says, and finds no tape drive there. Connect the drive, or switch it on. The name can be another one now; with the lines in the box below, that does not matter."
}

// SettingsDrivesOn says on which other computers n of the drives are: "on the computer workshop", or
// "1 on the computers workshop and garage". n is "" when all of them are there. off is for computers
// that are not connected.
func SettingsDrivesOn(n, computers string, several, off bool) string {
	text := "on the computer " + computers
	if several {
		text = "on the computers " + computers
	}
	if n != "" {
		text = n + " " + text
	}
	switch {
	case off && several:
		text += ", which are not connected"
	case off:
		text += ", which is not connected"
	}
	return text
}

// SettingsDrivesRefused is about "1 drive" or "2 drives".
func SettingsDrivesRefused(drives string) string { return drives + " that cannot be used" }

// SettingsDriveJob is what a drive works on: "T008, job #57".
func SettingsDriveJob(tape, job string) string {
	if tape == "" {
		return "job #" + job
	}
	return tape + ", job #" + job
}

func SettingsDriveCheckReads(files string) string {
	return "reads the index and " + files + " from each tape"
}
func SettingsDriveCheckBar(drive string) string { return "Tapes that " + drive + " has checked" }
func SettingsDriveCheckNext(tape string) string { return "next: " + tape }
func SettingsDriveCheckMore(n string) string    { return n + " more" }

// SettingsDriveCheckBad has the tapes that could not be read.
func SettingsDriveCheckBad(tapes string) string {
	return "This drive cannot read " + tapes + ". Copy what another drive still reads, while it does."
}

// SettingsDriveAlert names a TapeAlert flag. name is the one in the standard, for the flags
// that most people never see.
func SettingsDriveAlert(flag int, name string) string {
	switch flag {
	case 5:
		return "Read failure"
	case 6:
		return "Write failure"
	case 20:
		return "Cleaning needed now"
	case 21:
		return "Cleaning advised"
	case 22:
		return "Cleaning cartridge used up"
	}
	return name
}

// Which tapes each drive can use.
const (
	SettingsTapes         = "Which tapes each drive can use"
	SettingsTapesTape     = "Tape"
	SettingsTapesWrites   = "read + write"
	SettingsTapesReads    = "read only"
	SettingsTapesNothing  = "–"
	SettingsTapesNone     = "You have no tapes yet."
	SettingsTapesNoDrive  = "Without a drive there is nothing to compare."
	SettingsTapesUnusable = "cannot be used" // in place of the dash, read out by screen readers
)

func SettingsTapesDrive(generation string) string { return generation + " drive" }
func SettingsTapesRow(generation, capacity string) string {
	return generation + " · " + capacity
}

// SettingsTapesOne is about a library with tapes of one generation.
func SettingsTapesOne(n, generation string) string {
	if n == "1" {
		return "Your only tape is " + generation + " (highlighted)."
	}
	return "All " + n + " of your tapes are " + generation + " (highlighted)."
}

// SettingsTapesSeveral has parts such as "11 LTO-5".
func SettingsTapesSeveral(parts string) string { return "Your tapes are " + parts + " (highlighted)." }

// SettingsTapesLimit warns about the first generation of drives that cannot read the
// oldest tapes any more. last is the one before it.
func SettingsTapesLimit(drive, tapes, last string) string {
	return "An " + drive + " drive does not read " + tapes + " tapes. Before you ever move past " + last + ", they need to be copied."
}

// Tapes that come out by themselves.
const (
	// The settings of writing. What they say about the buffer goes on where BufferLinkIs ends.
	Writing             = "Writing to a tape"
	WritingIs           = "These values are right for most homes. Change one only for the reason below it."
	WritingMemory       = "Memory for each drive"
	WritingMemoryUnit   = "MB, usually 2000"
	WritingMemoryIs     = "Files wait in the memory for their turn, so the tape keeps running when the NAS pauses for a moment. tapeshelf takes it only while it writes, and never more than half of what is free. Set less if other programs on this computer need the memory."
	WritingSync         = "After a power cut, write again at most"
	WritingSyncName     = "The amount to write again after a power cut"
	WritingSyncUnit     = "GB, usually 10"
	WritingSyncIs       = "Each time that so much is written, tapeshelf notes on the tape what it has, and the tape stops for a moment. Set more for fewer stops, or less if the power often fails. A full tape always gets between 20 and 100 notes, so on a large tape this amount can be larger than what you set here."
	WritingStage        = "What goes through the buffer"
	WritingStageSlowest = "Folders that are too slow for the drive"
	WritingStageOwn     = "Folders below a speed that I set"
	WritingStageNever   = "Only the folders in the list below"
	WritingStageIs      = "The first choice is right for every drive, because tapeshelf knows how fast each has to get its files. Set a speed if the tape keeps stopping at a folder that is only a little faster than that."
	WritingBelow        = "Slower than"
	WritingBelowName    = "The speed"
	WritingBelowUnit    = "MB/s"
	WritingBelowSample  = "100"
	WritingAlways       = "Always through the buffer"
	WritingAlwaysIs     = "For folders that are fast enough, but stop now and then, for example because something else uses their disk. Write one folder on each line, as tapeshelf sees it: /storage/movies. Most homes need none."
	WritingSize         = "Size of the buffer"
	WritingSizeName     = "The size of the buffer"
	WritingSizeUnit     = "GB, usually 100"
	WritingSizeIs       = "With more, the tape stops less often, and the disk of the buffer needs more room. The page about the buffer says when it is too small. If the disk has less room, tapeshelf uses less."
	// A drive on another computer has a spool; see Elsewhere….
	WritingSpool         = "When the tape starts in a drive on another computer"
	WritingSpoolInTime   = "As soon as it can run without stopping"
	WritingSpoolComplete = "When all files of the tape are there"
	WritingSpoolIs       = "The spool on that computer collects the files first. With the first choice, the tape starts when the rest will come in time; with the second, it waits for all of them, which takes longer. If the spool is full, the tape starts in any case."

	SettingsEject        = "When no job needs the tape"
	SettingsEjectTick    = "Eject it by itself"
	SettingsEjectNote    = "Otherwise a tape stays in the drive until you eject it."
	SettingsEjectAfter   = "After"
	SettingsEjectMinutes = "minutes without a job"
	SettingsEjectTold    = "The time begins anew with each tape and after each job. A tape stays in for a job that waits or begins within a day. You are told which tape is out."
)

// New drives without a restart.
const (
	SettingsHotplug       = "New drives without a restart"
	SettingsHotplugWith   = "With a single "
	SettingsHotplugLine   = " line in compose.yml the container sees only that drive. Pass on all tape devices instead and set TAPESHELF_DRIVE_DEVICE to auto. Then tapeshelf notices a new or swapped drive by itself."
	SettingsHotplugAuto   = "TAPESHELF_DRIVE_DEVICE is auto, so tapeshelf notices a new or swapped drive by itself, as long as the container sees all tape devices. compose.yml needs these lines for that:"
	SettingsHotplugDevice = "/dev/sg1" // for a drive that has no device now
	SettingsHotplugSerial = "Drives are matched by serial number, so it does not matter when a drive gets another device name after a reboot."

	// DriveUntried goes wherever a page says how to connect a real drive. Delete it after
	// the runs of docs/hardware-runs.md.
	DriveUntried = "tapeshelf has never used a real tape drive. Until somebody has tried that, use only tapes that may be lost."
)

// Notifications.
const (
	SettingsNotifySub = "How tapeshelf reaches you when a tape needs changing or something goes wrong."

	SettingsNotifyWhere  = "Where to send them"
	SettingsNotifyPhone  = "Phone"
	SettingsNotifyApp    = "ntfy"
	SettingsNotifyTopic  = "Topic URL"
	SettingsNotifyMailTo = "Email to"
	SettingsNotifyServer = "SMTP server"
	SettingsNotifyUser   = "User"
	SettingsNotifyEmail  = "Email"
	SettingsNotifyExtra  = "Other services"

	// The table has no column for them.
	SettingsNotifyExtraNote = "They get everything that has a tick under What to send."

	SettingsNotifyTopicSample  = "https://ntfy.sh/my-topic"
	SettingsNotifyMailSample   = "you@example.org"
	SettingsNotifyServerSample = "smtp.example.org:465"
	SettingsNotifyUserSample   = "you@example.org"

	SettingsNotifyMailHere     = "Email isn't set in compose.yml, so it's set here."
	SettingsNotifyPassword     = "The SMTP password is never stored in the catalog: give it as "
	SettingsNotifyPasswordFile = "TAPESHELF_SMTP_PASSWORD_FILE"
	SettingsNotifyPasswordEnd  = ", a Docker secret."
	SettingsNotifyPorts        = "Port 465 is encrypted from the start, any other port with STARTTLS. To choose yourself, write smtps:// or smtp:// in front of the server."

	SettingsNotifyTest          = "Send a test"
	SettingsNotifyAddress       = "Address of tapeshelf"
	SettingsNotifyAddressSample = "https://tapes.example.org"
	SettingsNotifyAddressNote   = "Links in messages begin with it, and so does the QR code on new labels. Without it, messages have no link."

	SettingsNotifyTestNote = "A test goes to what is saved, so save a change first."

	SettingsNotifyVariables    = "All notification variables"
	SettingsNotifyVariablesWin = "A variable always wins over this page and shows a lock here. Tokens and passwords are only ever given as files, such as Docker secrets; docs/install.md shows how."

	SettingsNotifyWhat      = "What to send"
	SettingsNotifyWhen      = "When"
	SettingsNotifyWeeklyOff = "Switched off."

	SettingsNotifyQuiet   = "Quiet hours"
	SettingsNotifyQuietTo = "to"
	// SettingsNotifyQuietEnd is the label of the second time, read out by screen readers.
	SettingsNotifyQuietEnd     = "End of the quiet hours"
	SettingsNotifyQuietMorning = "Tape changes wait for the morning; problems are sent anyway."
	SettingsNotifyQuietNone    = "The same time twice means no quiet hours."
)

// SettingsNotifyResult is what became of a test.
func SettingsNotifyResult(ok bool, at, detail string) string {
	if ok {
		return "✓ " + at + " · " + detail
	}
	return "✗ " + at + " · " + detail
}

// SettingsNotifyLast is about the last message of a channel: its title, and what answered.
func SettingsNotifyLast(title, detail string) string { return "“" + title + "”: " + detail }

// SettingsNotifyRetries follows the reason of a failure.
const SettingsNotifyRetries = " tapeshelf tries it again by itself."

// SettingsNotifyQuietUntil is about quiet hours that do not go over midnight.
func SettingsNotifyQuietUntil(to string) string {
	return "Tape changes wait until " + to + "; problems are sent anyway."
}

// SettingsNotifyMissing is about a column with a tick whose channel is not set up.
func SettingsNotifyMissing(channel string) string {
	return channel + " is not set up yet, so nothing is sent there."
}

// SettingsNotifyTick is the name of a tick for screen readers: "A problem, Phone".
func SettingsNotifyTick(event, channel string) string { return event + ", " + channel }

// SettingsNotifyEvent says what a kind of notification is about. The argument is a
// config.NotifyEvent.
func SettingsNotifyEvent(event string) (name, note string) {
	switch event {
	case "tape_needed":
		return "A tape needs changing", "which tape to insert, and what the job is"
	case "problem":
		return "A problem", "stopped job, unreachable folder, write or check error · repeated every morning"
	case "job_finished":
		return "A job finished", ""
	case "check_or_copy_due":
		return "A check or copy is due", ""
	case "exporter_failed":
		return "An exporter has failed", "once, until it answers again · tapes are written without it"
	case "tape_ejected":
		return "A tape came out by itself", "which tape it is, and where it belongs"
	case "buffer_needed":
		return "The tape keeps stopping", "once for each folder that needs a buffer, and once when it helps"
	case "weekly_summary":
		return "Weekly summary", "what was written, what's waiting, blank tapes left"
	}
	return event, ""
}

// SettingsNotifyLonger is when a finished job is worth a message.
func SettingsNotifyLonger(than string) string {
	if than == "" {
		return "every job"
	}
	return "only if it ran longer than " + than
}

// Access & API.
const (
	SettingsAccessSub = "Who can open tapeshelf, and how other programs reach it."

	SettingsSignIn = "Sign-in"

	// Who looks at the page, and why that is allowed. There are four cases.
	SettingsSignedIn       = "You're signed in as "
	SettingsSignedInBy     = " through your proxy (header "
	SettingsSignedInEnd    = ")."
	SettingsNoSignIn       = "There is no sign-in."
	SettingsNoSignInMeans  = "Everybody who can reach this address can do everything, also erase tapes."
	SettingsPastProxy      = "You came past your proxy, so nobody has checked who you are."
	SettingsPastProxyMeans = "Everybody who can reach tapeshelf directly can do everything, also erase tapes. The tick below closes this way."
	SettingsPastProxyOpen  = "Requests that do not come through the proxy need no sign-in and can do everything, also erase tapes. The tick below closes this way."
	SettingsByToken        = "This request came with the API token "

	SettingsHousehold = "tapeshelf has no users or passwords of its own: one instance is one household, and everyone who can open it can do everything. Put it behind a reverse proxy that handles sign-in, such as Authelia, Authentik or oauth2-proxy. The name that the proxy passes on is shown in the history of jobs."

	SettingsProxy           = "Trusted proxy"
	SettingsProxySample     = "172.20.0.5"
	SettingsProxyHint       = "The address from which the proxy connects. Whatever comes from there may name any user, so this must be the address of the proxy alone, never a whole network. Leave it empty for no sign-in."
	SettingsProxyNetwork    = "This is a whole network. Every address in it may name any user, also the gateway through which Docker passes on connections to a published port. Name the address of the proxy alone."
	SettingsProxyHeader     = "Header with the user"
	SettingsProxyHeaderName = "Remote-User"
	SettingsProxyOnly       = "Only accept requests that come through the proxy"
	SettingsProxyOnlyNone   = "This counts as soon as there is a trusted proxy."
	SettingsProxyTokens     = "API tokens skip the proxy, for scripts on your network."

	SettingsSignInHow    = "How to turn the sign-in on"
	SettingsSignInStep1  = "Set up the proxy so that it lets only those through who have signed in, and puts their name into the header. docs/install.md has examples for nginx and Traefik."
	SettingsSignInStep2  = "Enter the address of the proxy here, take the tick out, and save."
	SettingsSignInStep3  = "Open tapeshelf through the proxy. This page then says as whom you are signed in."
	SettingsSignInStep4  = "Set the tick there, and save. From now on there is no way past the proxy, except with an API token."
	SettingsSignInSafe   = "A change that would lock you out is refused. If you set the tick before the proxy works, nothing is saved."
	SettingsSignInByFile = "The same in compose.yml"

	SettingsSecondLibrary      = "Two separate libraries?"
	SettingsSecondLibraryRun   = "Run a second instance at another address, with its own "
	SettingsSecondLibraryData  = "/data"
	SettingsSecondLibraryGive  = ". Give it a different tape number prefix in "
	SettingsSecondLibraryShare = ", so tapes from the two libraries never share a number."
)

// SettingsByTokenMay ends SettingsByToken. can is a SettingsTokenCan.
func SettingsByTokenMay(can string) string { return ". It can: " + can + "." }

// Tokens for the API.
const (
	SettingsTokens    = "API & tokens"
	SettingsTokensSub = "everything the buttons do, for scripts and home automation"

	SettingsTokensToken = "Token"
	SettingsTokensCan   = "Can"
	SettingsTokensUsed  = "Last used"
	SettingsTokensDo    = "Actions" // read out by screen readers
	SettingsTokensNever = "never"
	SettingsTokensNone  = "There is no token yet. A script needs one to use the API."
	SettingsTokensAdmin = "You may not see the tokens. That needs a sign-in, or a token with the scope admin."

	SettingsTokenNew       = "New token"
	SettingsTokenName      = "Name"
	SettingsTokenNameHint  = "Name it after the program that uses it. The history of jobs shows this name."
	SettingsTokenSample    = "home-assistant"
	SettingsTokenWhat      = "What it can do"
	SettingsTokenCreate    = "Create the token"
	SettingsTokenOnce      = "This is the only time that you see the secret. tapeshelf does not keep it and cannot show it again. If you lose it, revoke the token and create a new one."
	SettingsTokenDone      = "I have copied it"
	SettingsTokenRevoke    = "Revoke"
	SettingsTokenExample   = "For example, look for new files now:"
	SettingsTokenVariable  = "Put the secret into the variable TOKEN first. This needs a token that can queue jobs."
	SettingsTokenProxy     = "The proxy has to let requests with a token through without its own sign-in; docs/install.md shows how. If it does not, use the address of the NAS itself."
	SettingsTokenNoAddress = "Put the address of your NAS in place of " + SettingsAddressSample + "."
	SettingsTokenAll       = "Everything that the API can do is described at "
	SettingsTokenSpec      = "/api/v1/openapi.yaml"

	// SettingsAddressSample is for an instance that does not know its own address.
	SettingsAddressSample = "http://nas:8420"
)

func SettingsTokenCreated(at string) string { return "created " + at }

// SettingsTokenMade is above a new secret.
func SettingsTokenMade(name string) string {
	return "The token " + name + " is ready. Copy its secret now."
}

func SettingsTokenRevokeAsk(name string) string {
	return "Revoke the token " + name + "? Every program that uses it stops working at once. This cannot be undone."
}

// SettingsTokenCall is a request that works as it is, when TOKEN has the secret. A test
// carries it out.
func SettingsTokenCall(address string) string {
	return `curl -X POST \
  -H "Authorization: Bearer $TOKEN" \
  "` + address + `/api/v1/scan"`
}

// SettingsTokenCan says in a few words what a token is for, and SettingsTokenScope explains
// it for the choice. The argument is an access.Scope; each includes those before it, except
// access.Drive, which stands alone.
func SettingsTokenCan(scope string) string {
	switch scope {
	case "read":
		return "read status"
	case "queue":
		return "queue jobs, read status"
	case "manage":
		return "manage collections and tapes, queue jobs, read status"
	case "admin":
		return "everything, also settings and tokens"
	case "drive":
		return "connect a tape drive, nothing else"
	}
	return scope
}

func SettingsTokenScope(scope string) (name, note string) {
	switch scope {
	case "read":
		return "Read status", "Sees everything except tokens, and changes nothing."
	case "queue":
		return "Queue jobs", "Also starts scans and jobs, ejects tapes and answers problems."
	case "manage":
		return "Manage collections and tapes", "Also changes collections, places, trips and labels. A collection can have a command that runs before each snapshot, so this token can run programs in the container."
	case "admin":
		return "Everything", "Also changes the settings, creates tokens and recovers the catalog."
	case "drive":
		return "Connect a tape drive", "Only for another computer with a tape drive; Settings › Drives has the steps. Whoever has this token can act as a drive and gets the files that jobs write to it, so keep the token as safe as your files. It can do nothing else, and opens no page."
	}
	return scope, ""
}

// Catalog & previews.
const (
	SettingsCatalogSub = "What tapeshelf remembers about your files, and where it keeps it."

	SettingsKept         = "What tapeshelf keeps about every file"
	SettingsKeptPerFile  = "about 300 bytes a file"
	SettingsKeptField    = "Field"
	SettingsKeptExample  = "Example"
	SettingsKeptWhere    = "Kept in"
	SettingsKeptWhen     = "When" // read out by screen readers
	SettingsKeptAlways   = "always"
	SettingsKeptKeep     = "keep"
	SettingsKeptPreviews = "with previews"
	SettingsKeptCatalog  = "catalog"
	SettingsKeptTape     = "catalog + tape manifest"
	SettingsKeptNote     = "Photo and video details (date taken, camera, length) and previews are kept only for collections of the kind Photos; GPS only where that collection allows it. Everything marked “tape manifest” is also on every tape, so a tape describes its files on its own. A change here does not rewrite tapes."

	SettingsNumbers        = "Tape numbers"
	SettingsNumbersPrefix  = "Prefix"
	SettingsNumbersDigits  = "Digits"
	SettingsNumbersCopies  = "Copies"
	SettingsNumbersFree    = "next free number"
	SettingsNumbersNext    = "Next tape"
	SettingsNumbersBarcode = " · barcode "
	SettingsNumbersCopy    = "Next copy"
	SettingsNumbersFor     = " for "
	SettingsNumbersNote    = "A change counts only for new tapes. Tapes that have a number keep it, because it is on their labels, and a copy gets the prefix of its original. A second library on another instance can use its own prefix, e.g. K, so its tapes never share a number with these."

	SettingsBackup        = "Catalog backup"
	SettingsBackupCatalog = "Catalog"
	SettingsBackupTapes   = "On every tape"
	SettingsBackupTapesIn = "a copy in "
	SettingsBackupTapesAt = "/_tapeshelf/"
	SettingsBackupTapesBy = ", refreshed after each job"
	SettingsBackupNAS     = "On the NAS"
	SettingsBackupNight   = "every night to "
	SettingsBackupLast    = "Last backup"
	SettingsBackupNever   = "none yet"
	SettingsBackupNext    = "Next backup"
	SettingsBackupFolder  = "Folder"
	SettingsBackupKeep    = "Keep"
	SettingsBackupHint    = "The folder has to exist: tapeshelf never creates it, because it would otherwise write to the disk below a share that is not mounted."
	SettingsBackupNow     = "Back up now"
	SettingsBackupRuns    = "A backup is being made."
	SettingsBackupUnread  = "The folder cannot be read now, so nobody knows which backups are in it."
	SettingsBackupSame    = "The folder is on the same disk as the catalog. If the disk fails, both are lost. Choose a folder on another disk."
	SettingsBackupGet     = "Download"
	SettingsBackupGetNote = "A backup has the names of all your files and your settings. Keep it where only you can read it."
	SettingsBackupLost    = "If "
	SettingsBackupData    = "/data"
	SettingsBackupRebuilt = " is lost, the newest catalog is rebuilt from your tapes in a few minutes. "
	SettingsBackupHow     = "See how"

	SettingsPreviews       = "Previews"
	SettingsPreviewsSub    = "set in each collection"
	SettingsPreviewsWhose  = "Collection"
	SettingsPreviewsSize   = "Size"
	SettingsPreviewsKept   = "Kept here"
	SettingsPreviewsUses   = "Uses"
	SettingsPreviewsNone   = "none yet"
	SettingsPreviewsTotal  = "Total"
	SettingsPreviewsIn     = " in "
	SettingsPreviewsFile   = "previews.db"
	SettingsPreviewsOff    = "no previews · "
	SettingsPreviewsKinds  = "Only collections of the kind Photos have previews. Every tape keeps its own previews, whatever is kept here."
	SettingsPreviewsNobody = "None of your collections has previews."
	SettingsPreviewsChoose = "see the collections"

	// The dialog that deletes the previews of one collection.
	SettingsPreviewsDelete  = "Delete…"
	SettingsPreviewsGo      = "Deleted here"
	SettingsPreviewsStay    = "Stay here"
	SettingsPreviewsStayWhy = "No tape that tapeshelf can rely on has them, so nobody could load them back."
	SettingsPreviewsNoneGo  = "No tape that tapeshelf can rely on has these previews, so they all stay. Write the photos to a tape first."
	SettingsPreviewsEmpty   = "There are no previews of this collection in tapeshelf."
	SettingsPreviewsAfter   = "The photos and the tapes stay as they are. Until you load the previews from a tape again, the page Photos shows only names for them."
	SettingsPreviewsYes     = "Delete from tapeshelf"
	SettingsPreviewsNo      = "Keep them"
	SettingsPreviewsFailed  = "Delete previews"

	SettingsDuties      = "Scans and checks"
	SettingsScanAt      = "Scan every day at"
	SettingsScanOff     = "never, only with “Scan now”"
	SettingsScanNote    = "A scan looks for what is new on the NAS. The catalog is backed up at 04:00, so choose another time."
	SettingsCheckEvery  = "Read every tape back after"
	SettingsCheckMonths = "months"
	SettingsCheckNote   = "Counted from the last time that the whole tape was read. You are told when a tape is due."

	SettingsBrowse      = "Browse it"
	SettingsBrowseAll   = "All of this is shown in "
	SettingsBrowseFiles = "Files by collection"
	SettingsBrowseAnd   = ", and for each tape in "
	SettingsBrowseEnd   = "."
)

// SettingsKeptRow is what tapeshelf keeps about a file, with an example.
type SettingsKeptRow struct {
	Name, Example string
	Tape          bool   // also in the manifest on the tape
	Setting       string // the one that switches it off, or empty
	Previews      bool   // only with previews
}

var SettingsKeptRows = []SettingsKeptRow{
	{Name: "Path", Example: "psx/Final Fantasy VII (USA)/…Disc 1).cue", Tape: true},
	{Name: "Item", Example: "psx/Final Fantasy VII (USA)/", Tape: true},
	{Name: "Size and modified time", Example: "1.2 KB · 2018-08-14 21:40", Tape: true},
	{Name: "sha256", Example: "9f2c…41ab", Tape: true},
	{Name: "Where on tape", Example: "T007 · block 785296 · byte 18432 of a pack", Tape: true},
	{Name: "Versions", Example: "v1 written 2026-03-03, job #31", Tape: true},
	{Name: "Seen on the NAS", Example: "present · last seen today 21:05"},
	{Name: "Last check", Example: "2026-12-12 OK"},
	{Name: "Owner and permissions", Example: "1000:100 0644", Tape: true, Setting: "catalog.keep_owner"},
	{Name: "Type from contents", Example: "text/plain", Setting: "catalog.keep_mime"},
	{Name: "Extended attributes", Example: "user.comment=…", Tape: true, Setting: "catalog.keep_xattrs"},
	{Name: "Photo and video details", Example: "taken 2019-12-24 · 0:42", Previews: true},
}

func SettingsKeptFacts(files, catalog string) string {
	return SettingsKeptPerFile + " · " + files + " · catalog " + catalog
}

func SettingsKeptTick(name string) string { return "Keep " + name } // read out by screen readers

// SettingsNumbersPlus100 has the number that the copy of a tape with the number 6 gets.
func SettingsNumbersPlus100(example string) string { return "original + 100 (" + example + ")" }

func SettingsBackupSize(size string) string { return " · " + size }
func SettingsBackupKept(n string) string    { return ", last " + n + " kept" }

// SettingsBackupFiles says what is in the folder.
func SettingsBackupFiles(backups string) string { return backups + " in the folder" }

// SettingsBackupOlder opens the list of all backups but the newest.
func SettingsBackupOlder(backups string) string { return backups + " before it" }

// SettingsBackupOf is for screen readers, after the word on the link.
func SettingsBackupOf(at string) string { return " the backup of " + at }

// SettingsBackupFailed is about the last try. problem is a sentence.
func SettingsBackupFailed(at, problem string) string {
	return "The last backup, " + at + ", has failed. " + problem
}

func SettingsPreviewsTitle(collection string) string {
	return "Delete the previews of " + collection + "?"
}

// SettingsPreviewsMany has "12,000 previews" and their size.
func SettingsPreviewsMany(previews, size string) string { return previews + " · " + size }

func SettingsPreviewsLoading(job string) string {
	return "Job #" + job + " loads previews of this collection. Cancel it first, or wait until it has ended."
}

func SettingsPreviewsPixels(n string) string { return n + " px" }

// SettingsSummaryPictures is about what an exporter has sent for a collection.
func SettingsSummaryPictures(collection string) string {
	return "Pictures in the summary of " + collection
}

// SettingsPreviewsOthers is the collections without previews.
func SettingsPreviewsOthers(n string) string {
	if n == "1" {
		return "The other collection"
	}
	return "Other " + n + " collections"
}
