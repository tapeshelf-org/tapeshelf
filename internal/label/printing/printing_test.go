package printing_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const baseURL = "https://tapes.example.org"

var both = []label.Kind{label.Cartridge, label.Case}

// desk prints labels for a library with the collection games.
type desk struct {
	*testing.T
	*printing.Printing
	library  *library.Library
	settings *settings.Service
	store    *store.Store
	events   *events.Subscription
	jobs     int64
}

func newDesk(t *testing.T, environ ...string) *desk {
	t.Helper()
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_BASE_URL=" + baseURL}, environ...))
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.New(t)
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	bus := events.New()
	l := library.New(st, bus, current)
	d := &desk{T: t, Printing: printing.New(st, bus, l, current), library: l, settings: current, store: st, events: bus.Subscribe()}
	t.Cleanup(d.events.Close)
	_, err = catalog.New(st).AddCollection(t.Context(), catalog.Collection{
		Slug: "games", Name: "Games", LabelName: "Retro Games", Kind: "archive", Colour: "magenta", CreatedAt: catalogtest.Now,
	})
	d.must(err)
	return d
}

func (d *desk) must(err error) {
	if err != nil {
		d.Helper()
		d.Fatal(err)
	}
}

func (d *desk) change(f func(*library.Tx) error) {
	d.Helper()
	d.must(d.library.Change(d.Context(), f))
}

// tapes makes n tapes, each with a new volume, or with the second copy of one.
func (d *desk) tapes(n int, volume, copy int) {
	d.Helper()
	d.change(func(t *library.Tx) error {
		for range n {
			d.jobs++
			_, err1 := t.Reserve(d.jobs, library.Target{Collection: "games", Volume: volume, Copy: copy})
			begun, err2 := t.Begin(d.jobs, tape.Tape{Cartridge: fmt.Sprint("C", d.jobs), Generation: 5})
			_, err3 := t.Formatted(d.jobs, tape.VolumeInfo{UUID: fmt.Sprint("U", d.jobs), Barcode: begun.Barcode}, tape.Usage{Capacity: 100, Free: 90})
			if err := errors.Join(err1, err2, err3); err != nil {
				return err
			}
		}
		return nil
	})
}

// places writes sheets as "cartridge 5:T007 6:T008", with the next page after "/".
func places(sheets []label.Sheet) string {
	var b strings.Builder
	var last label.Kind
	for _, s := range sheets {
		if s.Layout.Kind != last {
			if last != "" {
				b.WriteString(", ")
			}
			b.WriteString(string(s.Layout.Kind))
		} else {
			b.WriteString(" /")
		}
		last = s.Layout.Kind
		for _, c := range s.Cells {
			if c.State == label.Now {
				fmt.Fprintf(&b, " %d:%s", c.Index, c.Tape)
			}
		}
	}
	return b.String()
}

// print checks that the PDF has exactly what the preview shows, and returns both.
func (d *desk) print(r printing.Request) (where string, document []byte) {
	d.Helper()
	sheets, err := d.Preview(d.Context(), r)
	d.must(err)
	again, err := d.Preview(d.Context(), r)
	d.must(err)
	if places(again) != places(sheets) {
		d.Errorf("the second preview is %s, the first was %s", places(again), places(sheets))
	}
	document, err = d.PDF(d.Context(), r)
	d.must(err)
	want, err := label.PDF(slices.DeleteFunc(slices.Clone(sheets), func(s label.Sheet) bool {
		return !slices.ContainsFunc(s.Cells, func(c label.Cell) bool { return c.State == label.Now })
	})...)
	d.must(err)
	if !bytes.Equal(document, want) {
		d.Errorf("the PDF for %+v is not what the preview shows", r)
	}
	return places(sheets), document
}

// changed returns the tapes and the kinds of label of which an event has said that
// they changed.
func (d *desk) changed() string {
	var changes []string
	for {
		select {
		case m := <-d.events.C:
			switch e := m.Event.(type) {
			case events.TapeUpdated:
				changes = append(changes, e.Tape)
			case events.LabelLayoutUpdated:
				changes = append(changes, e.Kind)
			}
		default:
			return strings.Join(changes, " ")
		}
	}
}

