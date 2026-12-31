package copy

// What notifications say. app.Notices decides when each is sent. A title is read on a lock
// screen, so it says enough without the text.

func NoticeInsertTape(tape string) string { return "Insert " + tape }

// NoticeInsertBlank has a generation, such as "LTO-5", or "" if nobody knows it.
func NoticeInsertBlank(generation string) string {
	if generation == "" {
		return "Insert a blank tape"
	}
	return "Insert a blank " + generation + " tape"
}

func NoticeBecomes(tape string) string { return "It becomes " + tape + "." }
func NoticeWaits(job, title string) string {
	return "Job #" + job + ", “" + title + "”, waits for it."
}

// NoticeInto tells several drives apart.
func NoticeInto(drive, serial string) string {
	return "Put it into the drive " + drive + ", " + serial + "."
}

// A copy with two drives needs two tapes at once. title is one of the texts above.
func NoticeInsertAlso(title, tape string) string { return title + " and " + tape }

func NoticeWaitsForBoth(job, title string) string {
	return "Job #" + job + ", “" + title + "”, waits for both."
}

// NoticeTheBlank stands for a tape without a number in NoticeEachInto.
const NoticeTheBlank = "The blank tape"

// NoticeEachInto has two tapes, each with the model and the serial number of its drive.
func NoticeEachInto(tape, drive, serial, also, alsoDrive, alsoSerial string) string {
	return tape + " goes into the drive " + drive + ", " + serial + ", and " + also + " into the drive " + alsoDrive + ", " + alsoSerial + "."
}

// Several notices of one kind are one message. n is the number with its noun.
func NoticeTapes(n string) string { return n + " to insert" }

// NoticeTapesAnd is the title of several messages about tapes, when some of them ask to switch on
// computers instead: "2 tapes to insert, and switch on workshop". tapes or computers can be "".
func NoticeTapesAnd(tapes, computers string) string {
	switch {
	case computers == "":
		return NoticeTapes(tapes)
	case tapes == "":
		return ElsewhereNotice(computers)
	}
	return NoticeTapes(tapes) + ", and switch on " + computers
}
func NoticeProblems(n string) string { return n + " waiting for you" }
func NoticeFinished(n string) string { return n + " finished" }
func NoticeDueTapes(n string) string { return n + " due for a check or a copy" }

// Problems. The titles of most of them are those of the page Problems.
const (
	NoticeNotBlank    = "Your decision is needed: the tape in the drive has data on it"
	NoticeClean       = "Insert a cleaning cartridge"
	NoticeDriveAway   = "A job waits for the drive"
	NoticeUndecided   = "A job waits for your decision"
	NoticeBackups     = "The catalog has no new backup"
	NoticeBackupNever = "There was no backup yet."
)

func NoticeStopped(title string) string { return "Stopped: " + title }
func NoticeFailed(title string) string  { return "Failed: " + title }
func NoticeOfJob(job, title string) string {
	return "Job #" + job + ", “" + title + "”."
}
func NoticeBackupLast(at string) string { return "The last backup is from " + at + "." }

// A finished job.

func NoticeDone(title string) string { return "Finished: " + title }
func NoticeTook(job, duration string) string {
	return "Job #" + job + " took " + duration + "."
}

// NoticeOn has "T007 and T008".
func NoticeOn(tapes string) string { return "Tapes: " + tapes + "." }

const NoticeVerified = "Everything that was written was read back and compared."

// NoticeCompared is for a restore, which does not read back what it has written to the NAS.
const NoticeCompared = "Each restored file was compared with its checksum while it was read from the tape."

// A tape that has to be read back.

func NoticeCheck(tape string) string { return tape + " is due for a check" }

const NoticeSuspect = "Something went wrong with this tape, so the whole tape has to be read before you rely on it."

// NoticeCannotRead is added to these.
const NoticeCannotRead = "No drive here can read it, so the check needs another one."

// NoticeChecked has the name of the volume and a day.
func NoticeChecked(volume, day string) string {
	return volume + ". The whole tape was read the last time on " + day + "."
}
func NoticeNeverChecked(volume, day string) string {
	return volume + ". It was formatted on " + day + ", and the whole tape was not read since."
}

func NoticeCopy(copy, volume string) string { return "Copy " + copy + " of " + volume + " is missing" }

// NoticeCopyNeeds says what a copy waits for, also on the page Jobs.
func NoticeCopyNeeds(tape, reason, needed, free string) string {
	switch reason {
	case "blank_tape":
		return "The job that copies " + tape + " is added as soon as there is a blank tape that isn't planned for something else."
	case "no_drive":
		return "No drive here can read " + tape + " and write its copy. Both happen in the same drive."
	case "too_large":
		return tape + " has more on it than a new tape for the drive has room for, and a copy is always on one tape."
	case "staging":
		return "The staging folder must take everything that is on " + tape + ". It needs " + needed + " free and has " + free + "."
	}
	return ""
}

