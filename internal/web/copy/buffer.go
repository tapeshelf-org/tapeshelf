package copy

import "strings"

// The buffer for slow folders: the question on Overview and Jobs, the page with the steps, and
// what the setup and the messages say about it. The word on the pages is "buffer"; the folder is
// the staging folder. What is between two backquotes is a path or a command; see askbuffer.Text.
const (
	BufferTitle = "A buffer for slow folders"
	BufferIntro = "A tape drive needs its files without a pause. The buffer is a folder on a fast disk where tapeshelf collects them first."

	BufferHelps   = "The tape keeps stopping. A buffer would help"
	BufferChanges = "The tape keeps stopping. The buffer needs a change"
	BufferAhead   = "The tape would keep stopping"

	// What a stop is. It comes after how often that has happened.
	BufferStops = "Each time, the drive brakes, winds the tape back a little and starts again. That wears the tape and the drive. Nothing is lost, and the job goes on."
	BufferWould = "Each time, the drive brakes, winds the tape back a little and starts again. That wears the tape and the drive."

	BufferWith     = "With a buffer, tapeshelf first copies files to a fast disk, and then writes them to the tape from there at full speed."
	BufferWithFast = "The files are copied to the buffer first, and written to the tape from there. With a faster disk, the tape keeps running."
	BufferTakes    = "The job takes about as long as before, because the buffer is filled while it is emptied."
	BufferTakesIf  = "A job takes about as long as before, because the buffer is filled while it is emptied. If its disk cannot do both at once, tapeshelf does one after the other, and a full tape takes some hours more."

	BufferHow      = "Show me how"
	BufferNotNow   = "Not now"
	BufferNever    = "Never ask about this folder"
	BufferAgain    = "Ask again"
	BufferNotNowIs = "“Not now” is for 30 days. You find this again under Settings › Drives."
	BufferGone     = "This note goes away by itself after three days."

	BufferWorks  = "The buffer works"
	BufferSteady = "The tape keeps running now"
)

// BufferOften is how often the tape has stopped in a job, and perHour is "" after a short time.
func BufferOften(job, stops, took string) string {
	return "In job #" + job + ", the tape has stopped " + stops + " in " + took
}
func BufferPerHour(n string) string { return ", about " + n + " an hour" }

// Why the tape stops. Each is the rest of the sentence above.
func BufferTooSlow(folder, speed, least string) string {
	return ", because the files in `" + folder + "` come at " + speed + " and the drive needs at least " + least + "."
}
func BufferUneven(folder string) string {
	return ", because the files in `" + folder + "` do not come steadily enough."
}
func BufferFromItself(folder string) string {
	return ", because the files come from the buffer at `" + folder + "`, whose disk is too slow."
}

// BufferExpectedStops is for a folder of which only the speed is known.
func BufferExpectedStops(tape, stops string) string {
	return "A full " + tape + " tape would stop " + stops
}

// BufferReason is why the buffer does not prevent it, for a buffer.Reason.
func BufferReason(reason, dir, speed, least, below string) string {
	switch reason {
	case "no_folder":
		return "There is no buffer yet: no disk is mounted at `" + dir + "`."
	case "unusable":
		return "There is a folder at `" + dir + "` for the buffer, but tapeshelf cannot write to it."
	case "too_small":
		return "The buffer at `" + dir + "` is too small, or its disk has too little room."
	case "same_disk":
		return "The buffer at `" + dir + "` is on the same disk as the files. tapeshelf does not use it for them, because reading and writing would slow each other."
	case "slow_disk":
		return "The disk of the buffer at `" + dir + "` is too slow itself. The drive needs at least " + least + "."
	case "switched_off":
		if below == "" {
			return "The settings say that no folder goes through the buffer."
		}
		return "The settings say that only folders below " + below + " go through the buffer, and this one is faster."
	case "gaps":
		return "On average they come at " + speed + ", which is enough. But they stop now and then, for example while many small files are read, or while something else uses the disk. So tapeshelf does not use a buffer for them by itself."
	}
	return ""
}

// BufferCompared is what a buffer changes for a full tape.
func BufferCompared(tape, with, without string) string {
	return "A full " + tape + " tape would stop " + with + ", not " + without + "."
}

const BufferNotAtAll = "not at all"

// What has become of it.
func BufferNow(job, stops, bytes, folder string) string {
	return "In job #" + job + ", the tape stopped " + stops + " for " + bytes + " from `" + folder + "`."
}
func BufferBefore(job, stops, bytes string) string {
	return "Before, in job #" + job + ", it stopped " + stops + " for " + bytes + "."
}
func BufferFullTape(now, before string) string {
	return "For a full tape, that is " + now + ", not " + before + "."
}

