package main

import (
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// module is the import path of the application, as in go.mod.
const module = "github.com/tapeshelf-org/tapeshelf"

// rule is one rule of AGENTS.md. Its name is in the messages, and is the name of
// its fixtures in testdata.
type rule struct {
	name    string
	section string // the heading in AGENTS.md that explains it
	check   func(t *tree, report reporter)
}

// reporter adds a finding. The message says what is wrong and what to do instead.
type reporter func(file string, line int, format string, args ...any)

var rules = []rule{
	{"imports", "Import directions", checkImports},
	{"sql", "Import directions", checkSQL},
	{"package-names", "Forbidden", checkPackageNames},
	{"template-imports", "Conventions", checkTemplateImports},
	{"styles", "Styles", checkStyles},
	{"colours", "Styles", checkColours},
	{"hx-attributes", "Forbidden", checkHXAttributes},
	{"one-component", "User interface", checkOneComponent},
	{"htmx2", "Forbidden", checkHTMX2},
	{"fragment-names", "Conventions", checkFragmentNames},
	{"dependencies", "Dependencies", checkDependencies},
	{"parallel-tests", "Test budget", checkParallelTests},
}

// tree is the source code of the project. Paths are relative to its root and
// have slashes.
type tree struct {
	fset      *token.FileSet // has the places of all Go files
	goFiles   []goFile
	templates []template
	texts     []textFile // .css, .js and .sql

	manifests    []manifest   // every go.mod and package.json
	copied       []copiedFile // fonts, minified files and licences of others
	dependencies string       // docs/dependencies.md
}

type goFile struct {
	path string
	fset *token.FileSet
	ast  *ast.File
}

func (f goFile) dir() string            { return path.Dir(f.path) }
func (f goFile) isTest() bool           { return strings.HasSuffix(f.path, "_test.go") }
func (f goFile) line(pos token.Pos) int { return f.fset.Position(pos).Line }

type textFile struct {
	path, text string
}

type finding struct {
	file    string
	line    int
	message string
}

func checkRules(_ context.Context, root string) (string, error) {
	findings, err := applyRules(root, rules)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, f := range findings {
		fmt.Fprintf(&out, "%s:%d: %s\n", f.file, f.line, f.message)
	}
	return out.String(), nil
}

// applyRules returns the findings in the order of the files.
func applyRules(root string, rules []rule) ([]finding, error) {
	var findings []finding
	t, err := load(root, func(file string, line int, format string, args ...any) {
		findings = append(findings, finding{file, line, "[syntax] " + fmt.Sprintf(format, args...)})
	})
	if err != nil {
		return nil, err
	}
	if len(t.goFiles)+len(t.templates)+len(findings) == 0 {
		return nil, fmt.Errorf("there is no code in %s", root)
	}
	for _, r := range rules {
		r.check(t, func(file string, line int, format string, args ...any) {
			message := fmt.Sprintf("[%s] %s See AGENTS.md, %q.", r.name, fmt.Sprintf(format, args...), r.section)
			findings = append(findings, finding{file, line, message})
		})
	}
	slices.SortStableFunc(findings, func(a, b finding) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})
	return findings, nil
}

// load reads the project. A file that cannot be parsed is reported and left out.
func load(root string, report reporter) (*tree, error) {
	t := &tree{fset: token.NewFileSet()}
	read := func(ext string, add func(path, text string)) error {
		files, err := listFiles(root, ext, false)
		if err != nil {
			return err
		}
		for _, file := range files {
			text, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				return err
			}
			add(file, string(text))
		}
		return nil
	}

	err := read(".templ", func(path, text string) {
		parsed, line, err := parseTemplate(path, text)
		if err != nil {
			report(path, line, "%v", err)
			return
		}
		t.templates = append(t.templates, parsed)
	})
	if err != nil {
		return nil, err
	}
	err = read(".go", func(path, text string) {
		// A template is checked itself, so that a finding names the file to edit.
		source := strings.TrimSuffix(path, "_templ.go") + ".templ"
		if _, err := os.Stat(filepath.Join(root, source)); err == nil {
			return
		}
		file, err := parser.ParseFile(t.fset, path, text, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			line, message := syntaxError(err)
			report(path, line, "%s", message)
			return
		}
		t.goFiles = append(t.goFiles, goFile{path, t.fset, file})
	})
	if err != nil {
		return nil, err
	}
	for _, ext := range []string{".css", ".js", ".sql"} {
		err := read(ext, func(path, text string) { t.texts = append(t.texts, textFile{path, text}) })
		if err != nil {
			return nil, err
		}
	}
	return t, loadDependencies(root, t, report)
}

// under reports whether a file or package is in the directory dir.
func under(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }
