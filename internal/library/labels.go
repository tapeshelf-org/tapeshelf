package library

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Printed says whether a label with this number was printed. There need not be a
// tape with the number yet.
func (t *Tx) Printed(number string, kind label.Kind) bool {
	return t.printed[gen.PrintedLabel{Number: number, Kind: string(kind)}]
}

// SetPrinted records that a label with this number was printed.
func (t *Tx) SetPrinted(number string, kind label.Kind) error {
	if t.Printed(number, kind) {
		return nil
	}
	l := gen.PrintedLabel{Number: number, Kind: string(kind)}
	if err := t.q.AddPrintedLabel(t.ctx, gen.AddPrintedLabelParams(l)); err != nil {
		return err
	}
	t.printed[l] = true
	if row, err := t.tape(number); err == nil && kind == label.Cartridge {
		t.changed(row)
	}
	return nil
}

// Original returns the number of the tape of which this one is a copy, as its
// label says it. That is the first copy of the volume, also if it is lost or only
// going to be made. It is empty for a first copy, when there is none, and for a chain of
// snapshots, which is not made from another tape.
func (t *Tx) Original(of Tape) string {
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