// NoticeChain is about the newest snapshot of a collection, which another chain does not have.
func NoticeChain(collection, copy string) string {
	return "The last snapshot of " + collection + " has no copy " + copy + " yet"
}

// NoticeChainNeeds says what that waits for. tape is where it goes, and place where this tape is,
// or is going. several means that the snapshot is on a chain of several tapes so far.
func NoticeChainNeeds(reason, tape, place string, travels, several bool) string {
	switch reason {
	case "blank_tape":
		return "The job that writes it is added as soon as there is a blank tape that isn't planned for something else."
	case "no_drive":
		return "No drive here can write a tape for it."
	case "too_large":
		return "A new tape for the drive has no room for a whole snapshot, and all that is written for one snapshot goes on one tape."
	case "away":
		only := "tape"
		if several {
			only = "chain"
		}
		return "It goes on " + tape + ", which is " + ChainAway(place, travels) + ". Bring this tape to the drive, and the job is added. Until then only one " + only + " has this snapshot."
	}
	return ""
}

// ChainAway says where the tape of a chain is: "at Family house".
func ChainAway(place string, travels bool) string {
	switch {
	case place == "":
		return "not at the drive"
	case travels:
		return "on the way to " + place
	}
	return "at " + place
}

// NoticeAway is about a tape that a job waits for.
func NoticeAway(tape, place string, travels bool) string {
	return tape + " is " + ChainAway(place, travels) + ", so bring it to the drive first."
}

// An exporter that did not answer a job. The text begins with the reason.

func NoticeExporters(n string) string         { return n + " failed" }
func NoticeExporter(collection string) string { return "The exporter of " + collection + " has failed" }

const NoticeExporterNever = "It has never given a summary, so new tapes get none. They are written all the same."

func NoticeExporterLast(at string) string {
	return "New tapes get the last good summary, from " + at + ". They are written all the same."
}

// A tape that tapeshelf has ejected by itself.
const (
	NoticeOutBlank    = "A blank tape is out of the drive"
	NoticeOutUnknown  = "A tape is out of the drive"
	NoticeOutWhy      = "No job needs it, so tapeshelf has ejected it."
	NoticeOutBlankPut = "Put it back with the other blank tapes."
	NoticeOutNoNumber = "It is not in the catalog."

	NoticeStuckBlank   = "A blank tape does not come out of the drive"
	NoticeStuckUnknown = "A tape does not come out of the drive"
	NoticeStuckWhy     = "No job needs it, but the drive did not give it out. Tapeshelf does not try it again. Press “Eject now”, or the button of the drive."
)

func NoticeEjects(n string) string   { return n + " that no job needs" }
func NoticeOut(tape string) string   { return tape + " is out of the drive" }
func NoticeStuck(tape string) string { return tape + " does not come out of the drive" }

// NoticeOutNamed has what the chip of the tape says.
func NoticeOutNamed(name string) string {
	return "It says “" + name + "”, and is not in the catalog."
}

// NoticeOutPut has the name of the volume, or "".
func NoticeOutPut(volume, tape string) string {
	text := "Put it into the case marked " + tape + "."
	if volume != "" {
		text = volume + ". " + text
	}
	return text
}
func NoticeOutBelongs(place string) string { return "It belongs at " + place + "." }

// NoticeOutOf tells several drives apart.
func NoticeOutOf(drive, serial string) string { return "The drive is " + drive + ", " + serial + "." }

// The weekly summary has a line for each of these.
const (
	NoticeWeekly        = "Your tape archive this week"
	NoticeWaitingNone   = "Nothing waits to be written."
	NoticeBlankUnknown  = "Nobody has counted the blank tapes."
	NoticeProblemsNone  = "No problem is open."
	NoticeWeeklyNothing = "nothing"
)

// NoticeWaitingUnknown takes the place of NoticeWaitingNone while a folder was not scanned, and
// NoticeUnscanned stands behind an amount.
const (
	NoticeWaitingUnknown = "Some folders were not scanned yet, so nobody knows whether anything waits to be written."
	NoticeUnscanned      = "Some folders were not scanned yet."
)

// NoticeWritten is "Written since Dec 7: 1.2 TB on T007 and T008."
func NoticeWritten(day, size, tapes string) string {
	text := "Written since " + day + ": " + size
	if tapes != "" {
		text += " on " + tapes
	}
	return text + "."
}
func NoticeWaiting(size, collections string) string {
	return "Waiting to be written: " + size + " in " + collections + "."
}

// NoticeChoice has "2 new items, 38 GB".
func NoticeChoice(collection, items string) string {
	return collection + " waits for your choice: " + items + "."
}

// NoticeBlank has "3 blank tapes", and how many of them are needed and missing, or "".
func NoticeBlank(left, needed, buy string) string {
	text := left + " left"
	if needed != "" {
		text += ", " + needed + " needed"
	}
	if buy != "" {
		text += ". Buy " + buy + " more"
	}
	return text + "."
}
func NoticeDue(tapes string) string { return "Due for a check: " + tapes + "." }
func NoticeOpen(n string) string    { return n + " waiting for you." }
