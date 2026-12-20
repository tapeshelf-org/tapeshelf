package routes

import (
	"net/url"
	"strconv"
	"time"
)

// Jobs is the page with the queue.
func Jobs() string { return "/jobs" }

// JobHistory is the list of finished jobs. after is the cursor of a page, or empty for
// the newest ones.
func JobHistory(after string) string {
	if after == "" {
		return "/jobs/history"
	}
	return "/jobs/history?after=" + url.QueryEscape(after)
}

// Job is one job. The functions after it are what the buttons do with it.
func Job(id int64) string       { return "/jobs/" + strconv.FormatInt(id, 10) }
func JobPause(id int64) string  { return Job(id) + "/pause" }
func JobResume(id int64) string { return Job(id) + "/resume" }
func JobCancel(id int64) string { return Job(id) + "/cancel" }
func JobMove(id int64) string   { return Job(id) + "/move" }
func JobRunNow(id int64) string { return Job(id) + "/run-now" }

// JobLog is the page with what a job has noted, such as the names of files that it could not
// read.
func JobLog(id int64) string { return Job(id) + "/log" }

// JobInsertTape is the page for a job that waits for a tape.
func JobInsertTape(id int64) string { return Job(id) + "/insert-tape" }

// Problems are the jobs that have stopped with a question.
func Problems() string { return "/problems" }

// QueueJob adds a job of any kind. Only a restore is added like this; the buttons that
// belong to one collection, tape or drive have addresses of their own.
func QueueJob() string { return Jobs() }

// ProblemResolve is what the buttons of a problem do. The form has the action.
func ProblemResolve(id int64) string {
	return Problems() + "/" + strconv.FormatInt(id, 10) + "/resolve"
}

// JobSkip and JobSnooze are for a job that waits for somebody.
func JobSkip(id int64) string   { return Job(id) + "/skip" }
func JobSnooze(id int64) string { return Job(id) + "/snooze" }

// JobSnoozeFor is JobSnooze with the time for which the reminder is delayed.
func JobSnoozeFor(id int64, d time.Duration) string {
	return JobSnooze(id) + "?seconds=" + strconv.Itoa(int(d.Seconds()))
}

// DriveEject, DriveKeep and DriveClean are for a drive with a serial number.
func DriveEject(serial string) string { return drive(serial) + "/eject" }
func DriveKeep(serial string) string  { return drive(serial) + "/keep" }
func DriveClean(serial string) string { return drive(serial) + "/clean" }

// ScanConfirmDeleted says that the files of a folder were deleted on purpose.
func ScanConfirmDeleted() string { return "/scan/confirm-deleted" }
