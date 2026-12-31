// Package golden compares rendered templates with the HTML files next to it. A
// package whose tests call Check has its files in a directory named after it,
// and needs
//
//	func TestMain(m *testing.M) { golden.Main(m) }
//
// `make golden-update` writes the files. A test run never does.
package golden

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/web/static"
)

// Now is the current time in fixtures: the evening that the mockups show. Its
// zone does not depend on the machine.
var Now = time.Date(2026, time.December, 18, 21, 24, 0, 0, time.FixedZone("CET", 60*60))

// updateVariable is set by `make golden-update`.
const updateVariable = "UPDATE_GOLDEN"

const updateHint = "run 'make golden-update' and review the diff"

// current is set by Main.
var current *files

// Main runs the tests of a package and then fails if one of its golden files is
// not used by any test.
func Main(m *testing.M) {
	flag.Parse()
	// Code that uses the zone of the machine by mistake gives the same result
	// everywhere, so it shows up in review and not on somebody else's machine.
	time.Local = Now.Location()

	root, dir, err := locate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "golden:", err)
		os.Exit(1)
	}
	current = &files{root: root, dir: dir, update: os.Getenv(updateVariable) != "", used: map[string]string{}}

	code := m.Run()
	// After a failure or with a filter, not every test got to its files.
	if code == 0 && runsAllTests() {
		if err := current.finish(); err != nil {
			fmt.Fprintln(os.Stderr, "golden:", err)
			code = 1
		}
	}
	os.Exit(code)
}

func runsAllTests() bool {
	for _, name := range []string{"test.run", "test.skip", "test.list"} {
		if flag.Lookup(name).Value.String() != "" {
			return false
		}
	}
	return true
}

// Check renders c and compares it with the golden file name.html of the package.
func Check(t *testing.T, name string, c templ.Component) {
	t.Helper()
	if current == nil {
		t.Fatal("a package with golden files needs: func TestMain(m *testing.M) { golden.Main(m) }")
	}
	var out strings.Builder
	if err := c.Render(t.Context(), &out); err != nil {
		t.Fatalf("render %s: %v", name, err)
	}
	// Otherwise every change of a style sheet would change every golden file.
	got, err := pretty(strings.ReplaceAll(out.String(), static.Version, "VERSION"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := current.check(name, got); err != nil {
		t.Error(err)
	}
}

// stream has the id of the last event, which is different every time.
var stream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

// WithoutStream returns a page without the id of the last event.
func WithoutStream(html string) string { return stream.ReplaceAllString(html, "") }

// CheckPage is Check for a whole page, without the id of the last event.
func CheckPage(t *testing.T, name, html string) {
	t.Helper()
	Check(t, name, templ.Raw(WithoutStream(html)))
}

var classes = regexp.MustCompile(`class="([^"]*)"`)

// WantStyles looks for misspelt classes, which do nothing in a browser: app.css must have a rule for each
// class in the HTML, and for more, which are those that a script uses.
func WantStyles(t *testing.T, html string, more ...string) {
	t.Helper()
	css, err := os.ReadFile(filepath.Join(current.root, webDir, "static", "app.css"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range classes.FindAllStringSubmatch(html, -1) {
		more = append(more, strings.Fields(m[1])...)
	}
	slices.Sort(more)
	for _, class := range slices.Compact(more) {
		if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
			t.Errorf("app.css has no rule for .%s", class)
		}
	}
}

// files are the golden files of one package.
type files struct {
	root   string // of the repository
	dir    string // relative to root
	update bool

	mu   sync.Mutex
	used map[string]string // content by name
}

func (f *files) check(name, got string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := filepath.Join(f.dir, name+".html")
	if previous, ok := f.used[name]; ok && previous != got {
		return fmt.Errorf("two tests use %s for different HTML", path)
	}
	f.used[name] = got
	// Opening the directory tells the test cache of `make test` to run the tests
	// again when a file is added to it.
	if _, err := f.list(); err != nil {
		return err
	}

	if f.update {
		if err := os.MkdirAll(filepath.Join(f.root, f.dir), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(f.root, path), []byte(got), 0o644)
	}
	want, err := os.ReadFile(filepath.Join(f.root, path))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s does not exist; %s", path, updateHint)
	}
	if err != nil {
		return err
	}
	if string(want) == got {
		return nil
	}
	return fmt.Errorf("the HTML differs from %s (- golden file, + rendered now)\n%s\nIf this change is intended, %s",
		path, diff(string(want), got), updateHint)
}

// finish deals with the files that no test used.
func (f *files) finish() error {
	names, err := f.list()
	if err != nil {
		return err
	}
	var problems []error
	for _, name := range names {
		if _, ok := f.used[name]; ok {
			continue
		}
		path := filepath.Join(f.dir, name+".html")
		if f.update {
			problems = append(problems, os.Remove(filepath.Join(f.root, path)))
		} else {
			problems = append(problems, fmt.Errorf("no test uses %s; %s", path, updateHint))
		}
	}
	return errors.Join(problems...)
}

// list returns the names of the existing golden files.
func (f *files) list() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(f.root, f.dir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".html"); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// webDir holds the packages that render HTML. Their golden files leave it out
// of the path.
const webDir = "internal/web/"

// locate returns the root of the repository and the directory for the golden
// files of the package under test, which is where `go test` runs it.
func locate() (root, dir string, err error) {
	pkg, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	for root = pkg; ; root = filepath.Dir(root) {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		if root == filepath.Dir(root) {
			return "", "", fmt.Errorf("no go.mod above %s", pkg)
		}
	}
	rel, err := filepath.Rel(root, pkg)
	if err != nil {
		return "", "", err
	}
	return root, filepath.Join("test", "golden", strings.TrimPrefix(rel, webDir)), nil
}