func (d *desk) want(what, got, want string) {
	if got != want {
		d.Helper()
		d.Errorf("%s: %s\nwant %s", what, got, want)
	}
}

func (d *desk) nextFree(kind label.Kind) int {
	d.Helper()
	l, err := d.Layout(d.Context(), kind)
	d.must(err)
	return l.NextFree
}

func (d *desk) refused(code fault.Code, field string, r printing.Request) {
	d.Helper()
	_, previewErr := d.Preview(d.Context(), r)
	_, err := d.PDF(d.Context(), r)
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || f.Code != code || field != "" && f.Details["field"] != field {
		d.Errorf("%+v: %v, want %s of %q", r, err, code, field)
	}
	if err != nil && (previewErr == nil || previewErr.Error() != err.Error()) {
		d.Errorf("%+v: the preview says %v, and the PDF %v", r, previewErr, err)
	}
}

func TestSecondPrintContinuesOnTheSheet(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(4, 0, 1)
	d.changed()
	where, _ := d.print(printing.Request{Select: printing.Unprinted, Kinds: both})
	d.want("first print", where, "cartridge 1:T001 2:T002 3:T003 4:T004, case 1:T001 2:T002 3:T003 4:T004")
	d.want("events", d.changed(), "T001 T002 T003 T004 cartridge case")
	d.tapes(5, 0, 1)
	where, _ = d.print(printing.Request{Select: printing.Unprinted, Kinds: both})
	d.want("second print", where, "cartridge 5:T005 6:T006 7:T007 8:T008 9:T009, case 5:T005 6:T006 7:T007 8:T008 / 1:T009")
	if a, b := d.nextFree(label.Cartridge), d.nextFree(label.Case); a != 10 || b != 2 {
		t.Errorf("the next free labels are %d and %d, want 10 and 2", a, b)
	}

	// Nothing is left, so the preview has one sheet of each without a label.
	sheets, err := d.Preview(t.Context(), printing.Request{Select: printing.Unprinted, Kinds: both})
	if err != nil || places(sheets) != "cartridge, case" || sheets[0].Cells[8].State != label.Used || sheets[0].Cells[9].State != label.Free {
		t.Errorf("without a label to print, the preview is %s, %v", places(sheets), err)
	}
	if _, err := d.PDF(t.Context(), printing.Request{Select: printing.Unprinted, Kinds: both}); err == nil {
		t.Error("there is a PDF without a label")
	}
}

// Somebody prints the cartridge labels first and changes the paper then.
func TestKindsArePrintedByThemselves(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(2, 0, 1)
	d.changed()
	where, _ := d.print(printing.Request{Select: printing.Unprinted, Kinds: []label.Kind{label.Case}})
	d.want("cases", where, "case 1:T001 2:T002")
	d.want("events", d.changed(), "case")
	if one, err := d.library.Tape(t.Context(), "T001"); err != nil || one.LabelPrinted {
		t.Errorf("with only its case label, T001 is %+v, %v", one, err)
	}
	d.tapes(1, 0, 1)
	// In the order of the sheets, not of the request.
	where, _ = d.print(printing.Request{Select: printing.Unprinted, Kinds: []label.Kind{label.Case, label.Cartridge}})
	d.want("both", where, "cartridge 1:T001 2:T002 3:T003, case 3:T003")
	if one, err := d.library.Tape(t.Context(), "T001"); err != nil || !one.LabelPrinted {
		t.Errorf("with both labels, T001 is %+v, %v", one, err)
	}
}

