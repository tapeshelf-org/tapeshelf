package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about the note on an old tape that says what has become of it: in the chip of its
// cartridge and in a file. The package marking writes it. Here is only what is known about it.

// MarkState says how far the note on an old tape is.
type MarkState string

const (
	MarkWaiting MarkState = "waiting" // for the moment when the tape is in a drive that has time
	MarkLater   MarkState = "later"   // the same, and the user does not want to be asked for the tape
	MarkWriting MarkState = "writing" // it has begun, so the file may be there already
	MarkDone    MarkState = "done"
	MarkPartly  MarkState = "partly" // something could not be written
)

// The parts of a note.
const (
	MarkChip = "chip"
	MarkFile = "file"
)

// Mark is the note on an old tape.
type Mark struct {
	State MarkState
	// Missing are the parts that could not be written, if the state is MarkPartly.
	Missing []string
	// Stay is that of the tape in a drive during which nothing more is tried.
	Stay string
	At   time.Time
	// Main is the tape that has the files now, and MainName its name, such as "PS5 Vol. 1–3".
	Main, MainName string
}

// Rests reports whether nothing more is tried with the note as long as the tape stays in the drive. stay is
// that of the tape in the drive. With MarkWriting, the note is being written, or that was interrupted.
func (m Mark) Rests(stay string) bool {
	switch m.State {
	case MarkLater, MarkPartly, MarkWriting:
		return m.Stay == stay
	}
	return false
}

// MarkText is what the chip of an old tape says, such as "PS5 Vol. 3 · copy 2 of T012". It is "" for a
// tape that needs no note.
func (t Tape) MarkText() string {
	if role := t.Role(); role != "" {
		return t.Name + " · " + role
	}
	return ""
}

// Role says what an old tape is now in relation to the one that has taken its place, such as "copy 2 of
// T012". It is "" for a tape without a Mark.
func (t Tape) Role() string {
	switch {
	case t.Mark == nil || t.Mark.Main == "":
		return ""
	case t.Condition == Retired:
		return "retired"
	case t.Condition == Replaced:
		return "replaced by " + t.Mark.Main
	case t.Copy > 1:
		return fmt.Sprintf("copy %d of %s", t.Copy, t.Mark.Main)
	}
	return ""
}

// Old says whether the page Print labels offers a sticker of label.OldTape for the tape: another tape has
// taken its place. A destroyed one is not on the shelf any more. While there is such a tape, the sheet of
// the stickers is in use, and the test print has it too.
func (t Tape) Old() bool { return t.Role() != "" && t.Condition != Destroyed }

func (t *Tx) loadMarks() error {
	rows, err := t.q.ListTapeMarks(t.ctx)
	t.marks = map[int64]gen.TapeMark{}
	for _, m := range rows {
		t.marks[m.TapeID] = m
	}
	return err
}

func (t *Tx) viewMark(row *gen.Tape) *Mark {
	m, ok := t.marks[row.ID]
	if !ok {
		return nil
	}
	result := &Mark{State: MarkState(m.State), Stay: m.Stay, At: *moment(&m.At)}
	for _, other := range []*gen.Tape{t.row(row.PartOf), t.row(row.ReplacedBy), t.current(*row.VolumeID, 1)} {
		if other != nil && other != row {
			result.Main, result.MainName = number(other), t.name(t.volume(other.VolumeID))
			break
		}
	}
	if m.Missing != "" && result.State == MarkPartly {
		result.Missing = strings.Split(m.Missing, ",")
	}
	return result
}

// newMark is for a tape that is something else now: its note has to be written anew, and a sticker from
// before is wrong.
func (t *Tx) newMark(row *gen.Tape) error {
	delete(t.printed, printedLabel{number(row), label.OldTape})
	return errors.Join(t.q.DeletePrintedLabel(t.ctx, gen.DeletePrintedLabelParams{Number: number(row), Kind: string(label.OldTape)}), t.setMark(row, MarkWaiting, "", ""))
}

