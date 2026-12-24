package browser

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/browser/screenshots"
)

func TestScreenshots(t *testing.T) {
	t.Parallel()
	mockups, err := filepath.Abs("../../design/screenshots")
	if err != nil {
		t.Fatal(err)
	}
	server := serve(t, application(t))
	screens := []screenshots.Screen{{URL: routes.Setup(), Mockup: "01-SetupDrive"}}

	var pictures [2][]byte
	out := filepath.Join(t.TempDir(), "out")
	for i := range pictures {
		if err := screenshots.Write(browser(), server, screens, mockups, out); err != nil {
			t.Fatal(err)
		}
		if pictures[i], err = os.ReadFile(filepath.Join(out, "01-SetupDrive.png")); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(pictures[0], pictures[1]) {
		t.Errorf("two pictures of the same page differ: %s. %s", difference(t, pictures[0], pictures[1]), keep(t, pictures[:]))
	}
	config, err := png.DecodeConfig(bytes.NewReader(pictures[0]))
	if err != nil {
		t.Fatal(err)
	}
	if config.Width != 1280 {
		t.Errorf("the picture is %d px wide, want 1280 like the mockup", config.Width)
	}

	// The page shows both pictures. open also fails the test if one is missing.
	p := open(t, (&url.URL{Scheme: "file", Path: filepath.Join(out, "index.html")}).String())
	widths := value[[]int](p, `[...document.images].map(i => i.naturalWidth)`)
	if len(widths) != 2 || widths[0] != 1280 || widths[1] != 1280 {
		t.Errorf("the pictures on the page are %v px wide, want the mockup and the screen with 1280 each", widths)
	}
}

// difference says where two pictures differ and how much, because the reason may not come back
// when somebody looks for it: a few pale pixels are the work of the browser, and a whole line
// of text is a page that moves.
func difference(t *testing.T, first, second []byte) string {
	t.Helper()
	var pictures [2]image.Image
	for i, data := range [][]byte{first, second} {
		var err error
		if pictures[i], err = png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	a, b := pictures[0], pictures[1]
	if a.Bounds() != b.Bounds() {
		return fmt.Sprintf("one is %v, the other %v", a.Bounds().Size(), b.Bounds().Size())
	}
	var place image.Rectangle
	pixels, most := 0, 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			p, q := color.NRGBAModel.Convert(a.At(x, y)).(color.NRGBA), color.NRGBAModel.Convert(b.At(x, y)).(color.NRGBA)
			if p == q {
				continue
			}
			place = place.Union(image.Rect(x, y, x+1, y+1))
			pixels++
			for _, d := range []int{int(p.R) - int(q.R), int(p.G) - int(q.G), int(p.B) - int(q.B), int(p.A) - int(q.A)} {
				most = max(most, d, -d)
			}
		}
	}
	return fmt.Sprintf("%d pixels in %v, by at most %d of 255", pixels, place, most)
}

// keep saves pictures where they stay after the test, and says where that is.
func keep(t *testing.T, pictures [][]byte) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tapeshelf-pictures-")
	if err != nil {
		t.Fatal(err)
	}
	for i, data := range pictures {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.png", i+1)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return "They are kept in " + dir
}

func TestDifference(t *testing.T) {
	picture := func(width int, change func(*image.NRGBA)) []byte {
		m := image.NewNRGBA(image.Rect(0, 0, width, 10))
		change(m)
		var data bytes.Buffer
		if err := png.Encode(&data, m); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	grey := func(x, y int, v uint8) func(*image.NRGBA) {
		return func(m *image.NRGBA) { m.SetNRGBA(x, y, color.NRGBA{v, v, v, 255}) }
	}
	plain := picture(20, grey(3, 4, 100))
	for _, tt := range []struct {
		name   string
		second []byte
		want   string
	}{
		{"a pale pixel", picture(20, grey(3, 4, 105)), "1 pixels in (3,4)-(4,5), by at most 5 of 255"},
		{"two places", picture(20, func(m *image.NRGBA) { grey(3, 4, 90)(m); grey(7, 8, 1)(m) }), "2 pixels in (3,4)-(8,9), by at most 255 of 255"},
		{"another size", picture(21, grey(3, 4, 100)), "one is (20,10), the other (21,10)"},
	} {
		if got := difference(t, plain, tt.second); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestScreens finds a page of the list that is missing. `make screenshots` renders the
// list, but not in the gating suite. The tests of the package demo compare its mockups
// with design/.
func TestScreens(t *testing.T) {
	t.Parallel()
	pages := accesstest.As(accesstest.Owner, demo.New(slog.New(slog.DiscardHandler), true))
	for _, s := range screenshots.Screens {
		rec := httptest.NewRecorder()
		if pages.ServeHTTP(rec, httptest.NewRequest("GET", s.URL, nil)); rec.Code != 200 {
			t.Errorf("%s answers %d", s.URL, rec.Code)
		}
	}
}