// The page.
const (
	BufferNowTitle    = "What happens now"
	BufferAheadTitle  = "What would happen"
	BufferTableStops  = "The tape stops"
	BufferTableTakes  = "Writing takes"
	BufferTableNow    = "Now"
	BufferTableWould  = "Without"
	BufferTableWith   = "With a buffer"
	BufferTableFaster = "With a faster disk"

	BufferFine   = "Nothing to do"
	BufferFineIs = "As far as tapeshelf knows, no folder makes the tape stop too often."
	BufferWaits  = "Now wait for the next job"

	BufferSteps = "What to do"

	BufferDisk       = "Choose a disk for the buffer"
	BufferDiskHow    = "A disk in the computer that runs tapeshelf, with:"
	BufferDiskNotNet = "no network share, because it would be as slow as the files"
	BufferDiskOther  = "another one than now"

	BufferFolder     = "Make a folder on it"
	BufferFolderHow  = "On the computer, not in the container. Put your own path in place of `" + BufferHost + "`."
	BufferFolderMake = "sudo mkdir -p " + BufferHost

	BufferLine       = "Add this line to compose.yml"
	BufferLineChange = "Change this line in compose.yml"

	BufferWrite      = "Let tapeshelf write to the folder"
	BufferWriteHow   = "The line in compose.yml has `:ro` at its end now, or the disk is mounted read-only on the computer. It has to look like this, with your folder on the left."
	BufferAnswers    = "Look after the disk of the buffer"
	BufferAnswersHow = "The folder does not answer. Check on the computer whether its disk is mounted and healthy."

	BufferRoom = "Make room for the buffer"

	BufferRestart    = "Start tapeshelf again"
	BufferRestartHow = "In the folder with compose.yml. A job that is running goes on by itself afterwards."
	BufferRestartDo  = "docker compose up -d"

	BufferLocked = "compose.yml has this setting, so it cannot be changed here. Put this line there, below `environment:`, in place of the one with the same name."

	BufferBelow     = "Use the buffer for slow folders"
	BufferBelowHow  = "With this setting, every folder that is slower than the drive needs goes through the buffer."
	BufferBelowDo   = "Use it for all slow folders"
	BufferAlwaysHow = "tapeshelf does that by itself only for a folder that is slow all the time."

	BufferTakesOver = "A job that is running takes this over with its next tape, or after a pause."

	BufferBack    = "Come back to this page"
	BufferBackHow = "The box “The buffer” then says whether the folder is right. After the next job you see here what has changed."
)

// BufferTableOf is the heading of the first column.
func BufferTableOf(tape string) string { return "A full " + tape + " tape, about" }

// BufferHost is the folder of the example in SetupCompose.
const BufferHost = "/srv/tapeshelf/staging"

func BufferWaitsFor(folder string) string {
	return "Everything is done for `" + folder + "`. The next job that writes from there shows whether the tape keeps running."
}

// What the disk of the buffer must have.
func BufferDiskRoom(room string) string { return "at least " + room + " free" }
func BufferDiskSpeed(least string) string {
	return "a read speed of at least " + least + " while it is written; an SSD has it, and many hard disks do"
}
func BufferDiskNot(folders []string) string {
	return "not the disk that " + andPaths(folders) + " " + isOrAre(len(folders)) + " on"
}

func andPaths(paths []string) string {
	var all []string
	for _, p := range paths {
		all = append(all, "`"+p+"`")
	}
	if len(all) < 2 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:len(all)-1], ", ") + " and " + all[len(all)-1]
}

func isOrAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// BufferMount is the line for compose.yml. dir is the folder in the container.
func BufferMount(dir string) string { return "      - " + BufferHost + ":" + dir }
func BufferLineHow(dir string) string {
	return "Below `volumes:`, next to the lines that are there. Your folder is on the left, and `" + dir + "` on the right stays."
}
func BufferLineChangeHow(dir string) string {
	return "Below `volumes:` is a line that ends with `:" + dir + "`. Put the new folder on the left of it."
}

func BufferRoomHow(dir, free, room string) string {
	return "The disk at `" + dir + "` has " + free + " free, and the buffer needs " + room + ". Delete something there, or put a folder of a larger disk on the left of `:" + dir + "` in compose.yml and start tapeshelf again."
}

// The settings. Each has a line for compose.yml, if the setting comes from there.
func BufferSize(size string) string { return "Make the buffer " + size + " large" }
func BufferSizeHow(now string) string {
	return "It is " + now + " now, so the tape stops too often to fill it again."
}
func BufferSizeDo(size string) string { return "Set the size to " + size }

// BufferAlwaysAll is about the folders that are not slow all the time.
func BufferAlwaysAll(folders []string) string {
	return BufferPlain("Use the buffer for " + andPaths(folders))
}
func BufferAlwaysDo(folder string) string  { return "Always use it for " + folder }
func BufferVariable(name, v string) string { return "      " + name + ": \"" + v + "\"" }

