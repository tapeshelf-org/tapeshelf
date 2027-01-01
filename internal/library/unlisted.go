package library

import (
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about tapes of which the catalog may not know everything; see Tape.Unlisted. The package
// recovery and a check say which these are, in the table recovery_tapes.
//
// Whoever says that something has everything of such a tape says more than anybody knows. So a move and a
// copy refuse it, no new tape takes its place, and it goes on counting. A check reads the files that the
// catalog does not have and adds them. If it cannot, somebody has to decide about the tape, and marks it
// as damaged or destroyed. Nothing rebuilds an older copy, no move reads a damaged tape, and a restore does it only after
// a confirmation. So it is best to restore what only an older copy has before it is marked.
//
// A check adds the files of a damaged tape too, so that a rebuild brings them to a new one. They are places
// that do not count, as everything else on such a tape.

func (t *Tx) loadUnlisted() error {
	rows, err := t.q.ListRecoveryTapes(t.ctx)
	t.unlisted = map[string]bool{}
	for _, row := range rows {
		t.unlisted[row.VolumeUuid] = true
	}
	return err
}

func (t *Tx) isUnlisted(row *gen.Tape) bool {
	return row.VolumeUuid != nil && t.unlisted[*row.VolumeUuid]
}

// SetUnlisted records that the catalog may lack files of a tape, or that it has all of them now.
func (t *Tx) SetUnlisted(id string, unlisted bool) error {
	row, err := t.tape(id)
	if err != nil || t.isUnlisted(row) == unlisted {
		return err
	}
	t.unlisted[*row.VolumeUuid] = unlisted
	row.Version++ // whoever has decided something about the tape has not seen this
	if err := t.save(row); err != nil {
		return err
	}
	if !unlisted {
		return t.q.DeleteRecoveryTape(t.ctx, *row.VolumeUuid)
	}
	since := t.now.Unix()
	if row.WrittenAt != nil {
		since = *row.WrittenAt
	}
	return t.q.SetRecoveryTape(t.ctx, gen.SetRecoveryTapeParams{VolumeUuid: *row.VolumeUuid, State: "damaged", Since: since})
}

// Learned carries out f, which records files that a check has found on a tape. It is Reopened, but also for
// a damaged tape of which the catalog may not know everything. That one does not count after it either.
func (t *Tx) Learned(id string, f func() error) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if Condition(row.Condition) != Damaged || !t.isUnlisted(row) {
		return t.Reopened(id, f)
	}
	return t.reopened(row, f)
}

// CloseForGood records that a tape has files that count and that only an interrupted session may have written. To
// write to the tape again would begin with a repair, and a power cut during that could take them. So the tape gets
// no more files, whatever has become of it. A note on an old tape that was interrupted is no reason for a repair
// any more either: the package marking looks at the tape first again. worktape.Job.Mount refuses the jobs that
// write to a full tape.
func (t *Tx) CloseForGood(id string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if m, ok := t.marks[row.ID]; ok && MarkState(m.State) == MarkWriting {
		if err := t.setMark(row, MarkWaiting, "", ""); err != nil {
			return err
		}
	}
	return t.FillUnlisted(id)
}

// LeftAt returns the damaged older copies beside a tape from which a collection moves. The job does not read
// them, so what only they have stays behind.
func LeftAt(all []Tape, from Tape) (found []Tape) {
	for _, t := range all {
		if t.ID != from.ID && t.Collection == from.Collection && t.Condition == Damaged && t.PartOf != "" && (from.spans(t) || t.spans(from)) {
			found = append(found, t)
		}
	}
	return found
}

// UnlistedAt returns the tapes that are Unlisted among one from which a collection moves and the older copies
// beside it: a new tape gets everything of all of them. A further copy goes on counting after a move, so it
// does not matter there.
func UnlistedAt(all []Tape, from Tape) (found []Tape) {
	if from.Unlisted {
		found = append(found, from)
	}
	for _, t := range Beside(all, from) {
		if t.PartOf != "" && t.Unlisted {
			found = append(found, t)
		}
	}
	return found
}

// RefuseUnlisted returns why nothing can be said about everything on some tapes, and what to do first, or
// nil if the catalog knows all of them. why says in a sentence what would be wrong otherwise.
func RefuseUnlisted(tapes []Tape, why string) error {
	for _, t := range tapes {
		if t.Unlisted {
			then := "mark " + t.ID + " as damaged, and rebuild it."
			if t.PartOf != "" {
				then = "restore the files that only " + t.ID + " has, while it still counts. It is an older copy, so nothing rebuilds it. A restore can read a damaged tape too, but only after a confirmation, and a move never does. Then mark it as damaged, and nothing waits for it any more."
			}
			refused := fault.New(fault.Conflict, "%s can have files that the catalog does not know: the list of them was damaged, or nobody has read it. %s Check %s first: the check reads these files and adds them to the catalog. If it cannot read all of them, %s", t.ID, why, t.ID, then)
			refused.Details = map[string]any{"tapes": []string{t.ID}}
			return refused
		}
	}
	return nil
}
