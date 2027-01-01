package copy

import "strings"

// The page Jobs.
const (
	JobsIntro = "Buttons on Overview and Collections add jobs here. Each drive runs one at a time; when the next one needs a different tape, tapeshelf waits and tells you which one to insert."

	JobsUnderWay    = "Under way" // read out by screen readers
	JobsNone        = "Nothing is running"
	JobsNoneNote    = "The next job in the queue starts by itself as soon as a drive is free."
	JobsQueue       = "Queue"
	JobsQueueNote   = "runs in this order; you get a notification whenever a different tape is needed"
	JobsQueueEmpty  = "The queue is empty."
	JobsDone        = "Done"
	JobsDoneNote    = "last 30 days"
	JobsDoneNone    = "No job has finished in the last 30 days."
	JobsHistory     = "Finished jobs"
	JobLog          = "What happened"
	JobLogEmpty     = "Nothing was noted."
	JobsHistoryNote = "The newest are first."
	JobsHistoryNone = "No job has finished yet."
	JobsOlder       = "Older jobs"
	JobsAllFinished = "All finished jobs"
)

// The columns of the history.
const (
	JobWhen   = "When"
	JobName   = "Job"
	JobWhat   = "What"
	JobResult = "Result"
)

// What a running job is doing in its step, for the pages that do not list the steps. See jobs.Work.
const (
	JobAsking      = "Asking the exporter"
	JobPreparing   = "Preparing"
	JobFormatting  = "Formatting"
	JobReading     = "Reading"
	JobWriting     = "Writing"
	JobReadingBack = "Reading back"
	JobFinishing   = "Finishing"
	JobCleaning    = "Cleaning"
)

// While files are collected before the tape starts, see JobStartsIn.
const (
	JobCollecting = "Collecting files"
	JobDriveWaits = "Waits on purpose" // the drive
)

// JobNow is "Writing now".
func JobNow(work string) string { return work + " now" }

// JobAt adds how much of the step is done: "Writing now · 62%".
func JobAt(state, percent string) string { return state + " · " + percent }

// The states of a job.
const (
	JobRunning         = "Running"
	JobPausing         = "Pausing"
	JobCancelling      = "Cancelling"
	JobPaused          = "Paused"
	JobStopped         = "Stopped with a problem"
	JobWaitsForTape    = "Waiting for a tape"
	JobWaitsForDrive   = "Waiting for the drive"
	JobWaitsForSource  = "Waiting for a folder"
	JobWaitsForClean   = "Waiting for a cleaning"
	JobWaitsForAnswer  = "Waiting for your decision"
	JobContinues       = "continues next"
	JobScheduled       = "scheduled"
	JobResultVerified  = "✓ verified"
	JobResultDone      = "✓ done"
	JobResultHealthy   = "✓ healthy"
	JobResultBadTape   = "✕ not healthy"
	JobResultBadDrive  = "✕ not all readable"
	JobResultLate      = "↻ finished late"
	JobResultFailed    = "✕ failed"
	JobResultCancelled = "cancelled"
)

// JobNextWith marks the first job in the queue, with the tapes that it needs, if any.
func JobNextWith(tapes string) string {
	if tapes == "" {
		return "next"
	}
	return "next · " + tapes
}

// JobNeedsBlank is the tape that somebody has to insert for a job, after the original of a copy.
func JobNeedsBlank(original string) string {
	if original == "" {
		return "blank tape"
	}
	return original + " + blank tape"
}

// What the user has to do while a job waits, if the job itself does not say more.
const (
	JobInsertOwnTape = "Insert the tape of this job."
	JobConnectDrive  = "The drive does not answer. The job goes on by itself when it is back."
	JobFindSource    = "A folder on the NAS cannot be read. The job goes on by itself when it is back."
	JobCleanDrive    = "Insert a cleaning cartridge. The job goes on by itself after it."
	JobDecide        = "The job cannot decide by itself how to go on."
	JobAnswered      = "Your answer has arrived. The job goes on in a moment."
)

// JobInsertTape has the number of a tape.
func JobInsertTape(tape string) string { return "Insert " + tape + "." }

// JobInsertBlank has a generation, such as "LTO-5".
func JobInsertBlank(generation string) string { return "Insert a blank " + generation + " tape." }

