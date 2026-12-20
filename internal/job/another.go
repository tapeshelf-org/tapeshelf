package job

import (
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file is the only place that says what became of a tape that was in the drive when a job
// needed another one. Nothing else may call a tape a wrong one.

// Another fills in wait for a job that ejects a tape because it needs another one, and returns the
// beginning of what its step says. d is the drive with the tape, which can be the second one of the
// job. number is that of the tape in the library, or "". why says in whole sentences why it is not
// the right one.
//
// If a job has used the tape since it was inserted, nobody has done anything wrong, and the job only
// asks for its own tape. Call it before the tape is ejected.
func Another(d tape.Drive, wait *Wait, in *tape.Tape, number, why string) string {
	if drives.Used(d) {
		wait.OutTape, wait.OutNumber = in.KnownAs(), number
		return ""
	}
	return Useless(d, wait, in, number, why)
}

// Useless is like Another for a tape that the job cannot take as it is, such as one that is
// write-protected. The user has to read why, whoever has used the tape before.
func Useless(d tape.Drive, wait *Wait, in *tape.Tape, number, why string) string {
	wait.WrongTape, wait.WrongNumber = in.KnownAs(), number
	ejected := "It was ejected, and nothing was written to it."
	if drives.Used(d) {
		ejected = "It was ejected."
	}
	return strings.TrimSpace(why + " " + ejected)
}
