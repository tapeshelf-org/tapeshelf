package library

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// printedLabel is a label that was printed.
type printedLabel struct {
	number string
	kind   label.Kind
}

// Printed says whether a label with this number was printed. There need not be a
// tape with the number yet.
func (t *Tx) Printed(number string, kind label.Kind) bool {
	_, printed := t.printed[printedLabel{number, kind}]
	return printed
}

// NeedsLabel says whether a tape has no label of this kind that still holds. An insert
// lists what is on the tape, so one from before the tape was full is out of date.
func (t *Tx) NeedsLabel(of Tape, kind label.Kind) bool {
	complete, printed := t.printed[printedLabel{of.ID, kind}]
	if kind == label.OldTape && of.Role() == "" {
		return false
	}
	return !printed || kind == label.Insert && of.Full && !complete
}

// SetPrinted records that a label with this number was printed.
func (t *Tx) SetPrinted(number string, kind label.Kind) error {
	row, err := t.tape(number)
	complete := err == nil && row.FullAt != nil
	l := printedLabel{number, kind}
	if before, printed := t.printed[l]; printed && (before || !complete) {
		return nil
	}
	added := gen.AddPrintedLabelParams{Number: number, Kind: string(kind)}
	if complete {
		added.Complete = 1
	}
	if err := t.q.AddPrintedLabel(t.ctx, added); err != nil {
		return err
	}
	t.printed[l] = complete
	if err == nil && kind == label.Cartridge {
		t.changed(row)
	}
	return nil
}

// Original returns the number of the tape of which this one is a copy, as its
// label says it. That is the first copy of the volume, also if it is lost or only
// going to be made, and for an older copy the tape of which it has a part. It is empty for a first copy, when there is none, and for a chain of
// snapshots, which is not made from another tape.
func (t *Tx) Original(of Tape) string {
	if of.PartOf != "" {
		return of.PartOf
	}
	for _, v := range t.volumes {
		if of.Copy > 1 && int(v.Number) == of.Volume && t.slug(v.CollectionID) == of.Collection && !t.isChain(v) {
			return t.volumeView(v).Copies[0].Tape
		}
	}
	return ""
}

// HaveLabels says whether the cartridge labels of the next n new tapes are printed, and
// those of the tapes that exist.
func (l *Library) HaveLabels(ctx context.Context, n int) (all bool, err error) {
	err = l.read(ctx, func(t *Tx) error {
		numbers, err := t.NextNumbers(n)
		for _, one := range t.Tapes() {
			numbers = append(numbers, one.ID)
		}
		all = !slices.ContainsFunc(numbers, func(number string) bool { return !t.Printed(number, label.Cartridge) })
		return err
	})
	return all, err
}