// The line below the steps.
const (
	JobPausesSoon = "It pauses after the current file. Until then, the drive stays busy."
	JobEndsSoon   = "It ends as soon as the drive can stop."
	JobHoldsDrive = "The drive is kept for this job, so no other job starts on it."
	JobHoldsBoth  = "Both drives are kept for this job, so no other job starts on them."
	JobLeftDrive  = "Other jobs may use the drive in the meantime."
)

// JobWaitsForSecond is for a job with two drives of which the one that reads is gone.
func JobWaitsForSecond(serial string) string {
	return "The drive " + serial + " does not answer. It reads the tape that is copied. The job goes on by itself when it is back."
}

// JobNoTapeChange stands before JobDoneIn.
const JobNoTapeChange = "No tape change needed."

// JobDoneIn has a time such as "about 15 min". readBack means that the job has to read back then
// what it has written, and told that somebody gets a message when it is done.
func JobDoneIn(about string, readBack, told bool) string {
	text := "Done in " + about
	if readBack {
		text += " with read-back"
	}
	if told {
		text += "; you get a notification"
	}
	return text + "."
}

// JobTapeDoneIn is for a job with several tapes.
func JobTapeDoneIn(about string) string { return "Done with this tape in " + about + "." }

func JobStarted(at string) string    { return "Started " + at + "." }
func JobWaitsSince(at string) string { return "Waiting since " + at + "." }
func JobRemindsAt(at string) string  { return "You will be reminded on " + at + "." }

// The buttons.
const (
	JobPause       = "Pause after this file"
	JobPauseBusy   = "Pausing…"
	JobKeepRunning = "Keep running"
	JobResume      = "Resume"
	JobCancel      = "Cancel job"
	JobCancelBusy  = "Cancelling…"
	JobMoveUp      = "Move up"
	JobMoveDown    = "Move down"
	JobRemove      = "Remove"
	JobRunNow      = "Run now"
)

// JobCancelAsk is the question before a job is cancelled.
func JobCancelAsk(title string) string {
	return "Cancel “" + title + "”? A cancelled job cannot go on later."
}

// JobMeta is the number of a job with where it runs: "job #57 · T008".
func JobMeta(number string, where ...string) string {
	return strings.Join(append([]string{"job #" + number}, where...), " · ")
}

// JobTapeOf says how far a job is that writes several tapes.
func JobTapeOf(n, of string) string { return "tape " + n + " of " + of }

// JobOnDrive tells two drives apart by their serial number.
func JobOnDrive(serial string) string { return "drive " + serial }

// JobOnDrives is for a job with two drives. reads is the one that only reads.
func JobOnDrives(serial, reads string) string {
	return "drive " + serial + ", and " + reads + " reads for it"
}

// JobPlace is an entry of the queue with its position.
func JobPlace(position, title string) string { return position + " · " + title }

func JobRateFromNAS(rate string) string  { return rate + " from the NAS" }
func JobLeft(about string) string        { return about + " left" }
func JobThenReadBack(left string) string { return left + ", then read-back" }
func JobTook(duration string) string     { return "took " + duration }

const JobAutomatic = "added by itself"

func JobAddedBy(name string) string { return "added by " + name }

// JobInsertIn says what to insert for a job in the queue: the tape with the number tape if that
// is not "", and then a blank one if blank is true, which gets the number becomes. about is when,
// such as "about 15 min", or "". both means that two drives need them at the same time.
func JobInsertIn(tape string, blank bool, becomes, about string, both bool) string {
	text := "insert "
	if about != "" {
		text = "in " + about + ", insert "
	}
	text += tape
	if blank {
		switch {
		case both:
			text += " and "
		case tape != "":
			text += ", then "
		}
		text += "a blank tape"
		if becomes != "" {
			text += ", which becomes " + becomes
		}
	}
	return text
}

// JobPlusReadBack is how long a job writes.
func JobPlusReadBack(about string) string { return about + " plus read-back" }

// JobWillNeed is about a job that begins on a later day.
func JobWillNeed(tapes string) string { return "it will ask for " + tapes }

const JobDetails = "Details"

// JobLastOf is about a finished job that has written several tapes. last is what it says about
// the last one.
func JobLastOf(tapes, last string) string { return tapes + " tapes. The last one: " + last }

// JobNotBegun is about a job that was cancelled before its first step.
const JobNotBegun = "It had not begun."

