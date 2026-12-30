package copy

import "strings"

// What a job that writes a tape says about the way of the files: what waits in the spool of a drive on
// another computer or in /staging, and what is on the tape. The largest text says what happens next.

// JobStartsIn is what happens next while files are collected. about is such as "about 7 min". again means
// that the tape has run before.
func JobStartsIn(about string, again bool) string {
	if about == "" {
		return jobTape(again) + " in a moment"
	}
	return jobTape(again) + " in " + about
}

// JobStartsWith is for a speed that nobody knows: size is how much has to wait.
func JobStartsWith(size string, again bool) string {
	return jobTape(again) + " when " + size + " wait for it"
}

func jobTape(again bool) string {
	if again {
		return "The tape goes on"
	}
	return "The tape starts"
}

// JobCollectsFirst is for the time in which nobody knows when the tape starts.
func JobCollectsFirst(again bool) string {
	if again {
		return "Files are collected again before the tape goes on"
	}
	return "Files are collected before the tape starts"
}

// Why the tape does not run. The first sentence is the most important one: nothing is wrong.
const (
	jobOnPurpose = "The drive stands still on purpose. "

	JobStartNotKnown = "When it does is not known yet."
)

// JobWhyCollect explains the first wait. nas means that the files come from there, and all that the tape
// waits for everything. full means that it waits for a full buffer, so there may be more waits.
func JobWhyCollect(nas, all, full bool) string {
	from := "Files come more slowly than it writes, "
	if nas {
		from = "Files come from the NAS more slowly than it writes, "
	}
	switch {
	case all:
		return jobOnPurpose + from + "so tapeshelf collects all of them first. Then the tape runs without stopping."
	case full:
		return jobOnPurpose + from + "so tapeshelf fills the buffer first. Then the tape runs for a long time without stopping."
	}
	return jobOnPurpose + from + "so tapeshelf collects some first. Then the tape runs without stopping."
}

// JobWhyAgain explains each other wait. full means that the tape waits for a full buffer.
func JobWhyAgain(full bool) string {
	until := "until enough files are here"
	if full {
		until = "until it is full again"
	}
	return "The buffer was empty, so the drive waits " + until + ". That is on purpose: one long stop is better for the tape than many short ones."
}

// JobOnTapeNow and JobCompared have a percentage and what JobLeft returns, or "".
func JobOnTapeNow(percent, left string) string { return withLeft(percent+" on tape", left) }
func JobCompared(percent, left string) string  { return withLeft(percent+" compared", left) }

func withLeft(text, left string) string {
	if left == "" {
		return text
	}
	return text + ", " + left
}

const JobWhyCompare = "The files are on the tape. Now each of them is read from it again and compared."

// JobToTape has the speed of the tape.
func JobToTape(rate string) string { return rate + " to the tape." }

// JobEnough and JobNotEnough say whether the tape has to stop once more. where is such as "on workshop".
func JobEnough(where string) string {
	return "What waits " + where + " is enough to the end, so the tape does not have to stop."
}

const JobNotEnough = "Files arrive more slowly than the tape takes them. When none wait any more, the tape stops until enough have come."

// The names of the bars. where is JobThere or JobInStaging.
func JobCollected(where string) string { return "Collected " + where }
func JobBuffer(where string) string    { return "Buffer " + where }
func JobThere(computer string) string  { return "on " + computer }

const JobInStaging = "in /staging"

func JobOnTape(tape string) string {
	if tape == "" {
		return "On tape"
	}
	return "On tape " + tape
}

func JobReadFrom(tape string) string {
	if tape == "" {
		return "Read back"
	}
	return "Read back from " + tape
}

// The numbers of the bars.
func JobWaitForTape(size string) string  { return size + " wait for the tape" }
func JobBufferFull(amount string) string { return amount + " full" }
func JobDoneAt(about string) string      { return "done " + about }

// JobMark is the text at the place of the bar at which the tape starts. about is such as "about 21:17",
// or "".
func JobMark(about string, again bool) string {
	text := "tape starts"
	if again {
		text = "tape goes on"
	}
	if about == "" {
		return text + " here"
	}
	return text + ", " + about
}

// Nothing arrives.
const JobWaitsForFiles = "Waiting for files"

func JobQuietFor(duration string) string { return "Nothing has arrived for " + duration }

// JobQuietSince has a time such as "at 21:14" or "on Dec 17, 21:14".
func JobQuietSince(at string) string {
	at = strings.TrimPrefix(strings.TrimPrefix(at, "at "), "on ")
	return "Nothing has arrived since " + at
}

const JobWhyQuiet = "The NAS does not answer. The job goes on by itself as soon as files come again."

// JobStops says how often the tape has waited for files.
func JobStops(n int, times string) string {
	if n == 1 {
		return "The tape has stopped once."
	}
	return "The tape has stopped " + times + "."
}

// JobCollectStep is the title of the step that writes while files are collected.
func JobCollectStep(tape string) string {
	if tape == "" {
		return "Collect files, then write to the tape"
	}
	return "Collect files, then write to " + tape
}

// JobDriveWaitsFor is below the drive that waits on purpose. about is such as "about 21:17", or "".
func JobDriveWaitsFor(about string) string {
	if about == "" {
		return "It writes when enough files are here."
	}
	return "Writes from " + about + ", when enough files are here."
}