func TestWhichTapes(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(8, 0, 1)
	d.change(func(t *library.Tx) error {
		return errors.Join(t.Lose("T002"), t.Damage("T003"), t.Destroy("T004"), t.Replace("T005", "T001"), t.Retire("T006"), t.Fill("T007"))
	})
	for _, selection := range []printing.Selection{printing.Unprinted, printing.All} {
		sheets, err := d.Preview(t.Context(), printing.Request{Select: selection, Kinds: both[:1]})
		d.must(err)
		d.want(string(selection), places(sheets), "cartridge 1:T001 2:T007 3:T008")
	}
	where, _ := d.print(printing.Request{Select: printing.Chosen, Tapes: []string{"T006", "T002", "T003", "T005"}, Kinds: both[:1]})
	d.want("chosen", where, "cartridge 1:T006 2:T002 3:T003 4:T005")
	where, _ = d.print(printing.Request{Select: printing.All, Kinds: both[:1]})
	d.want("all", where, "cartridge 5:T001 6:T007 7:T008")
	where, _ = d.print(printing.Request{Select: printing.All, Kinds: both[:1]})
	d.want("all once more", where, "cartridge 8:T001 9:T007 10:T008")

	d.refused(fault.Conflict, "", printing.Request{Select: printing.Chosen, Tapes: []string{"T001", "T004"}, Kinds: both})
	d.refused(fault.NotFound, "", printing.Request{Select: printing.Chosen, Tapes: []string{"T009"}, Kinds: both})
	many := make([]string, printing.MaxTapes+1)
	for field, r := range map[string]printing.Request{
		"select":             {Kinds: both},
		"kinds":              {Select: printing.All},
		"kinds ":             {Select: printing.All, Kinds: []label.Kind{"box"}},
		"kinds  ":            {Select: printing.All, Kinds: []label.Kind{label.Case, label.Case}},
		"tapes":              {Select: printing.Chosen, Kinds: both},
		"tapes ":             {Select: printing.All, Tapes: []string{"T001"}, Kinds: both},
		"tapes  ":            {Select: printing.Chosen, Tapes: []string{"T001", "T001"}, Kinds: both},
		"tapes   ":           {Select: printing.Chosen, Tapes: many, Kinds: both},
		"count":              {Select: printing.NextBlank, Kinds: both},
		"count ":             {Select: printing.NextBlank, Count: printing.MaxTapes + 1, Kinds: both},
		"count  ":            {Select: printing.All, Count: 1, Kinds: both},
		"start_at":           {Select: printing.All, Kinds: both[:1], StartAt: map[label.Kind]int{label.Case: 1}},
		"start_at.case":      {Select: printing.All, Kinds: both, StartAt: map[label.Kind]int{label.Case: 9}},
		"start_at.cartridge": {Select: printing.All, Kinds: both, StartAt: map[label.Kind]int{label.Cartridge: 0}},
	} {
		d.refused(fault.BadRequest, strings.TrimSpace(field), r)
	}
	if a, b := d.nextFree(label.Cartridge), d.nextFree(label.Case); a != 11 || b != 1 {
		t.Errorf("after refused requests, the next free labels are %d and %d, want 11 and 1", a, b)
	}
}

