package browser

import (
	"net/http"
	"path"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestDevUI loads the catalogue, which has every primitive. It fails also when
// the page writes an error to the console; see open.
func TestDevUI(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, application(t))+routes.DevUI())

	type asset struct {
		Name   string
		Status int
	}
	loaded := map[string]int{}
	for _, a := range value[[]asset](p, `performance.getEntriesByType("resource")
		.map(e => ({Name: new URL(e.name).pathname, Status: e.responseStatus}))`) {
		loaded[path.Base(a.Name)] = a.Status
	}
	for _, name := range []string{"tokens.css", "app.css", "InterVariable.woff2", "JetBrainsMono-Regular.woff2"} {
		if loaded[name] != http.StatusOK {
			t.Errorf("%s: status %d, want 200 (0: the page did not load it)", name, loaded[name])
		}
	}
	// A browser asks for the icon whenever it likes, or never. Decoding it fails
	// when it is missing or not an image.
	value[any](p, `(() => {
		const icon = new Image();
		icon.src = document.querySelector("link[rel=icon]").href;
		return icon.decode();
	})()`)
}
