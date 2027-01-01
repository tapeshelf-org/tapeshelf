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
const UnlistedUnread = unlistedNotAll + "If that does not help, rebuild it: the new tape gets what can be read. A tape that still counts has to be marked as damaged first."

// UnlistedUnreadAlone and UnlistedUnreadDamaged are UnlistedUnread for a tape in whose place no new one is made:
// an older copy, or a tape of snapshots. A restore reads a damaged tape only after a question, and a move never does,
// so it matters whether it still counts.
const (
	UnlistedUnreadAlone   = unlistedNotAll + "If that does not help, restore what only this tape has now, while it still counts, to a folder of a collection, so that it goes on another tape. Do that before you mark it as damaged: nothing makes a new tape in its place, no move reads a damaged tape, and a restore asks before it does. " + UnlistedYourself
	unlistedUnreadDamaged = unlistedNotAll + "If that does not help, restore what only this tape has, to a folder of a collection, so that it goes on another tape: nothing makes a new tape in its place. “Find and restore” asks before it reads a damaged tape. "
)

const (
	UnlistedUnreadDamaged = unlistedUnreadDamaged + UnlistedYourself
	UnlistedUnreadNoEnd   = unlistedUnreadDamaged + OtherNoRepair // for one without an end of data
)

// UnlistedYourself is about files that no restore can bring back.
const UnlistedYourself = "What the catalog does not know, you can only copy yourself. " + RecoveryWithoutNote

// RebuildOlder is about an older copy, which nothing rebuilds.
func RebuildOlder(tape string) string { return tape + " is not rebuilt" }

// RebuildOlderHas is about the files that only such a tape has.
func RebuildOlderHas(files string, one bool) string { return files + isAre(one) + "only on this tape." }

const (
	RebuildOlderRestore = "Restore what you need of that now, while the tape still counts, to a folder of a collection, so that it goes on another tape. Do that before you mark the tape as damaged: no move reads a damaged tape, and a restore asks before it does."
	RebuildOlderDamaged = "If a check reads all of it without an error, it counts again. If not, restore what only it has, to a folder of a collection, so that it goes on another tape. “Find and restore” asks before it reads a damaged tape. You can also read the tape without tapeshelf. " + RecoveryWithoutNote
)

const unlistedNotAll = "There are also files on the tape that the catalog does not know, and not all of them can be read. Nobody can say whether they exist somewhere else. Clean the drive and check the tape again. "

// TapesUnlisted marks such a tape in the list of the tapes.
const TapesUnlisted = "May have more files"

// What somebody can do about a tape that does not count. A check can add the files of a damaged one all the same.
const (
	UnlistedLost    = "If you find the tape, mark it as found, and then check it. The check reads these files and adds them to the catalog."
	UnlistedDamaged = "A rebuild copies only the files that the catalog knows. So check the tape first: the check reads the other files and adds them to the catalog, also if the tape stays marked as damaged. Then rebuild it."
	// UnlistedAlone is for a damaged tape in whose place no new one is made, and UnlistedAloneNoEnd for one that
	// has no end of data too.
	UnlistedAlone      = unlistedAlone + UnlistedYourself
	UnlistedAloneNoEnd = unlistedAlone + OtherNoRepair
	unlistedAlone      = "A check reads these files and adds them to the catalog, also if the tape stays marked as damaged. But this tape is not rebuilt, so restore then what only it has. “Find and restore” asks before it reads a damaged tape. "
	UnlistedReplaced   = "If you want to know, choose “" + TapeKeep + "”, and then check it. The check reads these files and adds them to the catalog."
	UnlistedRetired    = "tapeshelf does not read this tape any more, but you can. " + RecoveryWithoutNote
)

// GiveUpUnlistedAsk is the last question about a tape of which the catalog knows some files. lost has those that
// nothing else has, such as "3 files", or is "".
func GiveUpUnlistedAsk(tape, lost string) string {
	if lost != "" {
		lost = ", and with it " + lost + " that nothing else has"
	}
	return "Give up " + tape + lost + ", although nobody knows everything that is on it? Nothing can undo this."
}
