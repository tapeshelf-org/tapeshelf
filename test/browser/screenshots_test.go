package browser

import (
	"bytes"
	"image/png"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/screenshots"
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
		t.Error("two pictures of the same page differ")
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

// TestScreens finds a name in the list that is wrong, and a mockup or a page that is
// missing. `make screenshots` renders the list, but not in the gating suite.
func TestScreens(t *testing.T) {
	mockups, err := filepath.Glob("../../design/screenshots/*.png")
	if err != nil {
		t.Fatal(err)
	}
	pages, shown := accesstest.As(accesstest.Owner, demo.New(slog.New(slog.DiscardHandler), true)), map[string]bool{}
	for _, s := range screenshots.Screens {
		rec := httptest.NewRecorder()
		if pages.ServeHTTP(rec, httptest.NewRequest("GET", s.URL, nil)); rec.Code != 200 {
			t.Errorf("%s answers %d", s.URL, rec.Code)
		}
		if s.Mockup == "" {
			continue
		}
		shown[s.Mockup+".png"] = true
		if _, err := os.Stat(filepath.Join("../../design/screenshots", s.Mockup+".png")); err != nil {
			t.Errorf("the mockup of %s: %v", s.URL, err)
		}
	}
	for _, name := range screenshots.Waiting {
		if shown[name+".png"] {
			t.Errorf("%s is in Screens, so it does not wait for its page", name)
		}
		shown[name+".png"] = true
	}
	for _, path := range mockups {
		if !shown[filepath.Base(path)] {
			t.Errorf("%s is not in the list", path)
		}
	}
}