// The box about the folder.
const (
	BufferBox          = "The buffer"
	BufferBoxPath      = "Folder"
	BufferBoxMounted   = "Disk"
	BufferBoxFree      = "Free"
	BufferBoxSpeed     = "Speed"
	BufferBoxSize      = "Size"
	BufferBoxCheck     = "Check again"
	BufferBoxBusy      = "Checking…"
	BufferBoxMissing   = "nothing is mounted yet"
	BufferBoxInside    = "none: the folder is inside the container"
	BufferBoxReadOnly  = "tapeshelf cannot write to it"
	BufferBoxLost      = "does not answer"
	BufferBoxUnknown   = "not measured yet"
	BufferBoxWaiting   = "waits for its turn"
	BufferBoxMeasuring = "measuring, for about ten seconds"
	BufferBoxFailed    = "could not be measured; the log says why"
	BufferBoxNoRoom    = "too little room to measure it"

	BufferReady      = "The buffer is ready."
	BufferNotReady   = "The buffer cannot be used like this."
	BufferSlowDisk   = "This disk is too slow for a buffer, so the tape would stop for it. Take another one."
	BufferInTurns    = "This disk is too slow to be read and written at the same time. So tapeshelf fills the buffer and empties it in turns. The tape does not stop for that, but a job takes longer. With a faster disk, it would not."
	BufferSharesDisk = "Slow files are on the same disk, so tapeshelf does not use this buffer for them. Take another disk."
	BufferSmallDisk  = "This disk has too little room. Free some, or take another one."
	BufferIsShared   = "This is a folder of the network, so it can be as slow as the files. A disk in the computer is better."
	BufferIsNothing  = "Nothing is wrong: without a buffer, all files go to the tape directly."
)

func BufferBoxOwn(filesystem string) string {
	if filesystem == "" {
		return "mounted"
	}
	return "mounted, " + filesystem
}
func BufferBoxRoom(free, needed string) string { return free + ", " + needed + " needed" }

// BufferBoxBoth has the speeds from a test that does both at the same time.
func BufferBoxBoth(read, write string) string {
	return "reads " + read + " while it writes " + write
}
func BufferBoxNeeded(text, least string) string { return text + ", " + least + " needed" }

// The other folders.
const (
	BufferOthers    = "Your folders"
	BufferUnknown   = "nothing is known yet"
	BufferIsSteady  = "keeps the tape running"
	BufferIsUsed    = "goes through the buffer"
	BufferIsStop    = "stops the tape"
	BufferIsWould   = "would stop the tape"
	BufferNoUse     = "stops the tape, but a buffer would change little"
	BufferSaidNever = "You said never to ask."
)

func BufferSaidNotNow(until string) string {
	return "You said not now. Nobody asks until " + until + "."
}

// On Settings › Drives.
const (
	BufferLink   = "When the tape keeps stopping"
	BufferLinkIs = "A folder that is too slow for the drive makes the tape stop again and again. A buffer on a fast disk prevents that. tapeshelf asks when it would help, and the page has the steps."
	BufferOpen   = "Open the page about the buffer"
)

// In the setup, before the first tape.
func SetupAdviceBuffer(folder string) string { return folder + " is too slow for the drive" }

func SetupAdviceBufferIs(speed, least, tape, stops string) string {
	return "Its files come at " + speed + ", and the drive needs at least " + least + ". A full " + tape + " tape would stop about " + stops +
		", and each time wears the tape and the drive. A buffer on a fast disk prevents that. You can also set it up later, before you write from there."
}

const SetupAdviceBufferDo = "Show me how"

// BufferPlain is a text without the marks around paths, for a message.
func BufferPlain(text string) string { return strings.ReplaceAll(text, "`", "") }

// The messages.
func NoticeBuffers(n string) string       { return "The tape and " + n + ": news about the buffer" }
func NoticeBuffer(folder string) string   { return "The tape keeps stopping at files from " + folder }
func NoticeBufferOK(folder string) string { return "The tape keeps running with files from " + folder }

func NoticeBufferStops(job, stops, took string) string { return BufferOften(job, stops, took) + "." }
func NoticeBufferHelps(with, without string) string {
	return "That wears the tape and the drive. With a buffer on a fast disk, it would be about " + with + " for a full tape, not " + without + "."
}
func NoticeBufferNow(now, before string) string {
	return "It stops about " + now + " for a full tape now, not " + before + "."
}

const (
	NoticeBufferChange = "That wears the tape and the drive. There is a buffer, but it has to change."
	NoticeBufferHow    = "Nothing is lost, and the job goes on. The page has the steps."
)
