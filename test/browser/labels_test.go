package browser

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The preview of a sheet of labels must show the text as it is printed. The place
// of every character comes from the fonts in internal/label, which the PDF has, so
// the fonts of the page must have the same widths. Only a browser measures them,
// and only a browser applies the content security policy to the SVG.
func TestLabelPreviewHasTheWidthsOfThePrint(t *testing.T) {
	t.Parallel()
	layout := label.Default(label.Case)
	sheets, err := layout.Sheets([]label.Label{{
		Number: "T101", Generation: 5, Collection: `Zażółć gęślą jaźń & <b>`, Colour: "magenta", Volume: 1, CopyNumber: 2, CopyOf: "T001",
		Contents: "38 items · WAVE To. fi 1:1 → Straße, Привет", URL: "https://tapes.example.org/tapes/T101",
	}})
	if err != nil {
		t.Fatal(err)
	}
	pages, svg := application(t), sheets[0].SVG()
	p := open(t, serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			pages.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><title>Labels</title><link rel="icon" href="%s"><link rel="stylesheet" href="%s">%s`,
			routes.Static("favicon.svg"), routes.Static("app.css"), svg)
	})))

	if n := value[int](p, `document.querySelectorAll(".label-print text").length`); n != len(sheets[0].Cells[0].Lines) {
		t.Fatalf("the sheet has %d texts, want those of the label: %q", n, sheets[0].Cells[0].Lines)
	}
	// Neither the policy nor the style sheet may take the colours away.
	if fills := value[string](p, `[...document.querySelectorAll(".label-band, .label-print text")].slice(0, 3).map(e => getComputedStyle(e).fill).join()`); fills != "rgb(162, 60, 122),rgb(255, 255, 255),rgb(0, 0, 0)" {
		t.Errorf("the band, the collection and the number have the colours %s", fills)
	}
	// The font is as large as 4 mm or more, and a character may be off by a
	// hundredth of that: the PDF rounds widths to thousandths.
	off := value[string](p, `[...document.querySelectorAll(".label-print text")].flatMap(text => {
		const size = parseFloat(text.getAttribute("font-size"));
		return [...text.textContent].slice(0, -1).flatMap((character, i) => {
			const start = text.getStartPositionOfChar(i).x;
			const difference = (text.getEndPositionOfChar(i).x - text.getStartPositionOfChar(i + 1).x) / size;
			return Math.abs(difference) > 0.01 ? [character + " in " + text.textContent + ": " + difference.toFixed(3)] : [];
		});
	}).join("\n")`)
	if off != "" {
		t.Errorf("characters that are wider or narrower than in the PDF, as a part of the size:\n%s", off)
	}
}

// labelsSite is the page Print labels with the tapes T001 and T002.
type labelsSite struct {
	*page
	requests *recorder
}

func openLabels(t *testing.T) *labelsSite {
	t.Helper()
	shelf := newShelf(t, nil)
	if _, err := catalog.New(shelf.store).AddCollection(t.Context(), catalog.Collection{
		Slug: "games", Name: "Games", LabelName: "Retro Games", Kind: "archive", Colour: "magenta", CreatedAt: catalogtest.Now,
	}); err != nil {
		t.Fatal(err)
	}
	err := shelf.tapes.Change(t.Context(), func(tx *library.Tx) error {
		for n := int64(1); n <= 2; n++ {
			_, err1 := tx.Reserve(n, library.Target{Collection: "games", Copy: 1})
			begun, err2 := tx.Begin(n, tape.Tape{Cartridge: fmt.Sprint("C", n), Generation: 5})
			_, err3 := tx.Formatted(n, tape.VolumeInfo{UUID: fmt.Sprint("U", n), Barcode: begun.Barcode}, tape.Usage{Capacity: 100, Free: 90})
			if err := errors.Join(err1, err2, err3); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &labelsSite{requests: record(behindGate(t, shelf.pages))}
	s.page = open(t, serve(t, s.requests)+routes.Labels())
	s.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	return s
}

// replace types a text over that of a field and leaves the field.
func (s *labelsSite) replace(selector, text string) {
	s.t.Helper()
	s.run(`document.querySelector("` + selector + `").select()`)
	s.do("type "+text, chromedp.SendKeys(chromedp.CSS(selector), text+kb.Tab))
}

const (
	labelsPreview = "#labels-preview"
	// secondNumber is where T002 is. The first label touches the edge of the paper, so
	// what is on it moves less.
	secondNumber = `[...document.querySelectorAll("#labels-preview .label-sheet text")].find(e => e.textContent === "T002").getBoundingClientRect().x`
)

// TestLabelsPreviewFollows changes the sheets and the choice. Nothing loads the page
// again, and nothing takes away what somebody has typed.
func TestLabelsPreviewFollows(t *testing.T) {
	t.Parallel()
	s := openLabels(t)
	s.waitUntil("two pairs are in the preview", shows(labelsPreview, "labels 1–2 of this sheet"))
	s.run(`window.same = true; window.was = ` + secondNumber)

	s.replace("#labels-cartridge-shift_x_mm", "5")
	s.waitUntil("the preview moves to the right", secondNumber+` > window.was + 3`)
	s.waitUntil("the field has the length with its unit", `document.querySelector("#labels-cartridge-shift_x_mm").value === "+5 mm"`)
	if id := value[string](s.page, `document.activeElement.id`); id != "labels-cartridge-shift_y_mm" {
		t.Errorf("the focus is on %q, want it on the next field", id)
	}

	// Three labels of 75 mm do not fit. The text stays until the number of columns is right.
	s.expect("/labels/layouts/cartridge: status 400")
	s.replace("#labels-cartridge-width_mm", "75")
	s.waitUntil("the message is at the columns", shows("#labels-cartridge-columns-error", "Columns do not fit"))
	if typed := value[string](s.page, `document.querySelector("#labels-cartridge-width_mm").value`); typed != "75" {
		t.Errorf("the width is %q after the error", typed)
	}
	s.replace("#labels-cartridge-columns", "2")
	s.waitUntil("the preview has the new sheet", shows(labelsPreview, "75 × 16.9 mm · 34 per A4 (2 × 17)"))
	s.waitUntil("the message is gone", `!document.querySelector("#labels-cartridge-columns-error")`)
	s.waitUntil("the choice of sheets says that these are others", `document.querySelector("#labels-cartridge-stock").value === "custom"`)

	// A known kind of sheet replaces all the sizes, also the typed ones.
	s.run(`const sheets = document.querySelector("#labels-cartridge-stock"); sheets.value = "3x17"; sheets.dispatchEvent(new Event("change", {bubbles: true}))`)
	s.waitUntil("the sizes are back", `document.querySelector("#labels-cartridge-width_mm").value === "70 mm" && document.querySelector("#labels-cartridge-columns").value === "3"`)

	s.click(`input[value="tapes"]`)
	s.waitUntil("the tapes are there", shows("#labels-choice", "Choose at least one tape."))
	s.click(`input[value="T002"]`)
	s.waitUntil("one pair is in the preview", shows(labelsPreview, "label 1 of this sheet"))
	s.waitUntil("the address has the choice", `location.search === "?select=tapes&tapes=T002"`)
	if !value[bool](s.page, `window.same === true && document.querySelector('input[value="T002"]') === document.activeElement`) {
		t.Error("the page was loaded again, or the focus is lost")
	}

	// Enter must not print: labels count as printed as soon as there is a PDF.
	s.click(`input[value="next_blank"]`)
	s.waitUntil("the page asks how many", `document.querySelector("#labels-count")`)
	s.run(`document.querySelector("#labels-count").select()`)
	s.do("type 3 and Enter", chromedp.SendKeys(chromedp.CSS("#labels-count"), "3"+kb.Enter))
	s.waitUntil("three pairs are in the preview", shows(labelsPreview, "labels 1–3 of this sheet"))
	if n := len(s.requests.all("POST " + routes.LabelsPDF())); n > 0 {
		t.Errorf("Enter has made %d PDFs", n)
	}
}

// TestQuickChangesOfTheSheets changes a second field before the first one is saved. Both
// are in one form with one version, so the second request must have the new one.
func TestQuickChangesOfTheSheets(t *testing.T) {
	t.Parallel()
	s := openLabels(t)
	s.run(`for (const [axis, value] of [["x", "2"], ["y", "3"]]) {
		const field = document.querySelector(` + "`#labels-cartridge-shift_${axis}_mm`" + `);
		field.value = value;
		field.dispatchEvent(new Event("change", {bubbles: true}));
	}`)
	s.waitUntil("both are saved", `document.querySelector("#labels-cartridge-shift_x_mm").value === "+2 mm" && document.querySelector("#labels-cartridge-shift_y_mm").value === "+3 mm"`)
}

// TestLabelsPDF presses the button as somebody who double-clicks everything. The second
// request would take the first PDF away, and find nothing left to print.
func TestLabelsPDF(t *testing.T) {
	t.Parallel()
	s := openLabels(t)
	s.run(`window.same = true`)
	s.doubleClick(`button[value="cartridge case"]`)
	s.waitUntil("the page knows that the labels are printed", shows("#labels-choice", "Every tape has its labels."))
	s.waitUntil("the sheets go on behind them", `document.querySelector("#labels-case-next_free").value === "3"`)
	s.waitUntil("the preview shows them as used", `document.querySelectorAll(".label-used").length === 4`)
	if n := len(s.requests.all("POST " + routes.LabelsPDF())); n != 1 || !value[bool](s.page, `window.same === true`) {
		t.Errorf("there were %d requests for a PDF, want one and the same page", n)
	}
}

// TestLabelsOnAPhone looks for a picture or a field that is wider than the window.
func TestLabelsOnAPhone(t *testing.T) {
	t.Parallel()
	s := openLabels(t)
	s.do("make the window narrow", chromedp.EmulateViewport(390, 800))
	const wide = `[...document.querySelectorAll("#shell-main *")].filter(e => e.getBoundingClientRect().right > 391).map(e => e.tagName + "." + e.className).join()`
	if found := value[string](s.page, wide); found != "" {
		t.Errorf("wider than the window: %s", found)
	}
}
