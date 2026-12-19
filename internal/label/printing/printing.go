// Package printing decides which labels go to which place of the sheets, and
// remembers what was printed. The package label draws them.
//
// # What is stored
//
// There is one layout for each kind of label, with the next free label of the
// sheet that the user has begun. Until somebody changes or uses one, it is
// label.Default with the version 1. Which labels were printed is in the registry
// of tapes, by number; see the package library.
//
// # A print
//
// plan is the only function that chooses labels and places. Preview shows what it
// returns, and PDF prints it. PDF makes the document in the transaction that
// records the print: two prints never get the same place, and nothing counts as
// printed if there is no document.
//
// The same request prints the same bytes again, if it names the tapes and the
// place where it began. So somebody who has lost a document needs nothing from
// here.
package printing

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// MaxTapes is the largest number of tapes in one request. The document for both
// labels of each is still small enough to be kept for an Idempotency-Key, and is
// made in a fraction of a second.
const MaxTapes = 200

// Selection says for which tapes a request prints labels.
type Selection string

const (
	// Unprinted are the tapes that count and have no printed label. It looks at each
	// kind of label by itself.
	Unprinted Selection = "unprinted"
	// All are the tapes that count. A tape that is lost, damaged, destroyed, replaced
	// or retired needs no label any more, but one can be chosen.
	All Selection = "all"
	// Chosen are the tapes that the request names, in this order.
	Chosen Selection = "tapes"
	// NextBlank are the numbers that the next new tapes get. Nothing else is known
	// of them, so their labels have only the number.
	NextBlank Selection = "next_blank"
)

// Request says which labels to print.
type Request struct {
	Select Selection
	Tapes  []string // for Chosen
	Count  int      // for NextBlank
	Kinds  []label.Kind
	// StartAt is the first free label on the sheet of a kind. One that is missing
	// comes from the layout.
	StartAt map[label.Kind]int
}

// Printing prints labels. It is safe for concurrent use.
type Printing struct {
	store    *store.Store
	library  *library.Library
	settings *settings.Service
}

// New returns the printing of labels for the tapes in l, which are in st too.
func New(st *store.Store, l *library.Library, s *settings.Service) *Printing {
	return &Printing{store: st, library: l, settings: s}
}

// Layout returns the layout for a kind of label, or a fault.NotFound.
func (p *Printing) Layout(ctx context.Context, kind label.Kind) (label.Layout, error) {
	if !known(kind) {
		return label.Layout{}, noSuchKind(kind)
	}
	return layout(ctx, p.store.Read(), kind)
}

// SetLayout replaces the layout of its kind, and returns it with its new version.
// l.Version is the one on which the change is based. A print changes it too, so
// nobody sets the next free label back without knowing it.
func (p *Printing) SetLayout(ctx context.Context, l label.Layout) (label.Layout, error) {
	if !known(l.Kind) {
		return label.Layout{}, noSuchKind(l.Kind)
	}
	if err := l.Validate(); err != nil {
		return label.Layout{}, err
	}
	err := p.store.WriteTx(ctx, func(q *gen.Queries) error {
		current, err := layout(ctx, q, l.Kind)
		if err != nil {
			return err
		}
		if err := fault.CheckVersion(current.Version, l.Version); err != nil || current == l {
			return err
		}
		l.Version++
		return save(ctx, q, l)
	})
	return l, err
}

// Preview returns the sheets as PDF would print them now, and changes nothing. A
// kind without a label to print has one sheet too, which PDF leaves out.
func (p *Printing) Preview(ctx context.Context, r Request) (sheets []label.Sheet, err error) {
	err = p.store.ReadTx(ctx, func(q *gen.Queries) error {
		tapes, err := p.library.In(ctx, q)
		if err != nil {
			return err
		}
		prints, err := p.plan(ctx, q, tapes, r)
		for _, one := range prints {
			sheets = append(sheets, one.sheets...)
		}
		return err
	})
	return sheets, err
}

