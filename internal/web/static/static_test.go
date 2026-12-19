package static

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func get(version, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("version", version)
	r.SetPathValue("path", path)
	rec := httptest.NewRecorder()
	Serve(rec, r)
	return rec
}

func TestServe(t *testing.T) {
	const forever = "public, max-age=31536000, immutable"
	tests := []struct {
		version, path     string
		status            int
		mime, cacheHeader string
	}{
		{Version, "app.css", http.StatusOK, "text/css; charset=utf-8", forever},
		{Version, "app.js", http.StatusOK, "text/javascript; charset=utf-8", forever},
		{Version, "favicon.svg", http.StatusOK, "image/svg+xml", forever},
		{Version, "fonts/InterVariable.woff2", http.StatusOK, "font/woff2", forever},
		{"older", "app.css", http.StatusOK, "text/css; charset=utf-8", "no-store"},
		{Version, "missing.css", http.StatusNotFound, "text/plain; charset=utf-8", ""},
		{Version, "fonts", http.StatusNotFound, "text/plain; charset=utf-8", ""},
		{Version, "", http.StatusNotFound, "text/plain; charset=utf-8", ""},
		{Version, "../static.go", http.StatusNotFound, "text/plain; charset=utf-8", ""},
	}
	for _, tt := range tests {
		rec := get(tt.version, tt.path)
		if rec.Code != tt.status {
			t.Errorf("%s/%s: status = %d, want %d", tt.version, tt.path, rec.Code, tt.status)
		}
		if got := rec.Header().Get("Content-Type"); got != tt.mime {
			t.Errorf("%s/%s: Content-Type = %q, want %q", tt.version, tt.path, got, tt.mime)
		}
		if got := rec.Header().Get("Cache-Control"); got != tt.cacheHeader {
			t.Errorf("%s/%s: Cache-Control = %q, want %q", tt.version, tt.path, got, tt.cacheHeader)
		}
	}
}

func TestVersionChangesWithNameAndContent(t *testing.T) {
	seen := map[string]bool{}
	for _, files := range []fstest.MapFS{
		{"a.css": {Data: []byte("a")}},
		{"a.css": {Data: []byte("b")}},
		{"b.css": {Data: []byte("a")}},
		{"a.css": {Data: []byte("a")}, "b.css": {Data: []byte("a")}},
	} {
		seen[version(files)] = true
	}
	if len(seen) != 4 {
		t.Errorf("4 different sets of files have %d versions", len(seen))
	}
}

var (
	cssURL      = regexp.MustCompile(`url\("?([^")]+)"?\)`)
	tokenUse    = regexp.MustCompile(`var\((--[\w-]+)`)
	tokenDefine = regexp.MustCompile(`(?m)^\s*(--[\w-]+):`)
)

// TestStyleSheetReferences finds a misspelt token and a missing font, which a
// browser ignores silently, and anything that would come from the internet.
func TestStyleSheetReferences(t *testing.T) {
	defined := map[string]bool{}
	for _, m := range tokenDefine.FindAllStringSubmatch(read(t, "tokens.css"), -1) {
		defined[m[1]] = true
	}
	sheets, err := fs.Glob(files, "*.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, sheet := range sheets {
		css := read(t, sheet)
		for _, m := range tokenUse.FindAllStringSubmatch(css, -1) {
			if !defined[m[1]] {
				t.Errorf("%s uses %s, which tokens.css does not define", sheet, m[1])
			}
		}
		for _, m := range cssURL.FindAllStringSubmatch(css, -1) {
			if _, err := fs.Stat(files, path.Join(path.Dir(sheet), m[1])); err != nil {
				t.Errorf("%s refers to %s, which is not a file here", sheet, m[1])
			}
		}
		if strings.Contains(css, "@import") {
			t.Errorf("%s uses @import; add a <link> to the shell", sheet)
		}
	}
}

// TestVendoredScripts checks without npm what the step "vendored scripts" of
// `make lint` compares byte by byte.
func TestVendoredScripts(t *testing.T) {
	pinned, err := os.ReadFile("../../../tools/htmx/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var packages struct{ Dependencies map[string]string }
	if err := json.Unmarshal(pinned, &packages); err != nil {
		t.Fatal(err)
	}
	for script, version := range map[string]string{
		"htmax.min.js":    `version="` + packages.Dependencies["htmx.org"] + `"`,
		"sortable.min.js": `/*! Sortable ` + packages.Dependencies["sortablejs"] + ` `,
	} {
		if !strings.Contains(read(t, script), version) {
			t.Errorf("%s does not contain %q, the version in tools/htmx/package.json", script, version)
		}
	}

	list, err := os.ReadFile("../../../docs/dependencies.md")
	if err != nil {
		t.Fatal(err)
	}
	scripts, err := fs.Glob(files, "*.min.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range scripts {
		if sum := sha256.Sum256([]byte(read(t, script))); !strings.Contains(string(list), hex.EncodeToString(sum[:])) {
			t.Errorf("docs/dependencies.md does not have the SHA-256 of %s, which is %x", script, sum)
		}
	}
}

// TestFaviconHasTheAccentColour is here because an image cannot use a token.
func TestFaviconHasTheAccentColour(t *testing.T) {
	accent := regexp.MustCompile(`--accent: (#\w+);`).FindStringSubmatch(read(t, "tokens.css"))
	if accent == nil {
		t.Fatal("tokens.css does not define --accent")
	}
	if !strings.Contains(read(t, "favicon.svg"), `stroke="`+accent[1]+`"`) {
		t.Errorf("favicon.svg does not have the colour --accent, which is %s", accent[1])
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	content, err := fs.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