// JobCameTo says how far a cancelled job has come: to the step with this title, such as "Write to
// T010". amount is what the step has moved, such as "60 of 96 GB", and tape such as "tape 2 of 3".
// Both can be "".
func JobCameTo(step, amount, tape string) string {
	text := "It came to the step “" + step + "”"
	if amount != "" {
		text += ", " + amount
	}
	if tape != "" {
		text += ", for " + tape
	}
	return text + "."
}

// JobTapeBefore has what such a job says about the last tape that is done.
func JobTapeBefore(result string) string { return "The tape before: " + result }

// What has held up a job. JobLate puts it between two times.
const (
	JobLatePower = "the power was gone"
	JobLateTape  = "the drive could not use a blank tape"
	JobLateOther = "something was in the way"
)

// JobLateDrive has the same numbers as ProblemDriveGone.
func JobLateDrive(times, ended int) string {
	switch {
	case ended == 0:
		return "the drive was gone"
	case ended == times:
		return "LTFS ended several times"
	}
	return "the drive was gone, and LTFS ended"
}
func JobLateSource(folder string) string   { return folder + " could not be reached" }
func JobLateWrite(tape string) string      { return "the drive could not write on " + tape + " any more" }
func JobLateUnreadable(tape string) string { return tape + " could not be read" }
func JobLateOnlyCopy(tape string) string   { return "the question whether it may add to " + tape }
func JobLateTooSmall(tape string) string   { return "nothing fitted on " + tape }
func JobLateVerify(tape string) string     { return tape + " did not keep what was written" }

// JobLate has the time when a job was held up, why, and when that was over.
func JobLate(from, why, until string) string {
	if from == until {
		return "Held up on " + from + ": " + why + "."
	}
	return "Held up on " + from + ": " + why + ". That was over on " + until + "."
}

// JobProgress names the bar for screen readers.
func JobProgress(title string) string { return "Progress of " + title }

// JobStatus is read out by screen readers when a state changes.
func JobStatus(title, state string) string { return title + ": " + state + "." }

// The steps of a job.
const (
	JobSummary  = "Summary"
	JobPrepare  = "Look for changes"
	JobPlan     = "Plan"
	JobFormat   = "Format the tape"
	JobRead     = "Read from the tape"
	JobWrite    = "Write to the tape"
	JobVerify   = "Read back and compare sha256"
	JobParts    = "Check files that were in parts" // of a restore: it reads back no others
	JobDescribe = "Update catalog and /_tapeshelf/"
	JobFinalize = "Finish"
	JobClean    = "Clean the drive"
)

// What the last steps of a job that writes are going to do.
const (
	JobVerifyNote   = "Every new file is read again from the tape"
	JobFinalizeNote = "Manifest and catalog copy on the tape, catalog backup on the NAS"
)

// JobAfterSummary is when a job begins to write while it asks the exporter.
const JobAfterSummary = "Starts as soon as the exporter has answered, or its time is up"

// JobNothingWritten has the amount that a job is going to write.
func JobNothingWritten(size string) string { return "nothing is written yet · " + size + " to write" }

func JobWriteTo(tape string) string { return "Write to " + tape }

// The drives.
const (
	JobDrive      = "Drive"
	JobDriveNone  = "No drive is connected."
	JobDriveEmpty = "No tape is in the drive"
	// JobDriveMoving is what a busy drive has while nobody knows its tape yet: a real one needs up
	// to a minute to load a tape and read what is on it, also after a start of tapeshelf.
	JobDriveMoving   = "It loads or ejects a tape, or looks at what is on it"
	JobDriveBlank    = "Blank tape"
	JobDriveNewTape  = "A new tape"
	JobDriveForeign  = "A tape that is not in the catalog"
	JobDriveIdle     = "Idle"
	JobDriveBusy     = "Busy"
	JobDriveCleaning = "Needs cleaning"
	JobDriveCleans   = "Cleaning now"
	JobDriveNew      = "New"
	JobDriveReplaced = "Not in use"
	JobDriveGone     = "Not connected"
)

// What becomes of the tape in a drive if tapeshelf ejects tapes by itself.
const (
	DriveKept  = "Stays in until you eject it."
	DriveStuck = "No job needs this tape, but the drive did not give it out. Eject it yourself."
)

// DriveLeaves has a time such as "at 21:54" or "on Dec 19, 02:10".
func DriveLeaves(at string) string { return "Comes out " + at + ", because no job needs it." }

// A drive that measures a new LTO-9 tape before its first use. Nobody knows how far it is.
const DriveCalibrating = "Calibrating a new tape"

