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

	// A text to copy. A browser allows it only over HTTPS or on the same computer;
	// otherwise the text is selected.
	SettingsCopy     = "Copy"
	SettingsCopied   = "Copied."
	SettingsSelected = "Selected. Press Ctrl+C or ⌘C to copy it."
)

func SettingsSaved(at string) string { return "Saved " + at + "." }

// SettingsFieldError is an error that begins with the name of its field.
func SettingsFieldError(label, reason string) string { return label + " " + reason }

// Drives.
const (
	SettingsDrivesNone    = "No drive is connected"
	SettingsDrivesHow     = "Connect a drive, or switch it on. It appears here within a few seconds. If it does not, tapeshelf may not see the tape devices: the box below has what compose.yml needs."
	SettingsDrivesStaging = "copies of tapes go through the staging folder"
	SettingsDrivesDirect  = "tape copies go straight from one to the other, no staging folder needed"
	SettingsDrivesNewOne  = "a new drive waits for your decision"
	SettingsDriveBuy      = "What if I buy another drive…"

	SettingsDriveSerial   = "Serial"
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

	SettingsDriveRole        = "Role"
	SettingsDriveRoleAll     = "Write everything"
	SettingsDriveRoleNew     = "Write new volumes"
	SettingsDriveRoleRead    = "Read only"
	SettingsDriveRoleNothing = "Not decided yet"

	SettingsDriveClean      = "The drive asks for cleaning. Insert a "
	SettingsDriveCartridge  = "LTO Universal cleaning cartridge"
	SettingsDriveCleanAfter = "; tapeshelf notes the date."
	SettingsDriveExpired    = "The cleaning cartridge is used up. Clean the drive with another one."

	SettingsDriveGone = "This drive is not connected, so the numbers are the last known ones. Check its power and its cable. It keeps its role, and goes on by itself when it is back."

	SettingsDriveIsNew   = "This drive is new. It gets no jobs until you decide what it is for."
	SettingsDriveChanges = "See what changes"
	SettingsDriveUse     = "Use this drive"
	SettingsDriveKeep    = "Keep both drives"
	SettingsDriveReplace = "It replaces the old drive"

	SettingsDriveChecking  = "Checking tapes"
	SettingsDriveCheck     = "Compatibility check"
	SettingsDriveCheckOnce = "Each tape is checked once, so a drive with slightly different heads is caught now, not on the day you restore."
	SettingsDriveCheckDone = "This drive can read all of them."
)

func SettingsDriveUsed(hours string) string    { return hours + " (used)" }
func SettingsDriveOf(wrote, all string) string { return wrote + " of " + all }
func SettingsDriveCorrected(n string) string   { return n + " corrected" }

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

// SettingsDriveAlert names a TapeAlert flag. The numbers are those of the standard.
func SettingsDriveAlert(flag int, number string) string {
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
	return "Flag " + number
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

// New drives without a restart. SettingsHotplugCompose is the part of compose.yml in
// docs/product.md, "Notifications"; a test compares it with compose.yml.
const (
	SettingsHotplug       = "New drives without a restart"
	SettingsHotplugWith   = "With a single "
	SettingsHotplugLine   = " line in compose.yml the container sees only that drive. Pass on all tape devices instead, and tapeshelf notices a new or swapped drive by itself."
	SettingsHotplugDevice = "/dev/nst0" // for a drive that has no device now
	SettingsHotplugSerial = "Drives are matched by serial number, so it does not matter when a drive gets another device name after a reboot."

	SettingsHotplugCompose = `    volumes:
      - /dev:/dev
    device_cgroup_rules:
      - "c 9:* rmw"     # st / nst tape devices
      - "c 21:* rmw"    # sg, for LTFS and drive logs`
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

	SettingsNotifyTopicSample  = "https://ntfy.sh/my-topic"
	SettingsNotifyMailSample   = "you@example.org"
	SettingsNotifyServerSample = "smtp.example.org:465"
	SettingsNotifyUserSample   = "you@example.org"

	SettingsNotifyMailHere     = "Email isn't set in compose.yml, so it's set here."
	SettingsNotifyPassword     = "The SMTP password is never stored in the catalog: give it as "
	SettingsNotifyPasswordFile = "TAPESHELF_SMTP_PASSWORD_FILE"
	SettingsNotifyPasswordEnd  = ", a Docker secret."
	SettingsNotifyPorts        = "Port 465 is encrypted from the start, any other port with STARTTLS. To choose yourself, write smtps:// or smtp:// in front of the server."

	SettingsNotifyTest     = "Send a test"
	SettingsNotifyTestNote = "A test goes to what is saved, so save a change first."

	SettingsNotifyVariables    = "All notification variables"
	SettingsNotifyVariablesWin = "A variable always wins over this page and shows a lock here. Tokens and passwords are only ever given as files, such as Docker secrets."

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

// SettingsNotifyCompose are all variables about notifications, with made-up values. A test
// compares the names with those that the application knows.
const SettingsNotifyCompose = `environment:
  TAPESHELF_NTFY_URL: https://ntfy.sh/my-topic
  TAPESHELF_NTFY_TOKEN_FILE: /run/secrets/ntfy_token    # self-hosted ntfy with auth
  TAPESHELF_SMTP_URL: smtps://me@smtp.example.org:465
  TAPESHELF_SMTP_PASSWORD_FILE: /run/secrets/smtp_password
  TAPESHELF_MAIL_TO: you@example.org
  TAPESHELF_NOTIFY_URLS_FILE: /run/secrets/notify_urls  # gotify:// and others
  TAPESHELF_QUIET_FROM: "23:00"
  TAPESHELF_QUIET_TO: "07:00"
  TAPESHELF_WEEKLY_SUMMARY: "true"`

// SettingsNotifyResult is what became of a test.
func SettingsNotifyResult(ok bool, at, detail string) string {
	if ok {
		return "✓ " + at + " · " + detail
	}
	return "✗ " + at + " · " + detail
}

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
