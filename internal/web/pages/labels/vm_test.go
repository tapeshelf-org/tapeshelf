package labels

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// layoutWith returns the layout of the mockup after a change.
func layoutWith(kind label.Kind, change func(*label.Layout)) label.Layout {
	l := label.Default(kind)
	l.Version, l.NextFree, l.ShiftX, l.ShiftY = 4, map[label.Kind]int{label.Cartridge: 5, label.Case: 3, label.Insert: 1}[kind], 0.3, -0.5
	change(&l)
	return l
}

func same(*label.Layout) {}

// sheetsFor lays out the labels of n tapes, from T001 on.
func sheetsFor(t *testing.T, l label.Layout, n int, url string) sheets {
	t.Helper()
	var all []label.Label
	for i := range n {
		one := label.Label{Number: fmt.Sprintf("T%03d", i+1), Barcode: fmt.Sprintf("T%05dL5", i+1), Generation: 5}
		if url != "" {
			one.URL = url + one.Number
		}
		all = append(all, one)
	}
	made, err := l.Sheets(all)
	if err != nil {
		t.Fatal(err)
	}
	return sheets{kind: l.Kind, layout: l, sheets: made}
}

func TestWhereTheLabelsGo(t *testing.T) {
	tests := []struct {
		first, n, pictures int
		place, more        string
	}{
		{5, 4, 1, "labels 5–8 of this sheet · 43 left on it after this print", ""},
		{51, 1, 1, "label 51 of this sheet · 0 left on it after this print", ""},
		{5, 0, 1, "Nothing to print on this sheet.", ""},
		{50, 5, 2, "from label 50 of the first sheet on · 2 sheets · 48 left on it after this print", ""},
		{1, 200, 3, "from label 1 of the first sheet on · 4 sheets · 4 left on it after this print", "and 1 sheet more"},
	}
	for _, tt := range tests {
		l := layoutWith(label.Cartridge, func(l *label.Layout) { l.NextFree = tt.first })
		vm := newKind(sheetsFor(t, l, tt.n, ""))
		if vm.Place != tt.place || vm.More != tt.more || len(vm.Pictures) != tt.pictures {
			t.Errorf("%d labels from %d on: %q, %q and %d pictures\nwant %q, %q and %d", tt.n, tt.first, vm.Place, vm.More, len(vm.Pictures), tt.place, tt.more, tt.pictures)
		}
	}
}

