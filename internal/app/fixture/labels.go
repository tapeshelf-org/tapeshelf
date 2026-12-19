package fixture

import (
	"context"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// address is where the QR codes lead.
const address = "https://tapes.example.org"

// LabelLayout returns the sheets of the household. It has printed labels before, except
// right after the setup.
func (a *App) LabelLayout(_ context.Context, kind label.Kind) (label.Layout, error) {
	if !slices.Contains(printing.Kinds, kind) {
		return label.Layout{}, fault.New(fault.NotFound, "There are no labels of the kind %q.", kind)
	}
	l := kind.Stocks()[0].Layout
	l.Version = 1
	if a.scenario != FreshInstall {
		l.ShiftX, l.ShiftY, l.Version = 0.3, -0.5, 4
		l.NextFree = map[label.Kind]int{label.Cartridge: 5, label.Case: 3}[kind]
	}
	return l, nil
}

// LabelSheets returns the sheets for a request, with the rules of the package printing.
// A request without a kind of label is for nothing.
func (a *App) LabelSheets(ctx context.Context, r printing.Request) ([]label.Sheet, error) {
	if len(r.Kinds) == 0 {
		return nil, nil
	}
	if err := r.Check(); err != nil {
		return nil, err
	}
	labels, err := a.labels(ctx, r)
	if err != nil {
		return nil, err
	}
	var all []label.Sheet
	for _, kind := range printing.Kinds {
		if !slices.Contains(r.Kinds, kind) {
			continue
		}
		layout, err := a.LabelLayout(ctx, kind)
		if err != nil {
			return nil, err
		}
		sheets, err := layout.Sheets(labels)
		if err != nil {
			return nil, err
		}
		all = append(all, sheets...)
	}
	return all, nil
}

func (a *App) labels(ctx context.Context, r printing.Request) (all []label.Label, err error) {
	if r.Select == printing.NextBlank {
		for n := 1; len(all) < r.Count; n++ {
			id := fmt.Sprintf("T%03d", n)
			if _, err := a.Tape(ctx, id); err != nil { // a new tape gets this number
				all = append(all, label.Label{Number: id, URL: printing.TapeURL(address, id)})
			}
		}
		return all, nil
	}
	tapes := a.home.tapes
	if r.Select == printing.Chosen {
		tapes = nil
		for _, id := range r.Tapes {
			t, err := a.Tape(ctx, id)
			if err != nil {
				return nil, err
			}
			tapes = append(tapes, t)
		}
	}
	for _, t := range tapes {
		// The labels for the cartridge and the case were printed together.
		if t.Condition == library.OK && (r.Select != printing.Unprinted || !t.LabelPrinted) {
			all = append(all, a.home.label(t))
		}
	}
	return all, nil
}

func (h *household) label(t library.Tape) label.Label {
	original := ""
	if t.Copy > 1 {
		original = h.copyOf(t.Collection, t.Volume, 1).Tape
	}
	l, c := printing.LabelOf(t, original, h.contents[t.ID].files), h.collection(t.Collection)
	l.Collection, l.Colour, l.URL = c.LabelName, c.Colour, printing.TapeURL(address, t.ID)
	return l
}

// LabelTestPrint returns the real document, which records nothing.
func (a *App) LabelTestPrint(ctx context.Context, kind label.Kind) ([]byte, error) {
	var sheets []label.Sheet
	for _, k := range printing.Kinds {
		if kind != "" && kind != k {
			continue
		}
		l, err := a.LabelLayout(ctx, k)
		if err != nil {
			return nil, err
		}
		sheet, err := l.TestSheet()
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, sheet)
	}
	return label.PDF(sheets...)
}

func (a *App) SetLabelLayout(context.Context, label.Layout) (label.Layout, error) {
	return label.Layout{}, Refused()
}

func (a *App) PrintLabels(context.Context, printing.Request) ([]byte, error) { return nil, Refused() }
