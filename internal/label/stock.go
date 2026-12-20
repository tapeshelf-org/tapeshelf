package label

// Stock is a kind of sheet to choose without measuring it: labels that many shops
// sell under several brands, or plain paper from which the labels are cut. For an insert,
// it is a case that somebody has measured.
type Stock struct {
	ID    string
	Plain bool
	// Layout has the sizes. The rest of it is that of Default.
	Layout Layout
}

// Stocks are the sheets to choose from. The first one is Default.
func (k Kind) Stocks() []Stock {
	switch k {
	case Insert:
		return []Stock{{ID: "hpe-lto5", Plain: true, Layout: Default(Insert)}}
	case Case:
		return []Stock{
			{ID: "2x4", Layout: Default(Case)},
			{ID: "2x4-large", Layout: Layout{Kind: Case, Width: 105, Height: 74, Columns: 2, Rows: 4, Top: 0.5, NextFree: 1}},
			{ID: "2x5", Layout: Layout{Kind: Case, Width: 99.1, Height: 57, Columns: 2, Rows: 5, Top: 6, Left: 4.65, GapX: 2.5, NextFree: 1}},
			{ID: "plain", Plain: true, Layout: Layout{Kind: Case, Width: 90, Height: 60, Columns: 2, Rows: 3, Top: 58.5, Left: 15, NextFree: 1}},
		}
	}
	// The stickers for old tapes have the size of a cartridge label.
	return []Stock{
		{ID: "3x17", Layout: Default(k)},
		{ID: "plain", Plain: true, Layout: Layout{Kind: k, Width: 70, Height: 16.9, Columns: 2, Rows: 16, Top: 13.3, Left: 35, NextFree: 1}},
	}
}

// Is reports whether l is a layout for these sheets.
func (s Stock) Is(l Layout) bool {
	return s.use(l) == l
}

// Begin returns l for a new sheet of this kind. The shift belongs to the printer and the
// direction of the spine to the shelf, so they stay.
func (s Stock) Begin(l Layout) Layout {
	l = s.use(l)
	l.NextFree = 1
	return l
}

func (s Stock) use(l Layout) Layout {
	of := s.Layout
	of.ShiftX, of.ShiftY, of.Barcode, of.NextFree, of.SpineUp, of.Version = l.ShiftX, l.ShiftY, l.Barcode, l.NextFree, l.SpineUp, l.Version
	return of
}
