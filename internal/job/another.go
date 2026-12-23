package job

import (
	"maps"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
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

// seat is a drive as a job sees it that has left a wrong tape in one.
type seat struct {
	job   int64
	drive string
}

// lookForEmpty remembers for each job that has left a wrong tape in a drive that this drive is empty now.
// The same tape can come back then, because somebody has decided something about it. Every worker does it
// for its own drive before anything else, because the job may not be able to go on for other reasons
// while the tape is outside. It also forgets the jobs that do not wait like that any more.
func (w *worker) lookForEmpty(jobs []*gen.Job) {
	left := map[int64]bool{}
	for _, j := range jobs {
		if wait := waitOf(j); State(j.State) == Waiting && wait != nil && wait.Kept != "" {
			left[j.ID] = true
		}
	}
	empty := false
	if len(left) > 0 {
		status, err := w.drives.Status(w.serial)
		empty = err == nil && status.Tape == nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	maps.DeleteFunc(w.emptied, func(s seat, _ bool) bool { return s.drive == w.serial && !left[s.job] })
	if empty {
		for id := range left {
			w.emptied[seat{id, w.serial}] = true
		}
	}
}

// ignores reports whether the tape in a drive is the one that a job has left there, and nobody has taken
// it out since.
func (e *Engine) ignores(j *gen.Job, drive string, status tape.Status) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return keeps(waitOf(j), status) && !e.emptied[seat{j.ID, drive}]
}

// looksAnew is for a job whose kind is called: whatever it leaves in a drive is there from now on.
func (e *Engine) looksAnew(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.emptied, func(s seat, _ bool) bool { return s.job == id })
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
