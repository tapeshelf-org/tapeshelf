package golden

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPretty(t *testing.T) {
	tests := []struct{ name, source, want string }{
		{
			"elements",
			`<!doctype html><ul class="a"><li>one</li><li><b>two</b></li></ul><br>`,
			`<!doctype html>
<ul class="a">
  <li>one</li>
  <li>
    <b>two</b>
  </li>
</ul>
<br>
`,
		},
		{
			"white space that is part of the HTML",
			"<p>Jobs <b>1</b> <i>2</i>\n</p><p> a  b </p>",
			`<p>
  Jobs&#32;
  <b>1</b>&#32;
  <i>2</i>&#32;
</p>
<p>&#32;a b&#32;</p>
`,
		},
		{
			"escaped text stays escaped",
			`<a href="/?a=1&amp;b=2">&lt;script&gt; &amp; co</a>`,
			`<a href="/?a=1&amp;b=2">&lt;script&gt; &amp; co</a>
`,
		},
		{
			"verbatim elements",
			"<div><pre>a\n  <b>b</b>\n</pre><script>if (a < b) {\n}</script></div>",
			"<div>\n  <pre>a\n  <b>b</b>\n</pre>\n  <script>if (a < b) {\n}</script>\n</div>\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pretty(tt.source)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("pretty(%q) =\n%s\nwant\n%s", tt.source, got, tt.want)
			}
		})
	}
}

func TestPrettyRefusesTagsThatDoNotMatch(t *testing.T) {
	for _, source := range []string{"<div><p></div></p>", "<div><p></p>", "</div>"} {
		if got, err := pretty(source); err == nil {
			t.Errorf("pretty(%q) = %q, want an error", source, got)
		}
	}
}

func TestDiff(t *testing.T) {
	a := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n13\n14"
	b := "1\n2\n3\n4\nfive\n6\n7\n8\n9\n10\n11\n12\n13\n14\n15"
	want := `@@ line 2 @@
  2
  3
  4
- 5
+ five
  6
  7
  8
@@ line 12 @@
  12
  13
  14
+ 15
`
	if got := diff(a, b); got != want {
		t.Errorf("diff =\n%s\nwant\n%s", got, want)
	}
}

const page = "<p>one</p>\n"

// newFiles returns the state for a package whose golden files have this content.
func newFiles(t *testing.T, update bool, content map[string]string) *files {
	t.Helper()
	f := &files{root: t.TempDir(), dir: "layout", update: update, used: map[string]string{}}
	for name, html := range content {
		if err := os.MkdirAll(filepath.Join(f.root, f.dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.root, f.dir, name), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// wantError checks that err mentions every part; without parts it must be nil.
func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		if len(parts) > 0 {
			t.Errorf("got no error, want one with %q", parts)
		}
		return
	}
	if len(parts) == 0 {
		t.Errorf("got the error %v, want none", err)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the error does not contain %q:\n%v", part, err)
		}
	}
}

func TestCheckAcceptsTheGoldenFile(t *testing.T) {
	f := newFiles(t, false, map[string]string{"page.html": page})
	wantError(t, f.check("page", page))
	wantError(t, f.finish())
}

func TestCheckShowsADiff(t *testing.T) {
	f := newFiles(t, false, map[string]string{"page.html": page})
	wantError(t, f.check("page", "<p>two</p>\n"), "layout/page.html", "- <p>one</p>", "+ <p>two</p>", "make golden-update")
}

func TestCheckDoesNotCreateAMissingFile(t *testing.T) {
	f := newFiles(t, false, nil)
	wantError(t, f.check("page", page), "layout/page.html does not exist", "make golden-update")
	if _, err := os.Stat(filepath.Join(f.root, f.dir)); err == nil {
		t.Error("a test run created the directory")
	}
}

func TestFinishReportsAnUnusedFile(t *testing.T) {
	f := newFiles(t, false, map[string]string{"page.html": page, "old.html": page})
	wantError(t, f.check("page", page))
	wantError(t, f.finish(), "no test uses layout/old.html", "make golden-update")
}

func TestTwoTestsCannotShareAFile(t *testing.T) {
	f := newFiles(t, true, nil)
	wantError(t, f.check("page", page))
	wantError(t, f.check("page", page))
	wantError(t, f.check("page", "<p>two</p>\n"), "two tests use layout/page.html")
}

func TestUpdateWritesUsedAndRemovesUnusedFiles(t *testing.T) {
	f := newFiles(t, true, map[string]string{"page.html": "stale", "old.html": page})
	wantError(t, f.check("page", page))
	wantError(t, f.check("new", page))
	wantError(t, f.finish())
	for name, want := range map[string]string{"page.html": page, "new.html": page, "old.html": ""} {
		got, _ := os.ReadFile(filepath.Join(f.root, f.dir, name))
		if string(got) != want {
			t.Errorf("%s contains %q, want %q", name, got, want)
		}
	}
}

// TestEveryGoldenFileHasAPackage covers the case that Main cannot: a package
// that no longer exists or no longer calls it.
func TestEveryGoldenFileHasAPackage(t *testing.T) {
	const root = "../.."
	checked := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".html") {
			return err
		}
		dir := filepath.Dir(path)
		if checked[dir] {
			return nil
		}
		checked[dir] = true
		for _, pkg := range []string{filepath.Join(root, webDir, dir), filepath.Join(root, dir)} {
			tests, err := filepath.Glob(filepath.Join(pkg, "*_test.go"))
			if err != nil {
				return err
			}
			for _, file := range tests {
				source, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				if strings.Contains(string(source), "golden.Main(") {
					return nil
				}
			}
		}
		t.Errorf("no package has golden files in test/golden/%s; delete the directory", dir)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