func TestButtons(t *testing.T) {
	cartridges, cases, inserts := layoutWith(label.Cartridge, same), layoutWith(label.Case, same), layoutWith(label.Insert, same)
	failed := sheets{kind: label.Cartridge, layout: cartridges, err: fault.New(fault.Conflict, "No.")}
	old := func(n int) sheets {
		var all []label.Label
		for i := range n {
			all = append(all, label.Label{Number: fmt.Sprintf("T%03d", i+1), Generation: 5, Main: "T012", MainName: "PS5 Vol. 1–3"})
		}
		l := layoutWith(label.OldTape, func(l *label.Layout) { l.NextFree = 1 })
		made, err := l.Sheets(all)
		if err != nil {
			t.Fatal(err)
		}
		return sheets{kind: label.OldTape, layout: l, sheets: made}
	}
	tests := []struct {
		prints []sheets
		want   string
	}{
		{[]sheets{sheetsFor(t, cartridges, 4, ""), sheetsFor(t, cases, 4, "")},
			"PDF for 4 pairs=cartridge case, Only cartridge labels=cartridge, Only case labels=case"},
		{[]sheets{sheetsFor(t, cartridges, 1, ""), sheetsFor(t, cases, 1, "")},
			"PDF for 1 pair=cartridge case, Only cartridge labels=cartridge, Only case labels=case"},
		{[]sheets{sheetsFor(t, cartridges, 1, ""), sheetsFor(t, cases, 2, "")},
			"PDF for 1 cartridge label and 2 case labels=cartridge case, Only cartridge labels=cartridge, Only case labels=case"},
		{[]sheets{sheetsFor(t, cartridges, 0, ""), sheetsFor(t, cases, 2, "")}, "PDF for 2 case labels=case"},
		{[]sheets{failed, sheetsFor(t, cases, 2, "")}, "PDF for 2 case labels=case"},
		{[]sheets{sheetsFor(t, cartridges, 0, ""), sheetsFor(t, cases, 0, "")}, ""},
		{[]sheets{sheetsFor(t, cartridges, 4, ""), sheetsFor(t, inserts, 4, "")},
			"PDF for 4 pairs=cartridge insert, Only cartridge labels=cartridge, Only inserts=insert"},
		{[]sheets{sheetsFor(t, cartridges, 0, ""), sheetsFor(t, inserts, 1, "")}, "PDF for 1 insert=insert"},
		// Stickers for old tapes have a button of their own, which is the first one only alone.
		{[]sheets{old(3)}, "PDF for 3 old tape stickers=old_tape"},
		{[]sheets{sheetsFor(t, cartridges, 0, ""), sheetsFor(t, cases, 0, ""), old(1)}, "PDF for 1 old tape sticker=old_tape"},
		{[]sheets{sheetsFor(t, cartridges, 2, ""), sheetsFor(t, cases, 2, ""), old(1)},
			"PDF for 2 pairs=cartridge case, Only cartridge labels=cartridge, Only case labels=case, PDF for 1 old tape sticker=old_tape"},
	}
	for _, tt := range tests {
		var got []string
		for i, b := range newButtons(tt.prints) {
			got = append(got, b.Label+"="+b.Kinds)
			if b.Primary != (i == 0) {
				t.Errorf("%s: primary is %t", b.Label, b.Primary)
			}
		}
		if text := strings.Join(got, ", "); text != tt.want {
			t.Errorf("the buttons are %s\nwant %s", text, tt.want)
		}
	}
}

// A destroyed tape cannot have a label, and the others can.
func TestTapesToPick(t *testing.T) {
	tapes := []library.Tape{
		{ID: "T001", Name: "PS5 Vol. 1", LabelPrinted: true}, {ID: "T002", Name: "PS4 Vol. 1", Condition: library.Lost}, {ID: "T003", Condition: library.Destroyed},
	}
	got := newTapes(choice{Tapes: []string{"T002"}}, tapes)
	want := []TapeVM{{Number: "T001", About: "PS5 Vol. 1"}, {Number: "T002", About: "PS4 Vol. 1 · not printed yet", Picked: true}}
	if !slices.Equal(got, want) {
		t.Errorf("the tapes are %+v, want %+v", got, want)
	}
}

// form returns what the browser sends for a form that nobody has touched.
func form(l label.Layout) url.Values {
	vm := newLayoutForm(l)
	values := url.Values{"version": {vm.Version}, "stock_before": {vm.StockBefore}}
	for _, s := range vm.Stocks {
		if s.Chosen {
			values.Set("stock", s.Value)
		}
	}
	for _, row := range vm.Rows {
		for _, f := range row {
			values.Set(f.Name, f.Value)
		}
	}
	if vm.Barcode {
		values.Set("barcode", "on")
	}
	if vm.SpineUp {
		values.Set("spine_up", "on")
	}
	return values
}

func TestLayoutsComeBackAsTheyWere(t *testing.T) {
	for _, l := range []label.Layout{
		layoutWith(label.Cartridge, same),
		layoutWith(label.Case, same),
		layoutWith(label.Cartridge, func(l *label.Layout) { l.Barcode, l.Width, l.GapX = true, 69.987654321, 1.0/3 }),
		label.Case.Stocks()[2].Layout,
		layoutWith(label.Insert, same),
		layoutWith(label.Insert, func(l *label.Layout) { l.SpineUp, l.Spine, l.Width, l.Left = true, 25, 230, 33.5 }),
	} {
		if got, err := readLayout(l.Kind, form(l)); err != nil || got != l {
			t.Errorf("%+v, %v\nwant %+v", got, err, l)
		}
	}
}