func (t *Tx) setMark(row *gen.Tape, state MarkState, missing, stay string) error {
	m := gen.TapeMark{TapeID: row.ID, State: string(state), Missing: missing, Stay: stay, At: t.now.Unix()}
	t.marks[row.ID] = m
	t.changed(row)
	return t.q.SetTapeMark(t.ctx, gen.SetTapeMarkParams(m))
}

func (t *Tx) dropMark(row *gen.Tape) error {
	if _, ok := t.marks[row.ID]; !ok {
		return nil
	}
	delete(t.marks, row.ID)
	return t.q.DeleteTapeMark(t.ctx, row.ID)
}

// BeginMark records that the note is being written to a tape now, and returns the tape. It is nil if
// that is not wanted any more. again says that an earlier attempt has ended after MarkFileBegins, so it
// is possible that the tape was not unmounted.
func (t *Tx) BeginMark(uuid, stay string) (one *Tape, again bool, err error) {
	row := t.byUUID(uuid)
	if row == nil || !wantsMark(t.view(row), stay) {
		return nil, false, nil
	}
	// While the state is MarkWriting, the file is missing in the catalog, and only there, until
	// MarkFileBegins. In a catalog from before that, it never is, so again is true as it was then.
	before := t.marks[row.ID]
	again = MarkState(before.State) == MarkWriting && before.Missing == ""
	missing := MarkFile
	if again {
		missing = "" // until EndMark, also if this attempt does not get that far
	}
	if err := t.setMark(row, MarkWriting, missing, stay); err != nil {
		return nil, false, err
	}
	return new(t.view(row)), again, nil
}

// MarkFileBegins records that the tape is going to be mounted for writing. Before that, nothing has
// happened to it, and an attempt that ends there says nothing about its state.
func (t *Tx) MarkFileBegins(of Tape, stay string) error {
	row, err := t.tape(of.ID)
	if err != nil {
		return err
	}
	if m, ok := t.marks[row.ID]; !ok || MarkState(m.State) != MarkWriting {
		return nil
	}
	return t.setMark(row, MarkWriting, "", stay)
}

// EndMark records what has become of a note that BeginMark has begun. of is the tape that BeginMark has
// returned: if it has another role since, the note is wrong already and waits again.
func (t *Tx) EndMark(of Tape, missing []string, stay string) error {
	row, err := t.tape(of.ID)
	if err != nil {
		return err
	}
	if m, ok := t.marks[row.ID]; !ok || MarkState(m.State) != MarkWriting || t.view(row).MarkText() != of.MarkText() {
		return nil
	}
	if len(missing) > 0 {
		return t.setMark(row, MarkPartly, strings.Join(missing, ","), stay)
	}
	return t.setMark(row, MarkDone, "", "")
}

// AwaitsNote says whether tapeshelf writes the note, or tries again what is missing of it, the next time
// that the tape is in a drive that has time for it.
func (t Tape) AwaitsNote() bool {
	if t.MarkText() == "" {
		return false
	}
	switch t.Mark.State {
	case MarkWaiting, MarkWriting, MarkLater:
		return true
	case MarkPartly:
		// Somebody may move the tab, but nothing else ever gets better.
		return slices.Contains(t.Mark.Missing, MarkFile) && t.Condition != Damaged
	}
	return false
}

// wantsMark says whether a tape that is in a drive gets its note now.
func wantsMark(t Tape, stay string) bool {
	if !t.AwaitsNote() {
		return false
	}
	return t.Mark.State == MarkWaiting || t.Mark.State == MarkWriting || t.Mark.Stay != stay
}

// WantsMark returns the tape with a volume if it gets its note as soon as a drive with it has time, or
// nil. stay is that of the tape in the drive.
func (l *Library) WantsMark(ctx context.Context, uuid, stay string) (one *Tape, err error) {
	err = l.read(ctx, func(t *Tx) error {
		if row := t.byUUID(uuid); row != nil && wantsMark(t.view(row), stay) {
			one = new(t.view(row))
		}
		return nil
	})
	return one, err
}
