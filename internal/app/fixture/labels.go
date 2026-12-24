package fixture

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
)

// address is where the QR codes lead.
const address = "https://tapes.example.org"

// LabelLayout returns the sheets of the household. It has printed labels before, except
// right after the setup.
func (a *App) LabelLayout(_ context.Context, kind label.Kind) (label.Layout, error) {
	if !slices.Contains(printing.Kinds, kind) {
		return label.Layout{}, fault.New(fault.NotFound, "There are no labels of the kind %q.", kind)
	}
	l := label.Default(kind)
	l.Version = 1
	if a.scenario != FreshInstall {
		l.ShiftX, l.ShiftY, l.Version = 0.3, -0.5, 4
		l.NextFree = map[label.Kind]int{label.Cartridge: 5, label.Case: 3, label.Insert: 1, label.OldTape: 1}[kind]
	}
	return l, nil
}

// LabelCaseForm is the insert, except right after the setup, when nobody has chosen yet.
func (a *App) LabelCaseForm(context.Context) (label.Kind, error) {
	if a.scenario == FreshInstall {
		return label.Case, nil
	}
	return label.Insert, nil
}

func (a *App) SetLabelCaseForm(context.Context, label.Kind) error { return Refused() }

// UnprintedLabels looks at no kind, because both labels were printed together.
func (a *App) UnprintedLabels(context.Context, []label.Kind) (numbers []string, err error) {
	for _, t := range a.home.tapes {
		if t.Condition == library.OK && !t.LabelPrinted {
			numbers = append(numbers, t.ID)
		}
	}
	return numbers, nil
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
		if !slices.Contains(r.Kinds, kind) || kind == label.OldTape { // no tape of the mockups was replaced
			continue
		}
		layout, err := a.LabelLayout(ctx, kind)
		if err != nil {
			return nil, err
		}
		some := slices.Clone(labels)
		for i := range some {
			if t, err := a.Tape(ctx, some[i].Number); err == nil && (kind == label.Insert || kind == label.Case && t.Full) {
				on, err := a.contentsOf(t)
				if err != nil {
					return nil, err
				}
				printing.Describe(&some[i], t, on)
			}
		}
		sheets, err := layout.Sheets(some)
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
	l, c := printing.LabelOf(t, original), h.collection(t.Collection)
	l.Collection, l.Colour, l.URL = c.LabelName, c.Colour, printing.TapeURL(address, t.ID)
	return l
}

// contentsOf returns what an insert lists, from the same data as the pages with files,
// photos and snapshots. A copy has what its original has.
func (a *App) contentsOf(t library.Tape) (c printing.Contents, err error) {
	from := a.home.original(t)
	of := a.home.collection(t.Collection)
	switch of.Kind {
	case collection.Snapshot:
		for _, s := range slices.Backward(of.snapshots) {
			if s.Tape == from {
				c.Snapshots = append(c.Snapshots, catalog.Snapshot{ID: s.ID, TakenAt: s.TakenAt, Full: s.Full, Bytes: s.SizeBytes, Files: s.Files})
				for _, needed := range s.Needs {
					if volume := a.home.tape(needed).Volume; !slices.Contains(c.With, volume) {
						c.With = append(c.With, volume)
					}
				}
			}
		}
	case collection.Photos:
		runs, err := a.photoRuns(t.Collection)
		if err != nil {
			return c, err
		}
		for _, r := range slices.Backward(runs) {
			if r.Tape == from {
				month, err := time.ParseInLocation("2006-01", r.Month, time.Local)
				if err != nil {
					return c, err
				}
				c.Months = append(c.Months, catalog.TapeMonth{Month: month, Files: r.Files, Bytes: r.Bytes})
			}
		}
	default:
		root, err := a.folderAt(t.Collection, "")
		if err != nil {
			return c, err
		}
		titles := map[string]summary.Entry{}
		for _, e := range a.home.entriesOnTape(t) {
			titles[e.Path] = e.Entry
		}
		c.Items = itemsOn(root, from, titles)
	}
	return c, nil
}

func itemsOn(f found, tape string, titles map[string]summary.Entry) (all []catalog.TapeItem) {
	for _, one := range f.list() {
		if one.item == 0 {
			all = append(all, itemsOn(one, tape, titles)...)
			continue
		}
		has := facts{}
		if one.leaf != nil {
			has = one.leaf.facts
		} else {
			has = one.node.facts
		}
		for _, s := range has.on {
			if s.tape == tape {
				title := titles[strings.TrimPrefix(one.path, storageDir+"/")]
				all = append(all, catalog.TapeItem{Name: cmp.Or(title.Title, path.Base(one.path)), Edition: title.Edition, Bytes: s.bytes})
			}
		}
	}
	return all
}

// LabelTestPrint returns the real document, which records nothing. Without a kind, it
// has the sheets in use, as app.App.LabelTestPrint has.
func (a *App) LabelTestPrint(ctx context.Context, kind label.Kind) ([]byte, error) {
	form, err := a.LabelCaseForm(ctx)
	if err != nil {
		return nil, err
	}
	tapes, err := a.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	inUse := map[label.Kind]bool{label.Cartridge: true, form: true, label.OldTape: slices.ContainsFunc(tapes, library.Tape.Old)}
	var sheets []label.Sheet
	for _, k := range printing.Kinds {
		if kind != k && (kind != "" || !inUse[k]) {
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