func TestLabelsInAdvance(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(1, 0, 1)
	d.change(func(t *library.Tx) error {
		_, err := t.Reserve(90, library.Target{Collection: "games", Copy: 1})
		return err
	})
	r := printing.Request{Select: printing.NextBlank, Count: 3, Kinds: both}
	sheets, err := d.Preview(t.Context(), r)
	d.must(err)
	if c := sheets[1].Cells[0]; !slices.Equal(c.Lines, []string{"T002"}) || c.URL != baseURL+"/tapes/T002" {
		t.Errorf("the case label of a blank tape is %+v, want only the number and the QR code", c)
	}
	where, _ := d.print(r)
	d.want("in advance", where, "cartridge 1:T002 2:T003 3:T004, case 1:T002 2:T003 3:T004")
	where, _ = d.print(r)
	d.want("the same again", where, "cartridge 4:T002 5:T003 6:T004, case 4:T002 5:T003 6:T004")

	d.change(func(t *library.Tx) error { return t.Release(90) })
	d.tapes(1, 0, 1)
	if one, err := d.library.Tape(t.Context(), "T002"); err != nil || !one.LabelPrinted {
		t.Errorf("a tape whose label was printed in advance is %+v, %v", one, err)
	}
	now, err := d.settings.Get(t.Context())
	d.must(err)
	_, err = d.settings.Update(t.Context(), now.Version, settings.Changes{"numbering.digits": 4}, nil)
	d.must(err)
	d.tapes(1, 0, 1) // T0003, for which there is only T003
	where, _ = d.print(printing.Request{Select: printing.Unprinted, Kinds: both})
	d.want("not printed yet", where, "cartridge 7:T001 8:T0003, case 7:T001 8:T0003")

	// A barcode needs the generation.
	l, err := d.Layout(t.Context(), label.Cartridge)
	d.must(err)
	l.Barcode = true
	_, err = d.SetLayout(t.Context(), l)
	d.must(err)
	d.refused(fault.Conflict, "", r)
	where, _ = d.print(printing.Request{Select: printing.NextBlank, Count: 1, Kinds: both[1:]})
	d.want("only the case", where, "case 1:T0004")
	sheets, err = d.Preview(t.Context(), printing.Request{Select: printing.Chosen, Tapes: []string{"T001"}, Kinds: both[:1]})
	d.must(err)
	if c := sheets[0].Cells[8]; !slices.Equal(c.Lines, []string{"T001", "Retro Games", "Vol. 1 · LTO-5", "T00001L5"}) || c.URL != "" {
		t.Errorf("the label with a barcode is %+v", c)
	}
}

func TestWhatLabelsSay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)))
		d := newDesk(t)
		filled := catalogtest.Fill(t, d.store, 1832) // T001 and T002, formatted in 2026 and with all files
		d.must(d.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return catalog.In(t.Context(), q).Set(catalog.Collection{ID: filled.Collection, Name: "All", LabelName: "All", Kind: "archive", State: "active", Copies: 1, Colour: "blue", Settings: "{}"})
		}))
		d.change(func(t *library.Tx) error {
			full := tape.Usage{Capacity: 1_500_000_000_000, Free: 50_000_000_000}
			return errors.Join(t.Written("T001", full), t.Fill("T001"), t.Written("T002", full))
		})
		d.tapes(1, 0, 1)
		d.tapes(1, 1, 2)
		sheets, err := d.Preview(t.Context(), printing.Request{Select: printing.All, Kinds: both[1:]})
		d.must(err)
		for i, want := range []string{
			// The items and their size, as on the insert (the decision of the owner of 2026-12-21).
			"All | T001 | Vol. 1 · LTO-5 | 23 items · 1.45 TB · 2026–2027",
			"All | T002 | Vol. 2 · LTO-5", // still open
			"Retro Games | T003 | Vol. 1 · LTO-5",
			"Retro Games | T103 | Vol. 1 · LTO-5 | T103 · copy 2 of T003",
		} {
			c := sheets[0].Cells[i]
			d.want(c.Tape, strings.Join(c.Lines, " | "), want)
			d.want("the address of "+c.Tape, c.URL, baseURL+"/tapes/"+c.Tape)
		}

		// The copy is the only one that is left.
		d.change(func(t *library.Tx) error { return t.Retire("T003") })
		sheets, err = d.Preview(t.Context(), printing.Request{Select: printing.Chosen, Tapes: []string{"T103"}, Kinds: both[1:]})
		d.must(err)
		d.want("a copy without an original", strings.Join(sheets[0].Cells[0].Lines, " | "), "Retro Games | T103 | Vol. 1 · LTO-5 | T103 · copy 2")
	})
}

// Whoever has lost a PDF gets it again, and the sheet is used as far as before.
func TestTheSamePrintAgain(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(6, 0, 1)
	d.print(printing.Request{Select: printing.Chosen, Tapes: []string{"T001", "T002"}, Kinds: both})
	where, first := d.print(printing.Request{Select: printing.Unprinted, Kinds: both})
	d.want("first", where, "cartridge 3:T003 4:T004 5:T005 6:T006, case 3:T003 4:T004 5:T005 6:T006")
	_, again := d.print(printing.Request{
		Select: printing.Chosen, Tapes: []string{"T003", "T004", "T005", "T006"}, Kinds: both,
		StartAt: map[label.Kind]int{label.Cartridge: 3, label.Case: 3},
	})
	if !bytes.Equal(first, again) {
		t.Error("the second PDF is another one")
	}
	if a, b := d.nextFree(label.Cartridge), d.nextFree(label.Case); a != 7 || b != 7 {
		t.Errorf("the next free labels are %d and %d, want 7 and 7", a, b)
	}
}

func TestTwoPrintsAtTheSameTime(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(8, 0, 1)
	documents := make([][]byte, 8)
	var wg sync.WaitGroup
	for i := range documents {
		wg.Go(func() {
			var err error
			documents[i], err = d.PDF(d.Context(), printing.Request{Select: printing.Chosen, Tapes: []string{fmt.Sprintf("T%03d", i+1)}, Kinds: both[:1]})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	// Which request came first is open, so look for the place of each tape.
	used := map[int]bool{}
	for i, document := range documents {
		for at := 1; at <= 8; at++ {
			sheets, err := d.Preview(d.Context(), printing.Request{
				Select: printing.Chosen, Tapes: []string{fmt.Sprintf("T%03d", i+1)}, Kinds: both[:1], StartAt: map[label.Kind]int{label.Cartridge: at},
			})
			d.must(err)
			if there, err := label.PDF(sheets...); err != nil {
				t.Fatal(err)
			} else if bytes.Equal(there, document) {
				used[at] = true
			}
		}
	}
	if len(used) != 8 || d.nextFree(label.Cartridge) != 9 {
		t.Errorf("8 labels are on %d places, and the next free one is %d", len(used), d.nextFree(label.Cartridge))
	}
}

func TestNothingIsRecordedWithoutADocument(t *testing.T) {
	t.Parallel()
	// The QR code for it does not fit on the label.
	d := newDesk(t, "TAPESHELF_BASE_URL=https://"+strings.Repeat("long.", 400)+"example.org")
	d.tapes(1, 0, 1)
	r := printing.Request{Select: printing.Unprinted, Kinds: both}
	d.refused(fault.BadRequest, "", r)
	if l, err := d.Layout(t.Context(), label.Cartridge); err != nil || l.NextFree != 1 || l.Version != 1 {
		t.Errorf("the layout is %+v, %v", l, err)
	}
	if one, err := d.library.Tape(t.Context(), "T001"); err != nil || one.LabelPrinted {
		t.Errorf("the tape is %+v, %v", one, err)
	}
	where, _ := d.print(printing.Request{Select: printing.Unprinted, Kinds: both[:1]})
	d.want("cartridges", where, "cartridge 1:T001")
}

func TestLayouts(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(3, 0, 1)
	for _, kind := range both {
		want := label.Default(kind)
		want.Version = 1
		if l, err := d.Layout(t.Context(), kind); err != nil || l != want {
			t.Errorf("the layout is %+v, %v, want %+v", l, err, want)
		}
	}
	d.changed()
	set := label.Layout{
		Kind: label.Cartridge, Width: 76.2, Height: 15.9, Columns: 2, Rows: 10, Top: 10.5, Left: 11.25, GapX: 3.5, GapY: 0.1,
		ShiftX: 0.3, ShiftY: -0.5, Barcode: true, NextFree: 19, Version: 1,
	}
	got, err := d.SetLayout(t.Context(), set)
	d.must(err)
	d.want("events of a change", d.changed(), "cartridge")
	set.Version = 2
	if stored, err := d.Layout(t.Context(), label.Cartridge); err != nil || got != set || stored != set {
		t.Errorf("the layout is %+v and then %+v, %v, want %+v", got, stored, err, set)
	}
	if same, err := d.SetLayout(t.Context(), set); err != nil || same != set {
		t.Errorf("without a change, the layout is %+v, %v", same, err)
	}
	d.want("events without a change", d.changed(), "")
	// The next free label was set by hand, and the print goes on there.
	where, _ := d.print(printing.Request{Select: printing.All, Kinds: both[:1]})
	d.want("with the new layout", where, "cartridge 19:T001 20:T002 / 1:T003")

	// Based on the layout from before the print, which would set the next free label back.
	set.ShiftX = 0.4
	if _, err := d.SetLayout(t.Context(), set); err == nil || !strings.Contains(err.Error(), "changed in the meantime") {
		t.Errorf("after a print, the old version gives %v", err)
	}
	d.want("events of the print", d.changed(), "T001 T002 T003 cartridge")
	set.Version, set.NextFree = 3, 21
	if _, err := d.SetLayout(t.Context(), set); err == nil || !strings.Contains(err.Error(), "next_free must be between 1 and 20") {
		t.Errorf("label 21 of 20 gives %v", err)
	}
	for _, kind := range []label.Kind{"", "box"} {
		_, err1 := d.Layout(t.Context(), kind)
		_, err2 := d.SetLayout(t.Context(), label.Layout{Kind: kind, Version: 1})
		_, err3 := d.TestPrint(t.Context(), []label.Kind{kind})
		for _, err := range []error{err1, err2, err3} {
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.NotFound {
				t.Errorf("the kind %q gives %v", kind, err)
			}
		}
	}
}

// Nobody can put the address of somebody else on labels that stay on the cases for
// years.
func TestAddressInTheQRCode(t *testing.T) {
	t.Parallel()
	none := newDesk(t, "TAPESHELF_BASE_URL=")
	token := func(context.Context, string) (access.Caller, error) {
		return access.Caller{Via: access.ViaToken, Scope: access.Manage, Token: "tok_1"}, nil
	}
	url := func(d *desk, host string) (url string) {
		r := httptest.NewRequest("POST", "/", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer ts_x")
		access.NewGate(d.settings.Get, token, "").Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			storetest.WithOneReader(t, d.store, func() {
				sheets, err := d.Preview(r.Context(), printing.Request{Select: printing.NextBlank, Count: 1, Kinds: both[1:]})
				if err != nil {
					t.Error(err)
					return
				}
				url = sheets[0].Cells[0].URL
			})
		})).ServeHTTP(httptest.NewRecorder(), r)
		return url
	}
	none.want("opened as nas", url(none, "nas:8420"), "http://nas:8420/tapes/T001")
	none.want("a forged host", url(none, "evil.example.com"), "")
	none.want("a forged host with a setting", url(newDesk(t), "evil.example.com"), baseURL+"/tapes/T001")
}

// The answer to a request with an Idempotency-Key is kept up to 1 MB.
func TestTheLargestDocumentIsSmallEnough(t *testing.T) {
	t.Parallel()
	d := newDesk(t, "TAPESHELF_BASE_URL=https://tapes.a-rather-long-name.example.org:8420")
	d.tapes(printing.MaxTapes, 0, 1)
	started := time.Now()
	_, document := d.print(printing.Request{Select: printing.All, Kinds: both})
	t.Logf("%d bytes, about %v", len(document), time.Since(started)/4)
	if len(document) > 1<<20 {
		t.Errorf("the PDF with %d pairs has %d bytes", printing.MaxTapes, len(document))
	}
	started = time.Now()
	withInserts := []label.Kind{label.Cartridge, label.Insert}
	_, document = d.print(printing.Request{Select: printing.All, Kinds: withInserts})
	t.Logf("with inserts %d bytes, about %v", len(document), time.Since(started)/4)
	if len(document) > 1<<20 {
		t.Errorf("the PDF with %d inserts has %d bytes", printing.MaxTapes, len(document))
	}
	d.tapes(1, 0, 1)
	d.refused(fault.BadRequest, "", printing.Request{Select: printing.All, Kinds: both})
	where, _ := d.print(printing.Request{Select: printing.Unprinted, Kinds: both})
	d.want("the last one", where, "cartridge 44:T601, case 1:T601")
}