// DriveCalibrates has a generation, two times, such as "about 40 min" and "2 h", and when
// tapeshelf has noticed it first.
func DriveCalibrates(generation, usual, longest, since string) string {
	return "The drive has been measuring this new " + generation + " tape since " + since + ". That is normal and happens once for each new tape. It usually takes " +
		usual + ", and can take up to " + longest + ". Leave the tape in and the drive on, or it begins again."
}

// JobDriveName is "HP Ultrium 3000 · LTO-5".
func JobDriveName(model, generation string) string { return model + " · " + generation }

// JobDriveJob is the job that uses a drive, or keeps it while it is paused or waits.
func JobDriveJob(number string) string { return "job #" + number }

// JobRoom is how much more a tape takes.
func JobRoom(size string) string { return size + " free" }

// JobRoomAround is the room on a tape that a job writes to: before it began, and when it is done.
func JobRoomAround(before, after string) string {
	return before + " free before this job, " + after + " after"
}

// JobDriveOn names the computer of a drive that is in another one than tapeshelf.
func JobDriveOn(model, computer string) string { return model + " in " + computer }

// JobDriveComputerOff is a drive whose computer is not connected.
const JobDriveComputerOff = "The computer is off. Its drive comes back when it is on."

// The number of blank tapes, on Tapes, Jobs and the plan of the setup.
const (
	BlankTapes         = "Blank tapes you have"
	BlankTapesNone     = "–"
	BlankTapesMore     = "One more"
	BlankTapesFewer    = "One fewer"
	JobsBlankUncounted = "Nobody has counted them yet. Type how many you have."
	BlankTapesHint     = "tapeshelf takes off each one that it writes to."
	JobsBlankUnplanned = "None of them is planned."
)

// JobsBlankCount is the button next to what waits for a blank tape. It leads to the box.
func JobsBlankCount(n string) string { return "Blank tapes: " + n }

// JobsBlankPlannedFor has the numbers that the tapes get.
func JobsBlankPlannedFor(tapes []string) string { return "Planned for " + and(tapes) + "." }

// JobsBlankPlanned is for jobs that need more tapes than have a number yet.
func JobsBlankPlanned(n string, one bool) string {
	if one {
		return "1 is planned for the queue."
	}
	return n + " are planned for the queue."
}

// JobsBlankQueue is for a queue that needs more tapes than there are.
func JobsBlankQueue(n string) string { return "The queue needs " + n + "." }

// JobsBlankNeeded is for tapes that nobody has counted.
func JobsBlankNeeded(tapes string) string { return "What waits needs " + tapes + "." }

func JobsBlankInDrive(n string, one bool) string {
	if one {
		return "1 is in a drive, which the number does not have."
	}
	return n + " are in drives, which the number does not have."
}

// JobsBlankBuy says what the tapes to buy are for, if that is a single thing.
func JobsBlankBuy(n, what string) string {
	if what == "" {
		return "Buy " + n + " more for everything that waits."
	}
	return "Buy " + n + " more " + what + "."
}

const JobsBlankToSpare = "to have one to spare"

func JobsBlankForCopy(copy, volume string) string { return "for copy " + copy + " of " + volume }

// The box about notifications.
const (
	JobsNotify       = "Notifications"
	JobsNotifyNone   = "Nobody gets a message when a job needs a tape."
	JobsNotifyChange = "Change in Settings"
)

// JobsNotifyChannel names a channel, which is a notify.Channel.
func JobsNotifyChannel(channel string) string {
	switch channel {
	case "ntfy":
		return "Phone via ntfy"
	case "email":
		return "Email"
	}
	return "Other services"
}

// JobsNotifyEvent has a config.NotifyEvent.
func JobsNotifyEvent(event string) string {
	switch event {
	case "tape_needed":
		return "tape changes"
	case "problem":
		return "problems"
	case "job_finished":
		return "finished jobs"
	case "check_or_copy_due":
		return "checks and copies that are due"
	case "exporter_failed":
		return "exporters that have failed"
	case "tape_ejected":
		return "tapes that came out"
	case "buffer_needed":
		return "folders that make the tape stop"
	case "weekly_summary":
		return "weekly summary"
	}
	return event
}

// JobsNotifyWhat is everything that a channel gets.
func JobsNotifyWhat(events []string) string { return strings.Join(events, ", ") }
