package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
)

// UseLabels sets what the methods in this file use. Call it before anything else.
func (a *App) UseLabels(p *printing.Printing) { a.labels = p }

// LabelLayout returns the layout of the label sheets of a kind.
func (a *App) LabelLayout(ctx context.Context, kind label.Kind) (label.Layout, error) {
	return a.labels.Layout(ctx, kind)
}

// SetLabelLayout replaces the layout of its kind. Its version is the one that the
// user has seen.
func (a *App) SetLabelLayout(ctx context.Context, l label.Layout) (label.Layout, error) {
	return a.labels.SetLayout(ctx, l)
}

// LabelCaseForm returns which labels the user wants on the cases: label.Case, the sticker,
// or label.Insert.
func (a *App) LabelCaseForm(ctx context.Context) (label.Kind, error) { return a.labels.CaseForm(ctx) }

// SetLabelCaseForm changes it. Nothing else changes: both forms keep their sizes.
func (a *App) SetLabelCaseForm(ctx context.Context, kind label.Kind) error {
	return a.labels.SetCaseForm(ctx, kind)
}

// UnprintedLabels returns the tapes that lack a label of any of these kinds.
func (a *App) UnprintedLabels(ctx context.Context, kinds []label.Kind) ([]string, error) {
	return a.labels.Unprinted(ctx, kinds)
}

// LabelSheets returns what PrintLabels would print for the same request, and where.
func (a *App) LabelSheets(ctx context.Context, r printing.Request) ([]label.Sheet, error) {
	return a.labels.Preview(ctx, r)
}

// PrintLabels returns a PDF with labels, and records that they were printed.
func (a *App) PrintLabels(ctx context.Context, r printing.Request) ([]byte, error) {
	return a.labels.PDF(ctx, r)
}

// LabelTestPrint returns a PDF that shows whether the printer hits the labels of
// a kind. For an empty one, it has the cartridges and the chosen form for the cases.
func (a *App) LabelTestPrint(ctx context.Context, kind label.Kind) ([]byte, error) {
	if kind == "" {
		form, err := a.labels.CaseForm(ctx)
		if err != nil {
			return nil, err
		}
		return a.labels.TestPrint(ctx, []label.Kind{label.Cartridge, form})
	}
	return a.labels.TestPrint(ctx, []label.Kind{kind})
}
