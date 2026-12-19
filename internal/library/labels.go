package library

import (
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
// going to be made. It is empty for a first copy, and when there is none.
func (t *Tx) Original(of Tape) string {
	for _, v := range t.volumes {
		if of.Copy > 1 && int(v.Number) == of.Volume && t.slug(v.CollectionID) == of.Collection {
			return t.volumeView(v).Copies[0].Tape
		}
	}
	return ""
}
