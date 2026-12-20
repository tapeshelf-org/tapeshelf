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
	JobResultChecked   = "finished"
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
	JobLeftDrive  = "Other jobs may use the drive in the meantime."
)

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

// JobPlace is an entry of the queue with its position.
func JobPlace(position, title string) string { return position + " · " + title }

func JobRateFromNAS(rate string) string { return rate + " from the NAS" }
func JobLeft(about string) string       { return about + " left" }
func JobTook(duration string) string    { return "took " + duration }

const JobAutomatic = "added by itself"

func JobAddedBy(name string) string { return "added by " + name }

// JobProgress names the bar for screen readers.
func JobProgress(title string) string { return "Progress of " + title }

// JobStatus is read out by screen readers when a state changes.
func JobStatus(title, state string) string { return title + ": " + state + "." }

// The steps of a job.
const (
	JobSummary  = "Summary"
	JobPlan     = "Plan"
	JobFormat   = "Format the tape"
	JobRead     = "Read from the tape"
	JobWrite    = "Write to the tape"
	JobVerify   = "Read back and compare sha256"
	JobFinalize = "Finish"
	JobClean    = "Clean the drive"
)

// JobAfterSummary is when a job begins to write while it asks the exporter.
const JobAfterSummary = "Starts as soon as the exporter has answered, or its time is up"

// JobNothingWritten has the amount that a job is going to write.
func JobNothingWritten(size string) string { return "nothing is written yet · " + size + " to write" }

func JobWriteTo(tape string) string { return "Write to " + tape }

// The drives.
const (
	JobDrive         = "Drive"
	JobDriveNone     = "No drive is connected."
	JobDriveEmpty    = "No tape is in the drive"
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

// A drive that measures a new LTO-9 tape before its first use. Nobody knows how far it is.
const DriveCalibrating = "Calibrating a new tape"

// DriveCalibrates has a generation, two times, such as "about 40 min" and "2 h", and when
// tapeshelf has noticed it first.
func DriveCalibrates(generation, usual, longest, since string) string {
	return "The drive has been measuring this new " + generation + " tape since " + since + ". That is normal and happens once for each new tape. It usually takes " +
		usual + ", and can take up to " + longest + ". Leave the tape in and the drive on, or it begins again."
}

func JobDriveModel(generation, model string) string { return generation + " · " + model }

// JobDriveKept is about a drive whose job is paused or waits.
func JobDriveKept(job string) string { return "kept for job #" + job }

func JobDriveUsed(number string) string { return "used by job #" + number }
