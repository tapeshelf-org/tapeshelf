// The tests compare the docs for users with the application. AGENTS.md, "Docs for users", has
// the rules. Each check has a small file in testdata/bad that breaks it, so a check that stops
// finding its mistake fails too.

package userdocs

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/test/browser/screenshots"
)

const root = "../.."

// The docs for users pass every check.
func TestUserDocs(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(root, "docs", "user")
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	result := check(t, dir)
	for _, problem := range result.problems {
		t.Error(problem)
	}
	// Not a failure yet: tapeshelf-gho.19 replaces each with what the real drive showed,
	// and then lets this test fail on any that is left. `make hardware-comments` lists them.
	t.Logf("%d sentences in docs/user wait for the real drive (<!-- hardware: … -->)", result.hardware)
}

// The pages for users send readers to these, which are too long to be read from top to bottom, so
// a link into another page must lead to the right place.
func TestLinksOfTheReference(t *testing.T) {
	t.Parallel()
	file := filepath.Join(root, "docs", "api.md")
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(content), "\n")
	code, links := inCode(lines), 0
	for i, line := range lines {
		if code[i] {
			continue
		}
		for _, m := range regexp.MustCompile(`\]\(([^)]*)\)`).FindAllStringSubmatch(withoutCode(line), -1) {
			links++
			checkLink(file, m[1], func(format string, args ...any) {
				t.Errorf("docs/api.md:%d: "+format, append([]any{i + 1}, args...)...)
			})
		}
	}
	if links < 20 {
		t.Errorf("found only %d links in docs/api.md", links)
	}
}

// A file in testdata/good uses everything that the rules allow.
func TestWhatIsAllowed(t *testing.T) {
	t.Parallel()
	result := check(t, filepath.Join("testdata", "good"))
	for _, problem := range result.problems {
		t.Error(problem)
	}
	if result.hardware != 1 {
		t.Errorf("found %d hardware comments, want 1", result.hardware)
	}
}

// Each folder in testdata/bad breaks one rule once.
func TestEachCheckFindsItsMistake(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"variable":       "names TAPESHELF_NO_SUCH_THING, which tapeshelf does not know",
		"link-file":      "leads to no file",
		"link-anchor":    `has no heading for "#no-such-heading"`,
		"link-absolute":  "write a relative link",
		"link-here":      `has no heading for "#nowhere"`,
		"picture-name":   "99-Nothing.png is no screen of `make screenshots`",
		"picture-path":   "a picture is screenshots/<name>.png",
		"picture-text":   "a picture needs a text that says what it shows",
		"name":           `"Drivers" is no text of the application`,
		"html":           "raw HTML",
		"hardware-empty": "says nothing about what has to be measured",
		"unlisted":       "README.md does not list hidden.md",
		"release":        `"simulated" is a note about how tapeshelf was tested`,
		"chain":          `"never on two tapes" is not true for every collection`,
	}
	cases, err := os.ReadDir(filepath.Join("testdata", "bad"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != len(want) {
		t.Errorf("testdata/bad has %d cases, and this test knows %d", len(cases), len(want))
	}
	for _, c := range cases {
		t.Run(c.Name(), func(t *testing.T) {
			t.Parallel()
			result := check(t, filepath.Join("testdata", "bad", c.Name()))
			if len(result.problems) != 1 || !strings.Contains(result.problems[0], want[c.Name()]) {
				t.Errorf("problems %q\nwant one with %q", result.problems, want[c.Name()])
			}
		})
	}
}

func TestAnchors(t *testing.T) {
	t.Parallel()
	headings := []string{
		"1. Look at the NAS",
		"Upgrade, and go back",
		"Sign-in through a reverse proxy",
		"What `make run` does",
		"Settings › Notifications",
		"Upgrade, and go back",
		"It's done",
	}
	want := []string{
		"1-look-at-the-nas",
		"upgrade-and-go-back",
		"sign-in-through-a-reverse-proxy",
		"what-make-run-does",
		"settings--notifications",
		"upgrade-and-go-back-1",
		"its-done",
	}
	if got := anchors(headings); !slices.Equal(got, want) {
		t.Errorf("anchors = %q\nwant %q", got, want)
	}
}

// result is what the checks found in a folder.
type result struct {
	problems []string
	hardware int // the comments <!-- hardware: … -->
}

var (
	variableRE = regexp.MustCompile(`TAPESHELF_[A-Z0-9_]*[A-Z0-9]`)
	linkRE     = regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)\s]*)(?:\s+"[^"]*")?\)`)
	boldRE     = regexp.MustCompile(`\*\*(.+?)\*\*`)
	hardwareRE = regexp.MustCompile(`<!-- hardware:(.*?)-->`)
	autolinkRE = regexp.MustCompile(`<(?:https?|mailto):[^>\s]*>`)
	htmlRE     = regexp.MustCompile(`<[A-Za-z!/?]`)
	headingRE  = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	fenceRE    = regexp.MustCompile("^ {0,3}(```|~~~)")
	// The pages are for the users of a released version, not about how it was tested.
	testedRE = regexp.MustCompile(`(?i)\bsimulated\b|\bnever used a real\b|\bwhat was tried\b`)
	// A chain of snapshots can take as many tapes as the settings of its collection say.
	oneTapeRE = regexp.MustCompile(`(?i)\bnever (?:is |goes )?on (?:two|several) tapes\b|\bnever spans two tapes\b|\bone tape holds the whole chain\b`)
	pictureRE = regexp.MustCompile(`^screenshots/([^/]+\.png)$`)
)