func TestTypedLayouts(t *testing.T) {
	was := layoutWith(label.Case, same)
	tests := map[string]struct {
		typed url.Values
		want  func(*label.Layout)
		err   string
	}{
		"sizes":          {url.Values{"width_mm": {"90,5"}, "shift_y_mm": {"-1"}, "rows": {"3"}}, func(l *label.Layout) { l.Width, l.ShiftY, l.Rows = 90.5, -1, 3 }, ""},
		"other sheets":   {url.Values{"stock": {"2x5"}, "width_mm": {"wide"}}, func(l *label.Layout) { l.Height, l.Rows, l.Top, l.NextFree = 57, 5, 6, 1 }, ""},
		"custom":         {url.Values{"stock": {"custom"}}, same, ""},
		"no such sheets": {url.Values{"stock": {"9x9"}}, same, ""},
		"barcode":        {url.Values{"barcode": {"on"}}, func(l *label.Layout) { l.Barcode = true }, ""},
		"no length":      {url.Values{"top_mm": {"high"}}, nil, "top_mm must be a length in millimetres, such as 16.9."},
		"nothing":        {url.Values{"columns": {""}}, nil, "columns must be a whole number."},
		"half a label":   {url.Values{"next_free": {"2.5"}}, nil, "next_free must be a whole number."},
	}
	for name, tt := range tests {
		values := form(was)
		for field, v := range tt.typed {
			values[field] = v
		}
		got, err := readLayout(label.Case, values)
		if tt.err != "" {
			if err == nil || err.Error() != tt.err {
				t.Errorf("%s: %v, want %s", name, err, tt.err)
			}
			continue
		}
		want := was
		tt.want(&want)
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v\nwant %+v", name, got, err, want)
		}
	}
}

// Other sheets stay chosen while another field has an error. The sizes in the form are
// still the old ones then, and must not win when the error is gone.
func TestOtherSheetsSurviveAnError(t *testing.T) {
	typed := form(layoutWith(label.Case, same))
	typed.Set("stock", "2x5")
	typed.Set("shift_x_mm", "left")
	_, err := readLayout(label.Case, typed)
	if fieldOf(err) != "shift_x_mm" {
		t.Fatalf("the error is %v", err)
	}
	vm := typedLayoutForm(label.Case, typed, "shift_x_mm", "")
	typed.Set("stock", vm.Stock)
	typed.Set("stock_before", vm.StockBefore)
	typed.Set("shift_x_mm", "1")
	if l, err := readLayout(label.Case, typed); err != nil || l.Rows != 5 || l.ShiftX != 1 {
		t.Errorf("the sheet is %+v, %v", l, err)
	}
}

func TestLayoutForms(t *testing.T) {
	golden.Check(t, "layout-cartridge", LayoutForm(newLayoutForm(layoutWith(label.Cartridge, same))))
	golden.Check(t, "layout-case-custom", CaseBox(newLayoutForm(layoutWith(label.Case, func(l *label.Layout) { l.Top, l.NextFree = 12, 1 }))))
	insert := form(layoutWith(label.Insert, func(l *label.Layout) { l.SpineUp = true }))
	insert.Set("width_mm", "300")
	golden.Check(t, "layout-insert-typed", CaseBox(typedLayoutForm(label.Insert, insert, "width_mm", "width_mm must be at most 278.4 mm.")))
	typed := form(layoutWith(label.Cartridge, same))
	typed.Set("width_mm", `7"5`)
	golden.Check(t, "layout-typed", LayoutForm(typedLayoutForm(label.Cartridge, typed, "width_mm", "width_mm must be a length in millimetres, such as 16.9.")))
	typed.Set("barcode", "on")
	golden.Check(t, "layout-barcode-error", LayoutForm(typedLayoutForm(label.Cartridge, typed, "barcode", "barcode needs a label that is at least 68 mm wide.")))
	golden.Check(t, "layout-old-tape", box(newLayoutForm(layoutWith(label.OldTape, func(l *label.Layout) { l.NextFree = 7 }))))
}

