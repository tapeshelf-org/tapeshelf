package demo

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

const design = "../../../design"

// readmeRow is a row of a table of mockups in design/README.md: | 1 | `SetupDrive.html` | Setup: drive | … |
var readmeRow = regexp.MustCompile("^\\| (\\d+) \\| `(\\w+)\\.html` \\| ([^|]+) \\|")

// TestScreensFollowTheDesign compares Screens with design/README.md, which is the list of
// the mockups, and with the files in design/screens and design/screenshots.
func TestScreensFollowTheDesign(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile(filepath.Join(design, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for line := range strings.Lines(string(readme)) {
		if title, ok := strings.CutPrefix(strings.TrimSpace(line), "## "); ok {
			want = append(want, "## "+title)
		} else if m := readmeRow.FindStringSubmatch(line); m != nil {
			want = append(want, m[1]+" "+m[2]+" "+strings.TrimSpace(m[3]))
		}
	}
	var got []string
	for _, section := range Screens {
		got = append(got, "## "+section.Title)
		for _, s := range section.Screens {
			got = append(got, strconv.Itoa(s.Number)+" "+s.File+" "+s.Title)
		}
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("Screens are not the mockups of design/README.md:\n%s\nwant\n%s", g, w)
	}

	files, err := filepath.Glob(filepath.Join(design, "screens", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(design, "screens", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	all, listed := AllScreens(), map[string]bool{"index.html": true}
	if h1 := fmt.Sprintf("<h1>tapeshelf · %d screens</h1>", len(all)); !strings.Contains(string(index), h1) {
		t.Errorf("design/screens/index.html does not say %s", h1)
	}
	for _, s := range all {
		listed[s.File+".html"] = true
		if !strings.Contains(string(index), `<a href="`+s.File+`.html">`) {
			t.Errorf("design/screens/index.html has no link to %s.html", s.File)
		}
		if _, err := os.Stat(filepath.Join(design, "screenshots", s.Mockup()+".png")); err != nil {
			t.Errorf("the picture of %s: %v", s.File, err)
		}
		if (s.Page == "") == (s.NotServed == "") {
			t.Errorf("%s needs either a page or the reason why it has none", s.File)
		}
		if s.Page != "" && s.Scenario == "" || s.Page == "" && (s.Scenario != "" || s.Unlinked != "") {
			t.Errorf("%s: a scenario and the reason for a missing link only go with a page", s.File)
		}
	}
	for _, path := range files {
		if !listed[filepath.Base(path)] {
			t.Errorf("Screens do not have %s", path)
		}
	}
}

// TestEveryScreenHasItsPage opens every page of Screens, and the list of them.
func TestEveryScreenHasItsPage(t *testing.T) {
	t.Parallel()
	h := server()
	for _, s := range AllScreens() {
		if s.Page == "" {
			continue
		}
		if rec := ask(h, "GET", s.URL()); rec.Code != 200 {
			t.Errorf("%s: %s answers %d", s.Mockup(), s.URL(), rec.Code)
		}
	}
	rec := ask(h, "GET", URL("migration", routes.DevScreens()))
	for _, want := range []string{
		`<a href="/demo/fresh-install/setup">Setup: drive</a>`,
		`<a href="/demo/migration/settings/drives">Settings · drives</a>`,
		`<a href="/demo/another-computer/settings/drives">Settings · a drive on another computer</a>`,
		`<a href="/demo/computer-off/jobs">Jobs · the computer with the drive is off</a>`,
		"Not served. The page /_tapeshelf/summary/index.html on the tape itself",
		"No link leads here. Pages link to the summary",
	} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("/dev/screens answers %d without %s", rec.Code, want)
		}
	}
}
