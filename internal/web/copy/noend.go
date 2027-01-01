package copy

// Words about a tape without an end of data, as after a power cut while it was written; see library.Tape.NoEndAt.
// Nothing makes it count again, so no text about it promises that of a check. None of them sends somebody to LTFS
// on another computer either, because what LTFS does to such a tape can make it unreadable.

// NoEnd is what is wrong with it, and comes before another sentence.
const NoEnd = "This tape has no end of data after a power cut"

const (
	CaseNoEnd = NoEnd + ", so its files do not count as archived, and no check can make it count again. " + noEndReads + " " + OtherNoRepair
	// CaseNoEndRetired is for one on which nothing has ever counted.
	CaseNoEndRetired = "Nobody needs this tape any more. It has no end of data after a power cut, so its cartridge can be used again only when it is erased."

	noEndReads = "tapeshelf writes nothing to it any more, but can still read what was on it at its last proper unmount."
	noEndNever = "It has no end of data after a power cut, so it never counts again, not even after a check."
)

// The page about a tape that is lost or damaged.
const (
	LostIsNoEndNote      = noEndNever + " Keep it until the volume is rebuilt, because tapeshelf can still read what was on it at its last proper unmount. A restore asks before it reads it, and only for what no other tape has. " + OtherNoRepair
	LostIsNoEndSnapshots = noEndNever + " " + noEndReads + " A restore asks before it reads it, and only for what no other tape has. " + OtherNoRepair
	LostIsLostNoEnd      = "It does not count as a copy, and it has no end of data after a power cut. If the tape turns up, mark it as found. It is marked as damaged then, and tapeshelf can read what only it has."
	LostKeepNoEndNote    = noEndNever + " If you keep it, it is marked as damaged, and a restore can read what only it has."

	// RebuildOldNoEnd is RebuildOldLost for it.
	RebuildOldNoEnd = "stays marked as lost. If you find it, it does not count again"
	// RebuildOlderNoEnd is RebuildOlderDamaged for it.
	RebuildOlderNoEnd = "Restore what only it has, to a folder of a collection, so that it goes on another tape. “Find and restore” asks before it reads a damaged tape."
)

// SnapshotsNoEnd is SnapshotsByHand for it.
func SnapshotsNoEnd(tape string) string {
	return "Keep the tape if you need what only " + tape + " has: a restore can bring back the snapshots that it had at its last proper unmount, after a question."
}

// SnapshotsTapeNoEnd is SnapshotsTapeDamaged for it.
const SnapshotsTapeNoEnd = NoEnd + ", and no check can make it count again. What other tapes have of its snapshots can still come back, and after a question what this one had at its last proper unmount."

// TapeFilesNoEnd is TapeFilesDamaged for it.
const TapeFilesNoEnd = NoEnd + ", so nothing on it counts, and no check can change that. What no other tape has can still be restored from it, after a question."

// RestoreNoEnd says how a restore reads such tapes, which are such as "T001 and T004".
func RestoreNoEnd(tapes string, one bool) string {
	if one {
		return tapes + " has no end of data after a power cut, so tapeshelf reads it without LTFS."
	}
	return tapes + " have no end of data after a power cut, so tapeshelf reads them without LTFS."
}

// The card on the pages Problems and Overview, and the message about it.

func ProblemNoEnd(tape string) string { return tape + " has no end of data" }

const (
	ProblemNoEndText     = "The power was gone while this tape was written, and now its end of data is missing."
	ProblemNoEndSafe     = "tapeshelf can still read what was on it at its last proper unmount, but nothing on it counts as archived any more. Nothing is written to this tape, and nothing repairs it."
	ProblemNoEndCounting = "tapeshelf is looking now where else its files are."
	ProblemNoEndNext     = "The next job of this collection writes the files that are on the NAS and on no other tape to another tape."
	ProblemNoEndSnapshot = "The snapshot chain of this tape has ended. The next snapshot begins a new one with a full copy of what the NAS has."
	ProblemNoEndRestore  = "Restore what exists nowhere else to a folder of a collection, so that it goes on another tape."
	ProblemNoEndNoRepair = "Do not repair this tape with ltfsck or another program, because that has made tapes unreadable."
	ProblemNoEndList     = "See the files"
)

// ProblemNoEndFiles says where the files are. all is such as "3 files", and the others such as "3", or "" for none.
// bytes are those of only, which is the number n.
func ProblemNoEndFiles(all, nas, tapes, only, bytes string, n int64) string {
	var has []string
	if nas != "" {
		has = append(has, nas+isAre(nas == "1")+"on the NAS")
	}
	if tapes != "" {
		has = append(has, tapes+isAre(tapes == "1")+"on another tape that counts")
	}
	if n > 0 {
		exist := " exist nowhere else"
		if n == 1 {
			exist = " exists nowhere else"
		}
		has = append(has, only+" ("+bytes+")"+exist)
	}
	return "Of " + all + " on it, " + And(has...) + "."
}

// ProblemNoEndNotSeen is about files of the number that the NAS has.
func ProblemNoEndNotSeen(files string) string {
	return "Since the catalog came back from the tapes, no scan has seen " + files + " of these on the NAS, so they may be only on this tape."
}

const ProblemNoEndUnknown = "The tape can also have files that the catalog does not know, so nobody can say whether they exist somewhere else."

// ProblemNoEndChoose is for more files than a link can select.
const ProblemNoEndChoose = "Choose what to restore"

func ProblemNoEndButton(files string) string { return "Restore " + files }

// NoticeNoEnd is the message. only is as for ProblemNoEndFiles.
func NoticeNoEnd(only string, oneOnly bool) string {
	text := ProblemNoEndText
	switch {
	case only == "":
		text += " tapeshelf cannot say yet whether everything on it exists somewhere else."
	case oneOnly:
		text += " " + only + " on it exists nowhere else."
	default:
		text += " " + only + " on it exist nowhere else."
	}
	return text + " tapeshelf can still restore from it. " + ProblemNoEndNoRepair
}
