package routes

import (
	"net/url"
	"strconv"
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

// JobInsertTape is the page for a job that waits for a tape.
func JobInsertTape(id int64) string { return Job(id) + "/insert-tape" }

// Problems are the jobs that have stopped with a question.
func Problems() string { return "/problems" }