func TestPreviews(t *testing.T) {
	cartridges, cases := layoutWith(label.Cartridge, same), layoutWith(label.Case, same)
	conflict := sheets{kind: label.Cartridge, layout: cartridges, err: fault.New(fault.Conflict, "A barcode contains the generation of the tape.")}
	golden.Check(t, "preview-one-kind", Preview(newPreview([]sheets{conflict, sheetsFor(t, cases, 1, "https://tapes.example.org/tapes/")})))
	vm := newPreview([]sheets{sheetsFor(t, cartridges, 1, ""), sheetsFor(t, cases, 1, "")})
	if !vm.NoQR || len(vm.Pair) != 2 {
		t.Errorf("without an address: NoQR is %t, and the pair has %d pictures", vm.NoQR, len(vm.Pair))
	}
	inserts := sheetsFor(t, layoutWith(label.Insert, same), 5, "")
	if k := newKind(inserts); k.About != "225 × 108 mm, spine 22 mm · one per A4, on its side" || k.Place != "5 sheets of plain paper · cut at the corner marks, fold at the dashes" ||
		k.More != "and 3 sheets more" || !k.Wide {
		t.Errorf("the sheets of inserts are %q, %q, %q", k.About, k.Place, k.More)
	}
	if vm := newPreview([]sheets{sheetsFor(t, cartridges, 1, ""), inserts}); !vm.NoQR || !vm.WidePair || len(vm.Pair) != 2 {
		t.Errorf("with inserts: NoQR is %t, WidePair is %t, and the pair has %d pictures", vm.NoQR, vm.WidePair, len(vm.Pair))
	}
	if vm := newPreview([]sheets{sheetsFor(t, cartridges, 1, ""), sheetsFor(t, cases, 0, "")}); vm.NoQR || len(vm.Pair) != 1 {
		t.Errorf("without case labels: NoQR is %t, and the pair has %d pictures", vm.NoQR, len(vm.Pair))
	}
	// Stickers for old tapes never have a QR code, also with an address.
	l := layoutWith(label.OldTape, func(l *label.Layout) { l.NextFree = 1 })
	stickers, err := l.Sheets([]label.Label{{Number: "T002", Generation: 5, Main: "T012", MainName: "PS4 Vol. 1", URL: "https://tapes.example.org/tapes/T002"}})
	if err != nil {
		t.Fatal(err)
	}
	old := sheets{kind: label.OldTape, layout: l, sheets: stickers}
	for name, prints := range map[string][]sheets{
		"alone":            {old},
		"with case labels": {sheetsFor(t, cartridges, 1, ""), sheetsFor(t, cases, 1, "https://tapes.example.org/tapes/"), old},
	} {
		if vm := newPreview(prints); vm.NoQR {
			t.Errorf("stickers for old tapes %s: NoQR is true", name)
		}
	}
	golden.Check(t, "preview-old-tapes", Preview(newPreview([]sheets{old})))
	if vm := newPreview([]sheets{sheetsFor(t, cases, 1, ""), old}); !vm.NoQR {
		t.Error("case labels without an address next to stickers: NoQR is false")
	}
}

// Names come from the user, and the pictures go into the page as they are.
func TestNamesAreEscaped(t *testing.T) {
	l := label.Default(label.Case)
	nasty := `<img src=x onerror="alert(1)">`
	made, err := l.Sheets([]label.Label{{Number: "T001", Generation: 5, Collection: nasty, Colour: "blue"}})
	if err != nil {
		t.Fatal(err)
	}
	tapes := []library.Tape{{ID: "T001", Name: nasty}}
	vm := newPage(choice{Select: printing.Chosen, Tapes: []string{"T001"}}, tapes, []sheets{{kind: label.Case, layout: l, sheets: made}}, 0, "T002")
	var b strings.Builder
	if err := Preview(vm.Preview).Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	if err := ChoiceForm(vm.Choice).Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	if html := b.String(); strings.Contains(html, "<img") || strings.Count(html, "&lt;img") < 2 {
		t.Error("a name is not escaped, or not there")
	}
}
