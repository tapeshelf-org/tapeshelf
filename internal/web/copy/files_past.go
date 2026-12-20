package copy

// The page Find and restore with the folders as a snapshot has them.
const (
	RestoreTime         = "As of"
	RestoreLastVersions = "Now, the last versions"
	RestoreShow         = "Show"
	RestoreNow          = "Back to now"
	RestorePastText     = "What you tick comes back as it was then, and not as it is now. Nothing on the NAS is changed."
	RestoreDropped      = "Nothing is selected any more, because the selection was of another time."
	RestoreNoNext       = "This is the newest snapshot, so nothing was deleted or replaced after it yet. Choose an earlier one."
	RestoreNotThen      = "not in this snapshot, so nothing comes back"
	RestoreWasLeftOut   = "changed while it was read or could not be read, so the snapshot does not have it"
	RestoreSameAgain    = "on the NAS again, with the same content"
	RestoreOtherNow     = "the NAS has another file there now"
	RestoreChangedSince = "changed since then"

	RestoreOnlyAll     = "All files it had"
	RestoreOnlyLeftOut = "Files it does not have"
)

// RestorePast is the title of the box that says of which time the page is.
func RestorePast(collection, day string) string {
	return "This is the past: " + collection + " on " + day
}

// RestoreNearest says that the address has a time without a snapshot.
func RestoreNearest(at string) string {
	return "Nothing was taken at " + at + ". This is the last snapshot before it."
}
func RestoreNoDate(text string) string { return "“" + text + "” is no time." }

// The parts of a snapshot, next to their numbers. The day is that of the snapshot with which this
// one is compared.
func RestoreOnlyNew(since string) string     { return "New since " + since }
func RestoreOnlyChanged(since string) string { return "Changed since " + since }
func RestoreOnlyDeleted(by string) string    { return "Deleted by " + by }
func RestoreOnlyReplaced(by string) string   { return "Replaced by " + by }

// RestoreTitleOf is the heading of the list of a part, and what that means. before, at and next are
// the days of the snapshots, and "" for one that does not exist.
func RestoreTitleOf(only, files string, one bool, before, at, next string) (title, text string) {
	noun, was, had := files+" files", "were", "had"
	if one {
		noun, was, had = files+" file", "was", "had"
	}
	switch only {
	case "new":
		if before == "" {
			return noun + " " + was + " in the first snapshot", ""
		}
		return noun + " " + was + " new on " + at, "The snapshot before, of " + before + ", does not have them."
	case "changed":
		return noun + " " + had + " changed by " + at, "The snapshot before, of " + before + ", has them with another content."
	case "deleted":
		return noun + " " + was + " deleted by " + next, "The snapshot of " + at + " has them, and the next one does not."
	case "replaced":
		return noun + " " + was + " replaced by " + next, "This is how they were on " + at + ", before they changed."
	case "left_out":
		return noun + " " + was + " left out on " + at, "They were there, but changed while they were read or could not be read."
	}
	return noun + " on " + at, ""
}

// RestorePart counts the files of a part: "6 deleted files".
func RestorePart(files, only string, one bool) string {
	noun := " files"
	if one {
		noun = " file"
	}
	switch only {
	case "":
		return files + noun
	case "left_out":
		return files + noun + " left out"
	}
	return files + " " + only + noun
}

func RestoreSelectAll(files string, one bool) string {
	if one {
		return "Select it"
	}
	return "Select all " + files
}
func RestoreButtonAsOf(day string) string { return "Restore as of " + day }

// RestoreJump leads from the list to the restore on a small screen. files is "2 files".
func RestoreJump(files string) string { return files + " selected · go to the restore" }