// PDF returns the document with the labels, and records that they were printed.
func (p *Printing) PDF(ctx context.Context, r Request) (document []byte, err error) {
	var tapes *library.Tx
	err = p.store.WriteTx(ctx, func(q *gen.Queries) error {
		if tapes, err = p.library.In(ctx, q); err != nil {
			return err
		}
		prints, err := p.plan(ctx, q, tapes, r)
		if err != nil {
			return err
		}
		var sheets []label.Sheet
		for _, one := range prints {
			if len(one.labels) > 0 {
				sheets = append(sheets, one.sheets...)
			}
		}
		if len(sheets) == 0 {
			return fault.New(fault.Conflict, "There is no label to print.")
		}
		if document, err = label.PDF(sheets...); err != nil {
			return err
		}
		for _, one := range prints {
			for _, l := range one.labels {
				if err := tapes.SetPrinted(l.Number, one.layout.Kind); err != nil {
					return err
				}
			}
			if len(one.labels) > 0 {
				after := one.layout
				after.NextFree = after.After(len(one.labels))
				after.Version++
				if err := save(ctx, q, after); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.library.Publish(tapes)
	return document, nil
}

// TestPrint returns the sheets that show whether the printer hits the labels, one
// for each kind. It records nothing.
func (p *Printing) TestPrint(ctx context.Context, kinds []label.Kind) ([]byte, error) {
	var sheets []label.Sheet
	for _, kind := range kinds {
		l, err := p.Layout(ctx, kind)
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

// Kinds are all kinds of labels, in the order in which they are printed.
var Kinds = []label.Kind{label.Cartridge, label.Case}

func known(kind label.Kind) bool { return slices.Contains(Kinds, kind) }

func noSuchKind(kind label.Kind) error {
	return fault.New(fault.NotFound, `There are no labels of the kind %q. There are "cartridge" and "case".`, kind)
}

// onePrint is what a request prints of one kind.
type onePrint struct {
	layout label.Layout // with the NextFree of the request
	labels []label.Label
	sheets []label.Sheet
}

// plan says which label goes where, first for cartridges and then for cases,
// because the two are on different paper.
func (p *Printing) plan(ctx context.Context, q *gen.Queries, tapes *library.Tx, r Request) ([]onePrint, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	base, err := p.address(ctx)
	if err != nil {
		return nil, err
	}
	all, err := choose(ctx, q, tapes, r)
	if err != nil {
		return nil, err
	}
	var prints []onePrint
	for _, kind := range Kinds {
		if !slices.Contains(r.Kinds, kind) {
			continue
		}
		one := onePrint{}
		if one.layout, err = layout(ctx, q, kind); err != nil {
			return nil, err
		}
		if at, ok := r.StartAt[kind]; ok {
			if at < 1 || at > one.layout.PerSheet() {
				return nil, fault.Invalid("start_at."+string(kind), fmt.Sprintf("must be between 1 and %d.", one.layout.PerSheet()))
			}
			one.layout.NextFree = at
		}
		for _, l := range all {
			if r.Select == Unprinted && tapes.Printed(l.Number, kind) {
				continue
			}
			l.URL = tapeURL(base, l.Number)
			one.labels = append(one.labels, l)
		}
		if len(one.labels) > MaxTapes {
			return nil, fault.New(fault.BadRequest, "These are labels for %d tapes, and a request can have %d. Choose the tapes.", len(one.labels), MaxTapes)
		}
		if r.Select == NextBlank && one.layout.Barcode {
			return nil, fault.New(fault.Conflict, "A barcode contains the generation of the tape, which nobody knows before the tape is formatted. "+
				"Turn the barcode off to print cartridge labels in advance.")
		}
		if one.sheets, err = one.layout.Sheets(one.labels); err != nil {
			return nil, err
		}
		prints = append(prints, one)
	}
	return prints, nil
}

func (r Request) check() error {
	switch r.Select {
	case Unprinted, All, Chosen, NextBlank:
	default:
		return fault.Invalid("select", `must be "unprinted", "all", "tapes" or "next_blank".`)
	}
	switch {
	case r.Select != Chosen && len(r.Tapes) > 0:
		return fault.Invalid("tapes", `is only for the selection "tapes".`)
	case r.Select == Chosen && (len(r.Tapes) == 0 || len(r.Tapes) > MaxTapes):
		return fault.Invalid("tapes", fmt.Sprintf("must have between 1 and %d tapes.", MaxTapes))
	case r.Select != NextBlank && r.Count != 0:
		return fault.Invalid("count", `is only for the selection "next_blank".`)
	case r.Select == NextBlank && (r.Count < 1 || r.Count > MaxTapes):
		return fault.Invalid("count", fmt.Sprintf("must be between 1 and %d.", MaxTapes))
	case len(r.Kinds) == 0:
		return fault.Invalid("kinds", `must have "cartridge", "case" or both.`)
	}
	for i, id := range r.Tapes {
		if slices.Contains(r.Tapes[:i], id) {
			return fault.Invalid("tapes", fmt.Sprintf("has %q twice.", id))
		}
	}
	for i, kind := range r.Kinds {
		if !known(kind) || slices.Contains(r.Kinds[:i], kind) {
			return fault.Invalid("kinds", `must have "cartridge", "case" or both, each once.`)
		}
	}
	for kind := range r.StartAt {
		if !slices.Contains(r.Kinds, kind) {
			return fault.Invalid("start_at", "has a kind of label that is not in kinds.")
		}
	}
	return nil
}

// choose returns the labels that a request asks for, without their URL. For
// Unprinted these are all, because it depends on the kind which ones were printed.
func choose(ctx context.Context, q *gen.Queries, tapes *library.Tx, r Request) (labels []label.Label, err error) {
	if r.Select == NextBlank {
		numbers, err := tapes.NextNumbers(r.Count)
		for _, n := range numbers {
			labels = append(labels, label.Label{Number: n})
		}
		return labels, err
	}
	var chosen []library.Tape
	if r.Select == Chosen {
		for _, id := range r.Tapes {
			t, err := tapes.Tape(id)
			if err != nil {
				return nil, err
			}
			if t.Condition == library.Destroyed {
				return nil, fault.New(fault.Conflict, "%s is destroyed, so it needs no label.", id)
			}
			chosen = append(chosen, t)
		}
	} else {
		for _, t := range tapes.Tapes() {
			if t.Condition == library.OK {
				chosen = append(chosen, t)
			}
		}
	}
	in := catalog.In(ctx, q)
	collections, err := in.Collections()
	if err != nil {
		return nil, err
	}
	files, err := in.FilesOnTapes()
	if err != nil {
		return nil, err
	}
	for _, t := range chosen {
		l := label.Label{
			Number: t.ID, Barcode: t.Barcode, Generation: t.Generation, Volume: t.Volume,
			CopyNumber: t.Copy, CopyOf: tapes.Original(t), Contents: contents(t, files[t.Row]),
		}
		for _, c := range collections {
			if c.Slug == t.Collection {
				l.Collection, l.Colour = c.LabelName, label.Colour(c.Colour)
			}
		}
		labels = append(labels, l)
	}
	return labels, nil
}

// contents says what is on a tape to which nothing is added any more. On any other
// tape, it would soon be wrong.
func contents(t library.Tape, files int64) string {
	if !t.Full || t.WrittenAt == nil || files == 0 {
		return ""
	}
	first, last := t.FormattedAt.Local().Year(), t.WrittenAt.Local().Year()
	years := strconv.Itoa(last)
	if first != last {
		years = fmt.Sprintf("%d–%d", first, last)
	}
	if files == 1 {
		return "1 file · " + years
	}
	return thousands(files) + " files · " + years
}

// thousands writes 1832 as "1,832".
func thousands(n int64) string {
	text := strconv.FormatInt(n, 10)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// address returns the address of tapeshelf for QR codes, or "" if it is not known.
// Then a label has no QR code: a wrong one would stay on the case for years.
func (p *Printing) address(ctx context.Context) (string, error) {
	s, err := p.settings.Get(ctx)
	if err != nil || s.Web.BaseURL.Value != "" {
		return s.Web.BaseURL.Value, err
	}
	return access.Address(ctx), nil
}

// tapeURL is the address in the QR code of a tape. It is the only place that knows
// it. Labels live as long as tapes, so it must keep working for ever.
func tapeURL(base, number string) string {
	if base == "" {
		return ""
	}
	return base + "/tapes/" + number
}

func layout(ctx context.Context, q *gen.Queries, kind label.Kind) (label.Layout, error) {
	rows, err := q.ListLabelLayouts(ctx)
	if err != nil {
		return label.Layout{}, err
	}
	for _, r := range rows {
		if r.Kind == string(kind) {
			return label.Layout{
				Kind: kind, Width: r.Width, Height: r.Height, Columns: int(r.Columns), Rows: int(r.Rows),
				Top: r.Top, Left: r.Left, GapX: r.GapX, GapY: r.GapY, ShiftX: r.ShiftX, ShiftY: r.ShiftY,
				Barcode: r.Barcode != 0, NextFree: int(r.NextFree), Version: r.Version,
			}, nil
		}
	}
	l := label.Default(kind)
	l.Version = 1
	return l, nil
}

func save(ctx context.Context, q *gen.Queries, l label.Layout) error {
	row := gen.SetLabelLayoutParams{
		Kind: string(l.Kind), Width: l.Width, Height: l.Height, Columns: int64(l.Columns), Rows: int64(l.Rows),
		Top: l.Top, Left: l.Left, GapX: l.GapX, GapY: l.GapY, ShiftX: l.ShiftX, ShiftY: l.ShiftY,
		NextFree: int64(l.NextFree), Version: l.Version,
	}
	if l.Barcode {
		row.Barcode = 1
	}
	return q.SetLabelLayout(ctx, row)
}
