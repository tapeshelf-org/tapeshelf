package catalog

import (
	"cmp"
	"time"
)

// What the insert for the case of a tape lists.

// TapeItem is an item of which a tape has something.
type TapeItem struct {
	// Name is the title that the summary of the collection has for the item, or else the
	// name of its file or folder.
	Name string
	// Edition says which version it is, if the summary has several of the same thing.
	Edition string
	Bytes   int64 // on this tape
}

// ItemsOnTape returns the items of which a tape has something that was read back, in no
// order. It looks at each file on the tape, and a pack is one.
func (t Tx) ItemsOnTape(tape int64) ([]TapeItem, error) {
	rows, err := t.q.ListItemsOnTape(t.ctx, tape)
	items := make([]TapeItem, len(rows))
	for i, r := range rows {
		items[i] = TapeItem{Name: cmp.Or(r.Title, r.Name), Edition: r.Edition, Bytes: r.Bytes}
	}
	return items, err
}

// TapeMonth are the photos and videos of a month on a tape.
type TapeMonth struct {
	Month        time.Time // its first day
	Files, Bytes int64
}

// MonthsOnTape returns the months of the photos on a tape, the first one first. The catalog
// counts each photo on the first tape that has it, so a second copy has none.
func (t Tx) MonthsOnTape(tape int64) ([]TapeMonth, error) {
	rows, err := t.q.ListMonthsOnTape(t.ctx, tape)
	months := make([]TapeMonth, len(rows))
	for i, r := range rows {
		months[i] = TapeMonth{firstDay(r.Month), r.Files, r.Bytes}
	}
	return months, err
}
