package browser

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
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
	pages, svg := application(t), label.SVG(sheets[0])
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
