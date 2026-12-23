package copy

// Words about a tape of which the catalog may not know everything; see library.Tape.Unlisted.

func UnlistedTitle(tape string) string { return "Nobody knows everything that is on " + tape }

func UnlistedNote(tape string) string {
	return tape + " can have files that the catalog does not know: the list of them was damaged, or nobody has read it. So nobody can say whether they exist somewhere else."
}

// UnlistedCheck is what somebody can do about it.
const UnlistedCheck = "A check reads these files and adds them to the catalog. Until then, the tape is neither copied nor moved."

// UnlistedNumbers is for a page that counts files.
const UnlistedNumbers = "The numbers here are only about the files that it knows."

func UnlistedCheckFirst(tape string) string { return "Check " + tape + " first" }

// UnlistedUnread is about a check that could not read all of these files.
const UnlistedUnread = "There are also files on the tape that the catalog does not know, and not all of them can be read. Nobody can say whether they exist somewhere else. Clean the drive and check the tape again. If that does not help, mark it as damaged and rebuild it: the new tape gets what can be read."
