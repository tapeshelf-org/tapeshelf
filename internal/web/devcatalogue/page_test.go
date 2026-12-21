package devcatalogue

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// sample is the page with the demo as it is at the start.
func sample() PageVM {
	demo := newDemo().vm()
	return PageVM{
		Shell:   layout.ShellVM{Title: "Component catalogue", JobBadge: layout.JobBadge(""), Stream: layout.Stream{URL: routes.Events(jobID, layout.JobBadgeID), After: 1}},
		Job:     demoJob(demo),
		Queue:   demoQueue(demo),
		Lazy:    ui.LazyProps{ID: lazyID, URL: routes.Fragment(lazyID)},
		Note:    demoNote(demo),
		Instant: demoInstant(demo),
	}
}

func TestPage(t *testing.T) { golden.Check(t, "page", Page(sample())) }

func TestScreens(t *testing.T) {
	golden.Check(t, "screens", Screens(ScreensVM{
		Shell: layout.ShellVM{Title: "Screens", JobBadge: layout.JobBadge(""), Stream: layout.Stream{URL: routes.Events(layout.JobBadgeID), After: 1}},
		Sections: []ScreenSection{{Title: "Setup: a fresh install", Screens: []ScreenVM{
			{Number: "1", File: "SetupDrive", Title: "Setup: drive", Scenario: "Fresh install", URL: "/demo/fresh-install/setup"},
			{Number: "41", File: "TapeSummary", Title: "Summary on a tape", Note: "Not served. It is on the tape."},
		}}},
	}))
}

// TestEveryPrimitiveIsListed reads the package ui, because a primitive that is
// missing here would otherwise not be noticed.
func TestEveryPrimitiveIsListed(t *testing.T) {
	// Page.Lazy of the package sse fills the fields of ui.LazyProps.
	page := read(t, "page.templ") + read(t, "demo.templ") + read(t, "../sse/sse.go")
	guide := read(t, "../../../AGENTS.md")
	components, constants, fields := exported(t, "../ui")
	for _, name := range append(components, constants...) {
		if !regexp.MustCompile(`\bui\.` + name + `\b`).MatchString(page) {
			t.Errorf("the catalogue does not show ui.%s", name)
		}
	}
	for _, name := range fields {
		if !regexp.MustCompile(`\b` + name + `:`).MatchString(page) {
			t.Errorf("the catalogue does not use the field %s of a primitive", name)
		}
	}
	for _, name := range components {
		if !strings.Contains(guide, "`"+name+"`") {
			t.Errorf("the list of primitives in AGENTS.md does not have `%s`", name)
		}
	}
}

// exported returns the names that the package in dir offers to templates.
func exported(t *testing.T, dir string) (components, constants, fields []string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				// The others are for handlers, such as ui.WithMay.
				if n.Name.IsExported() && returnsComponent(n) {
					components = append(components, n.Name.Name)
				}
				return false
			case *ast.ValueSpec:
				for _, name := range n.Names {
					if name.IsExported() {
						constants = append(constants, name.Name)
					}
				}
			case *ast.StructType:
				for _, field := range n.Fields.List {
					for _, name := range field.Names {
						fields = append(fields, name.Name)
					}
				}
			}
			return true
		})
	}
	if len(components) == 0 || len(constants) == 0 || len(fields) == 0 {
		t.Fatalf("found %d components, %d constants and %d fields in %s", len(components), len(constants), len(fields), dir)
	}
	return components, constants, fields
}

func returnsComponent(f *ast.FuncDecl) bool {
	if f.Type.Results == nil || len(f.Type.Results.List) != 1 {
		return false
	}
	result, ok := f.Type.Results.List[0].Type.(*ast.SelectorExpr)
	return ok && result.Sel.Name == "Component"
}

// TestClassesHaveStyles finds a misspelt class, which a browser ignores.
func TestClassesHaveStyles(t *testing.T) {
	var html strings.Builder
	if err := Page(sample()).Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	css := read(t, "../static/app.css")
	found := regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(html.String(), -1)
	if len(found) == 0 {
		t.Fatal("the page has no classes")
	}
	checked := map[string]bool{}
	for _, m := range found {
		for class := range strings.FieldsSeq(m[1]) {
			if !checked[class] && !regexp.MustCompile(`\.`+class+`[^\w-]`).MatchString(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
			checked[class] = true
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
