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
//
// # The two forms for a case
//
// A case gets a sticker or a paper insert. CaseForm is the one that the user has chosen,
// and only the page asks for it: a request names the kinds that it wants. An insert lists
// what is on the tape (contents.go), so "not printed yet" offers it once more when the tape
// is full; see library.Tx.NeedsLabel.
package printing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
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
	// Tapes are for Chosen. If some of them are old tapes and others not, the old ones get only
	// label.OldTape and the others only the other kinds.
	Tapes []string
	Count int // for NextBlank
	Kinds []label.Kind
	// StartAt is the first free label on the sheet of a kind. One that is missing
	// comes from the layout.
	StartAt map[label.Kind]int
}

// Printing prints labels. It is safe for concurrent use.
type Printing struct {
	store    *store.Store
	bus      *events.Bus
	library  *library.Library
	settings *settings.Service
}

// New returns the printing of labels for the tapes in l, which are in st too.
func New(st *store.Store, bus *events.Bus, l *library.Library, s *settings.Service) *Printing {
	return &Printing{store: st, bus: bus, library: l, settings: s}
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
//
// Of an insert, only the sizes, the shift and the direction of the spine can be chosen.
func (p *Printing) SetLayout(ctx context.Context, l label.Layout) (label.Layout, error) {
	if !known(l.Kind) {
		return label.Layout{}, noSuchKind(l.Kind)
	}
	if l.Kind == label.Insert {
		l = l.Centred()
	}
	if err := l.Validate(); err != nil {
		return label.Layout{}, err
	}
	changed := false
	err := p.store.WriteTx(ctx, func(q *gen.Queries) error {
		current, err := layout(ctx, q, l.Kind)
		if err != nil {
			return err
		}
		if err := fault.CheckVersion(current.Version, l.Version); err != nil || current == l {
			return err
		}
		l.Version++
		changed = true
		return save(ctx, q, l)
	})
	if err == nil && changed {
		p.bus.Publish(events.LabelLayoutUpdated{Kind: string(l.Kind)})
	}
	return l, err
}

// CaseForm returns which labels the user wants on the cases: label.Case, the sticker, or
// label.Insert.
func (p *Printing) CaseForm(ctx context.Context) (label.Kind, error) {
	return caseForm(ctx, p.store.Read())
}

func caseForm(ctx context.Context, q *gen.Queries) (label.Kind, error) {
	kind, err := q.GetCaseForm(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return label.Case, nil
	}
	return label.Kind(kind), err
}

// SetCaseForm changes it. The layouts of both and what was printed stay as they are.
func (p *Printing) SetCaseForm(ctx context.Context, kind label.Kind) error {
	if kind != label.Case && kind != label.Insert {
		return fault.Invalid("form", `must be "case" or "insert".`)
	}
	changed := false
	err := p.store.WriteTx(ctx, func(q *gen.Queries) error {
		before, err := caseForm(ctx, q)
		if changed = before != kind; err != nil || !changed {
			return err
		}
		return q.SetCaseForm(ctx, string(kind))
	})
	if err == nil && changed {
		p.bus.Publish(events.LabelLayoutUpdated{Kind: string(kind)})
	}
	return err
}

// Unprinted returns the tapes for which the selection Unprinted has a label of any of these
// kinds. There can be more than one request may print.
func (p *Printing) Unprinted(ctx context.Context, kinds []label.Kind) (numbers []string, err error) {
	err = p.store.ReadTx(ctx, func(q *gen.Queries) error {
		tapes, err := p.library.In(ctx, q)
		if err != nil {
			return err
		}
		for _, t := range tapes.Tapes() {
			if slices.ContainsFunc(kinds, func(kind label.Kind) bool {
				return gets(t, kind) && t.Condition != library.Standby && tapes.NeedsLabel(t, kind)
			}) {
				numbers = append(numbers, t.ID)
			}
		}
		return nil
	})
	return numbers, err
}

// gets says whether a tape gets a label of a kind without being named: one that counts, and for
// label.OldTape one that another tape has taken the place of.
func gets(t library.Tape, kind label.Kind) bool {
	if kind == label.OldTape {
		return t.Role() != ""
	}
	return t.InUse()
}

// sortedOut leaves out of a choice of old and other tapes those that do not get a kind: an old tape
// keeps its labels and gets a sticker, and the others get their labels. A choice of only one of the two
// gets what it asks for, so the labels of an old tape can be printed again.
func sortedOut(some []chosen, kind label.Kind) []chosen {
	old := func(c chosen) bool { return c.tape.Role() != "" }
	if !slices.ContainsFunc(some, old) || !slices.ContainsFunc(some, func(c chosen) bool { return !old(c) }) {
		return some
	}
	return slices.DeleteFunc(some, func(c chosen) bool { return old(c) != (kind == label.OldTape) })
}

// mainOf returns the tape that has the files of an old one now, or "".
func mainOf(t library.Tape) string {
	if t.Mark == nil {
		return ""
	}
	return t.Mark.Main
}

// Preview returns the sheets as PDF would print them now, and changes nothing. A
// kind without a label to print has one sheet too, which PDF leaves out.
func (p *Printing) Preview(ctx context.Context, r Request) (sheets []label.Sheet, err error) {
	here := access.Address(ctx)
	err = p.store.ReadTx(ctx, func(q *gen.Queries) error {
		tapes, err := p.library.In(ctx, q)
		if err != nil {
			return err
		}
		prints, err := p.plan(ctx, q, tapes, r, here)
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
	var printed []label.Kind
	here := access.Address(ctx)
	err = p.store.WriteTx(ctx, func(q *gen.Queries) error {
		if tapes, err = p.library.In(ctx, q); err != nil {
			return err
		}
		prints, err := p.plan(ctx, q, tapes, r, here)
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
				printed = append(printed, after.Kind)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.library.Publish(tapes)
	for _, kind := range printed {
		p.bus.Publish(events.LabelLayoutUpdated{Kind: string(kind)})
	}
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
var Kinds = []label.Kind{label.Cartridge, label.Case, label.Insert, label.OldTape}

func known(kind label.Kind) bool { return slices.Contains(Kinds, kind) }

func noSuchKind(kind label.Kind) error {
	return fault.New(fault.NotFound, `There are no labels of the kind %q. There are "cartridge", "case", "insert" and "old_tape".`, kind)
}

// onePrint is what a request prints of one kind.
type onePrint struct {
	layout label.Layout // with the NextFree of the request
	labels []label.Label
	sheets []label.Sheet
}

// plan says which label goes where, first for cartridges, then for cases and then inserts,
// because they are on different paper. here is access.Address, which the caller asks
// before the transaction, because it reads the settings too.
func (p *Printing) plan(ctx context.Context, q *gen.Queries, tapes *library.Tx, r Request, here string) ([]onePrint, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	base, err := p.address(ctx, q, here)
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
		some := slices.DeleteFunc(slices.Clone(all), func(c chosen) bool {
			return r.Select != Chosen && r.Select != NextBlank && !gets(c.tape, kind) || r.Select == Unprinted && !tapes.NeedsLabel(c.tape, kind)
		})
		if r.Select == Chosen {
			some = sortedOut(some, kind)
		}
		if i := slices.IndexFunc(some, func(c chosen) bool { return kind == label.OldTape && c.tape.Role() == "" }); i >= 0 {
			return nil, fault.New(fault.Conflict, "No new tape has taken the place of %s, so it needs no such sticker.", some[i].tape.ID)
		}
		if len(some) > MaxTapes {
			return nil, fault.New(fault.BadRequest, "These are labels for %d tapes, and a request can have %d. Choose the tapes.", len(some), MaxTapes)
		}
		for _, c := range some {
			l := c.label
			l.URL = TapeURL(base, l.Number)
			if kind == label.Insert && c.tape.ID != "" {
				what, err := contentsOf(catalog.In(ctx, q), tapes, c.tape, c.kind)
				if err != nil {
					return nil, err
				}
				Describe(&l, c.tape, what)
			}
			one.labels = append(one.labels, l)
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

// Check returns a fault.Invalid for a request that makes no sense. Whether its tapes
// exist is another question.
func (r Request) Check() error {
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
	case r.Select == NextBlank && slices.Contains(r.Kinds, label.OldTape):
		return fault.Invalid("kinds", `cannot have "old_tape" for new tapes.`)
	case len(r.Kinds) == 0:
		return fault.Invalid("kinds", `must have "cartridge", "case", "insert" or "old_tape".`)
	}
	for i, id := range r.Tapes {
		if slices.Contains(r.Tapes[:i], id) {
			return fault.Invalid("tapes", fmt.Sprintf("has %q twice.", id))
		}
	}
	for i, kind := range r.Kinds {
		if !known(kind) || slices.Contains(r.Kinds[:i], kind) {
			return fault.Invalid("kinds", `must have "cartridge", "case", "insert" or "old_tape", each once.`)
		}
	}
	for kind := range r.StartAt {
		if !slices.Contains(r.Kinds, kind) {
			return fault.Invalid("start_at", "has a kind of label that is not in kinds.")
		}
	}
	return nil
}

// chosen is a tape that gets labels. Without the number of one, the label is printed in
// advance.
type chosen struct {
	label label.Label
	tape  library.Tape
	kind  string // of its collection
}

// choose returns the labels that a request asks for, without their URL. For
// Unprinted these are all, because it depends on the kind which ones were printed.
func choose(ctx context.Context, q *gen.Queries, tapes *library.Tx, r Request) (all []chosen, err error) {
	if r.Select == NextBlank {
		numbers, err := tapes.NextNumbers(r.Count)
		for _, n := range numbers {
			all = append(all, chosen{label: label.Label{Number: n}})
		}
		return all, err
	}
	var some []library.Tape
	if r.Select == Chosen {
		for _, id := range r.Tapes {
			t, err := tapes.Tape(id)
			if err != nil {
				return nil, err
			}
			if t.Condition == library.Destroyed {
				return nil, fault.New(fault.Conflict, "%s is destroyed, so it needs no label.", id)
			}
			some = append(some, t)
		}
	} else {
		for _, t := range tapes.Tapes() {
			if t.InUse() || t.Role() != "" {
				some = append(some, t)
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
	for _, t := range some {
		one := chosen{label: LabelOf(t, tapes.Original(t), files[t.Row]), tape: t}
		if main, err := tapes.Tape(mainOf(t)); err == nil {
			one.label.Main, one.label.MainName, one.label.Retired = main.ID, main.Name, t.Condition == library.Retired
		}
		for _, c := range collections {
			if c.Slug == t.Collection {
				one.label.Collection, one.label.Colour, one.kind = c.LabelName, label.Colour(c.Colour), c.Kind
			}
		}
		all = append(all, one)
	}
	return all, nil
}

// LabelOf returns what the label of a tape says, except for its collection and its
// URL. original is library.Tx.Original, and files how many files are on the tape.
// The sample data of demo mode has its labels from here too.
func LabelOf(t library.Tape, original string, files int64) label.Label {
	return label.Label{
		Number: t.ID, Barcode: t.Barcode, Generation: t.Generation, Volume: t.Volume,
		CopyNumber: t.Copy, CopyOf: original, Contents: contents(t, files),
	}
}

// contents says what is on a tape to which nothing is added any more. On any other
// tape, it would soon be wrong.
func contents(t library.Tape, files int64) string {
	if !t.Full || t.WrittenAt == nil || files == 0 {
		return ""
	}
	return count(files, "file", "files") + " · " + years(t.FormattedAt, *t.WrittenAt)
}

// address returns the address of tapeshelf for QR codes, or "" if it is not known. here is
// that of the request.
// Then a label has no QR code: a wrong one would stay on the case for years.
func (p *Printing) address(ctx context.Context, q *gen.Queries, here string) (string, error) {
	s, err := p.settings.In(ctx, q)
	if err != nil || s.Web.BaseURL.Value != "" {
		return s.Web.BaseURL.Value, err
	}
	return here, nil
}

// TapeURL is the address in the QR code of a tape. It is the only place that knows
// it. Labels live as long as tapes, so it must keep working for ever.
func TapeURL(base, number string) string {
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
				Barcode: r.Barcode != 0, NextFree: int(r.NextFree), Spine: r.Spine, SpineUp: r.SpineUp != 0, Version: r.Version,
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
		NextFree: int64(l.NextFree), Spine: l.Spine, Version: l.Version,
	}
	if l.Barcode {
		row.Barcode = 1
	}
	if l.SpineUp {
		row.SpineUp = 1
	}
	return q.SetLabelLayout(ctx, row)
}