// check reads every Markdown file of dir and returns what breaks the rules.
func check(t *testing.T, dir string) result {
	t.Helper()
	k := knowledgeOnce()
	paths, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no Markdown files in %s: %v", dir, err)
	}
	var r result
	report := func(path string, line int, format string, args ...any) {
		r.problems = append(r.problems, fmt.Sprintf("%s:%d: %s", path, line, fmt.Sprintf(format, args...)))
	}
	listed := map[string]bool{} // the files that README.md links to
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(content), "\n")
		code := inCode(lines)
		for i, line := range lines {
			n := i + 1
			// Variables count also in examples: they are copied from there.
			for _, name := range variableRE.FindAllString(line, -1) {
				if !k.variables[name] {
					report(path, n, "names %s, which tapeshelf does not know (internal/config)", name)
				}
			}
			if code[i] {
				continue
			}
			text := withoutCode(line)
			for _, m := range hardwareRE.FindAllStringSubmatch(text, -1) {
				r.hardware++
				if strings.TrimSpace(m[1]) == "" {
					report(path, n, "the hardware comment says nothing about what has to be measured")
				}
			}
			bare := autolinkRE.ReplaceAllString(hardwareRE.ReplaceAllString(text, ""), "")
			if htmlRE.MatchString(bare) {
				report(path, n, "raw HTML; only <!-- hardware: … --> is allowed, and code goes between backticks")
			}
			if note := testedRE.FindString(bare); note != "" {
				report(path, n, "%q is a note about how tapeshelf was tested; it goes into docs/hardware-runs.md", note)
			}
			if claim := oneTapeRE.FindString(bare); claim != "" {
				report(path, n, "%q is not true for every collection: its settings say how many tapes a chain may take", claim)
			}
			for _, m := range boldRE.FindAllStringSubmatch(text, -1) {
				for part := range strings.SplitSeq(m[1], " › ") {
					if !k.words[part] {
						report(path, n, "%q is no text of the application (internal/web/copy); bold is only for names on the screen", part)
					}
				}
			}
			for _, m := range linkRE.FindAllStringSubmatch(text, -1) {
				if m[1] == "!" {
					checkPicture(k, m[2], m[3], func(format string, args ...any) { report(path, n, format, args...) })
					continue
				}
				target := checkLink(path, m[3], func(format string, args ...any) { report(path, n, format, args...) })
				if filepath.Base(path) == "README.md" && target != "" {
					listed[filepath.Clean(target)] = true
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
		for _, path := range paths {
			if filepath.Base(path) != "README.md" && !listed[filepath.Clean(path)] {
				report(filepath.Join(dir, "README.md"), 1, "README.md does not list %s", filepath.Base(path))
			}
		}
	}
	return r
}

func checkPicture(k *knowledge, text, dest string, report func(string, ...any)) {
	if strings.TrimSpace(text) == "" {
		report("a picture needs a text that says what it shows; GitHub shows only that text")
	}
	m := pictureRE.FindStringSubmatch(dest)
	switch {
	case m == nil:
		report("a picture is screenshots/<name>.png, with a name from test/screenshots, not %s", dest)
	case !k.pictures[m[1]]:
		report("%s is no screen of `make screenshots` (test/browser/screenshots)", m[1])
	}
}

// checkLink returns the file that a relative link leads to, or "".
func checkLink(from, dest string, report func(string, ...any)) string {
	switch {
	case strings.HasPrefix(dest, "http://"), strings.HasPrefix(dest, "https://"), strings.HasPrefix(dest, "mailto:"):
		return ""
	case dest == "" || strings.Contains(dest, ":") || strings.HasPrefix(dest, "/"):
		report("write a relative link to a file of the repository, such as ../install.md, not %q", dest)
		return ""
	}
	file, fragment, _ := strings.Cut(dest, "#")
	target := from
	if file != "" {
		target = filepath.Join(filepath.Dir(from), filepath.FromSlash(file))
		if info, err := os.Stat(target); err != nil || info.IsDir() {
			report("the link %s leads to no file", dest)
			return ""
		}
	}
	if fragment != "" && strings.HasSuffix(target, ".md") {
		content, err := os.ReadFile(target)
		if err != nil {
			report("cannot read %s: %v", target, err)
			return target
		}
		if !slices.Contains(anchorsOf(string(content)), fragment) {
			report("%s has no heading for %q", filepath.Base(target), "#"+fragment)
		}
	}
	return target
}

// inCode says for each line whether it belongs to a fenced block of code.
func inCode(lines []string) []bool {
	code := make([]bool, len(lines))
	fence := ""
	for i, line := range lines {
		m := fenceRE.FindStringSubmatch(line)
		switch {
		case fence == "" && m != nil:
			fence = m[1]
			code[i] = true
		case fence != "":
			code[i] = true
			if m != nil && m[1] == fence {
				fence = ""
			}
		}
	}
	return code
}

// withoutCode replaces each code span of a line with a space.
func withoutCode(line string) string {
	var out strings.Builder
	for line != "" {
		start := strings.IndexByte(line, '`')
		if start < 0 {
			out.WriteString(line)
			break
		}
		out.WriteString(line[:start])
		ticks := len(line[start:]) - len(strings.TrimLeft(line[start:], "`"))
		opening := line[start : start+ticks]
		rest := line[start+ticks:]
		end := strings.Index(rest, opening)
		if end < 0 {
			out.WriteString(line[start:])
			break
		}
		out.WriteString(" ")
		line = rest[end+ticks:]
	}
	return out.String()
}

// anchorsOf returns the anchors of the headings of a Markdown file.
func anchorsOf(content string) []string {
	lines := strings.Split(content, "\n")
	code := inCode(lines)
	var headings []string
	for i, line := range lines {
		if m := headingRE.FindStringSubmatch(line); m != nil && !code[i] {
			headings = append(headings, m[1])
		}
	}
	return anchors(headings)
}

// anchors makes the ids that GitHub and Hugo give to headings: small letters, no
// punctuation, a hyphen for each space, and -1, -2 … for the second and third
// heading with the same id.
func anchors(headings []string) []string {
	seen := map[string]int{}
	var all []string
	for _, heading := range headings {
		heading = linkRE.ReplaceAllString(heading, "$2")
		var id strings.Builder
		for _, r := range strings.ToLower(heading) {
			switch {
			case r == ' ':
				id.WriteRune('-')
			case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
				id.WriteRune(r)
			}
		}
		anchor := id.String()
		if n := seen[anchor]; n > 0 {
			seen[anchor]++
			anchor = fmt.Sprintf("%s-%d", anchor, n)
		} else {
			seen[anchor] = 1
		}
		all = append(all, anchor)
	}
	return all
}

// knowledge is what the docs are compared with.
type knowledge struct {
	variables map[string]bool // every TAPESHELF_ variable
	words     map[string]bool // every text of internal/web/copy
	pictures  map[string]bool // the file names of `make screenshots`
}

var knowledgeOnce = sync.OnceValue(func() *knowledge {
	k := &knowledge{variables: map[string]bool{}, pictures: map[string]bool{}}
	for _, name := range config.Variables() {
		k.variables[name] = true
	}
	for _, s := range screenshots.Screens {
		k.pictures[s.Image()] = true
	}
	words, err := texts(filepath.Join(root, "internal", "web", "copy"))
	if err != nil {
		panic(err)
	}
	k.words = words
	return k
})

// texts returns every string of a package: the values of its constants, also those
// made of other constants, and every string literal in its code.
func texts(dir string) (map[string]bool, error) {
	fset := token.NewFileSet()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	words := map[string]bool{}
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if value := constant.MakeFromLiteral(lit.Value, token.STRING, 0); value.Kind() == constant.String {
					words[constant.StringVal(value)] = true
				}
			}
			return true
		})
	}
	// Only the constants matter, so the imported packages can stay empty. The type
	// checker reports what it then misses, and goes on.
	conf := types.Config{
		Importer: importerFunc(func(path string) (*types.Package, error) {
			p := types.NewPackage(path, filepath.Base(path))
			p.MarkComplete()
			return p, nil
		}),
		Error: func(error) {},
	}
	pkg, _ := conf.Check("copy", fset, files, nil)
	if pkg == nil || len(files) == 0 {
		return nil, fmt.Errorf("no package in %s", dir)
	}
	for _, name := range pkg.Scope().Names() {
		if c, ok := pkg.Scope().Lookup(name).(*types.Const); ok && c.Val().Kind() == constant.String {
			words[constant.StringVal(c.Val())] = true
		}
	}
	return words, nil
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }
