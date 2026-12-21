package job

import (
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file is the only place that says what became of a tape that was in the drive when a job
// needed another one. Nothing else may call a tape a wrong one.

// Another fills in wait for a job that needs another tape than the one in the drive, and returns the
// beginning of what its step says. d is the drive with the tape, which can be the second one of the
// job. number is that of the tape in the library, or "". why says in whole sentences why it is not
// the right one. Call it before the tape is ejected, and eject it with Outcome.Eject.
//
// If a job has used the tape since it was inserted, nobody has done anything wrong, and the job only
// asks for its own tape. Otherwise somebody has inserted it. A tape of the catalog then stays in the
// drive, untouched, until somebody ejects it: the page "Insert a tape" names it and has "Eject now"
// (the decision of the owner of 2026-12-21). Any other tape is ejected.
func Another(d tape.Drive, wait *Wait, in *tape.Tape, number, why string) string {
	if drives.Used(d) {
		wait.OutTape, wait.OutNumber = in.KnownAs(), number
		return ""
	}
	if number != "" && number != wait.Tape && in.Cartridge != "" {
		wait.WrongTape, wait.WrongNumber, wait.Kept = in.KnownAs(), number, keptAs(in)
		return strings.TrimSpace(why + " It was left in the drive, and nothing was written to it.")
	}
	return Useless(d, wait, in, number, why)
}

// keptAs is what Wait.Kept says about a tape.
func keptAs(t *tape.Tape) string { return t.Cartridge + " " + t.Volume.UUID }

// keeps reports whether the tape in a drive is the one that a job has left there.
func keeps(w *Wait, status tape.Status) bool {
	return w != nil && w.Kept != "" && status.Tape != nil && keptAs(status.Tape) == w.Kept
}

// Useless is like Another for a tape that the job cannot take as it is, such as one that is
// write-protected. The user has to read why, whoever has used the tape before. It is always
// ejected.
func Useless(d tape.Drive, wait *Wait, in *tape.Tape, number, why string) string {
	wait.WrongTape, wait.WrongNumber = in.KnownAs(), number
	ejected := "It was ejected, and nothing was written to it."
	if drives.Used(d) {
		ejected = "It was ejected."
	}
	return strings.TrimSpace(why + " " + ejected)
}
