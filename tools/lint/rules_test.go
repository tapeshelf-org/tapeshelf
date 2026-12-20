package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every rule has a small project with violations in testdata/<rule>/bad and one
// without in testdata/<rule>/clean. bad/want.txt has one line for each finding:
// its place and a part of its message. All rules run on both, so this also finds
// rules that report the same thing twice.
func TestRulesOnFixtures(t *testing.T) {
	for _, r := range rules {
		t.Run(r.name, func(t *testing.T) {
			bad := filepath.Join("testdata", r.name, "bad")
			found, err := applyRules(bad, rules)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Split(strings.TrimSpace(read(t, filepath.Join(bad, "want.txt"))), "\n")
			for i := range max(len(found), len(want)) {
				if i >= len(want) {
					t.Errorf("not in want.txt: %v", found[i])
					continue
				}
				place, text, _ := strings.Cut(want[i], " ")
				if i >= len(found) {
					t.Errorf("not found: %s", want[i])
				} else if f := found[i]; fmt.Sprintf("%s:%d", f.file, f.line) != place || !strings.Contains(f.message, text) {
					t.Errorf("finding %d is %v, want %s", i+1, f, want[i])
				}
			}
			if !slices.ContainsFunc(found, func(f finding) bool { return strings.HasPrefix(f.message, "["+r.name+"] ") }) {
				t.Error("the rule found nothing in its own fixture")
			}

			clean := filepath.Join("testdata", r.name, "clean")
			found, err = applyRules(clean, rules)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range found {
				t.Errorf("finding in the clean project: %v", f)
			}
		})
	}
}

// The message must lead to an explanation.
func TestRulesNameASection(t *testing.T) {
	guide := read(t, "../../AGENTS.md")
	for _, r := range rules {
		if !regexp.MustCompile(`(?m)^##+ ` + regexp.QuoteMeta(r.section) + `$`).MatchString(guide) {
			t.Errorf("rule %s: AGENTS.md has no heading %q", r.name, r.section)
		}
		if !strings.Contains(guide, "| `"+r.name+"` |") {
			t.Errorf("rule %s is missing in the table under \"Lint rules\" in AGENTS.md", r.name)
		}
	}
}

func TestImportDirections(t *testing.T) {
	const no, yes = false, true
	tests := []struct {
		from, to  string
		code, inT bool // whether the code and the tests of from may import to
	}{
		{"internal/web", "internal/store", no, yes},
		{"internal/web/pages/jobs", "internal/store", no, yes},
		{"internal/web/pages/jobs", "internal/store/gen", no, no},
		{"internal/web/pages/jobs", "internal/app", yes, yes},
		{"internal/web/pages/jobs", "internal/tape", yes, yes},
		{"internal/web/sse", "internal/events", yes, yes},
		{"internal/web", "internal/api", no, no},
		{"internal/web/ui", "internal/web/format", no, yes},
		{"internal/web/ui", "internal/config", no, yes},
		{"internal/web/routes", "internal/web/static", yes, yes},
		{"internal/web/routes", "internal/app", no, yes},
		{"internal/web/layout", "internal/web/ui", yes, yes},
		{"internal/api", "internal/app", yes, yes},
		{"internal/api", "internal/web/copy", no, no},
		{"internal/app", "internal/store", yes, yes},
		{"internal/app", "internal/store/gen", no, yes},
		{"internal/app", "internal/api", no, no},
		{"internal/app", "internal/web/copy", yes, yes},
		{"internal/app", "internal/web/ui", no, no},
		{"internal/web/copy", "internal/app", no, no},
		{"internal/job", "internal/tape", yes, yes},
		{"internal/job", "internal/store/gen", yes, yes},
		{"internal/job", "internal/app", no, no},
		{"internal/tape", "internal/web/copy", no, no},
		{"internal/tape/scsi", "internal/app", no, no},
		{"internal/settings", "internal/store/gen", yes, yes},
		{"internal/settings", "internal/catalog", no, no},
		{"internal/store", "internal/settings", no, no},
		{"internal/store/storetest", "internal/store", yes, yes},
		{"internal/config", "internal/events", no, no},
		{"internal/events", "internal/config", yes, yes},
		{"internal/events", "internal/web/sse", no, no},
		{"internal/api", "internal/fault", yes, yes},
		{"internal/web/render", "internal/requestid", yes, yes},
		{"internal/store", "internal/fault", yes, yes},
		{"internal/events", "internal/fault", yes, yes},
		{"internal/web/ui", "internal/fault", no, yes},
		{"internal/config", "internal/fault", no, no},
		{"internal/paging", "internal/fault", yes, yes},
		{"internal/paging", "internal/store", no, no},
		{"internal/fault", "internal/app", no, no},
		{"internal/idempotency", "internal/store/gen", yes, yes},
		{"internal/app", "internal/idempotency", yes, yes},
		{"internal/api", "internal/idempotency", yes, yes},
		{"internal/api", "internal/settings", no, yes},
		{"internal/lab", "internal/tape/ltfs", yes, yes},
		{"internal/lab", "internal/store", no, no},
		{"internal/lab", "internal/app", no, no},
		{"internal/job", "internal/lab", no, no},
		{"internal/app", "internal/lab", no, no},
		{"cmd/tapeshelf", "internal/lab", yes, yes},
		{"internal/pipeline", "internal/tape", yes, yes},
		{"internal/pipeline", "internal/job", no, yes},
		{"internal/pipeline", "internal/catalog", no, yes},
		{"internal/pipeline", "internal/store/gen", no, yes},
		{"internal/plan", "test/golden", no, yes},
		{"internal/plan", "tools/lint", no, no},
		{"cmd/tapeshelf", "internal/store/gen", yes, yes},
		{"test/e2e", "internal/api", yes, yes},
		{"tools/scsiredact", "internal/tape/scsi", yes, yes},
		{"test/e2e", "cmd/tapeshelf", no, no},
		{"test/e2e", "internal/server", yes, yes},
		{"cmd/tapeshelf", "internal/server", yes, yes},
		{"internal/server", "internal/web", yes, yes},
		{"internal/server", "internal/lab", no, no},
		{"internal/server", "internal/store/gen", no, no},
		{"internal/web", "internal/server", no, no},
		{"internal/app", "internal/server", no, no},
	}
	for _, tt := range tests {
		if problem := importProblem(tt.from, tt.to, false); (problem == "") != tt.code {
			t.Errorf("%s imports %s: %q", tt.from, tt.to, problem)
		}
		if problem := importProblem(tt.from, tt.to, true); (problem == "") != tt.inT {
			t.Errorf("a test in %s imports %s: %q", tt.from, tt.to, problem)
		}
	}
}

// The packages that are only planned must be covered when they appear.
func TestEveryPackageOfTheMapHasAGroup(t *testing.T) {
	rows := regexp.MustCompile("(?m)^\\| `((?:internal|cmd|test|tools)/[a-z/]*[a-z])").FindAllStringSubmatch(read(t, "../../AGENTS.md"), -1)
	if len(rows) < 25 {
		t.Fatalf("found only %d packages in the package map", len(rows))
	}
	for _, row := range rows {
		if groupOf(row[1]) == "" {
			t.Errorf("%s is in the package map of AGENTS.md but has no group in imports.go", row[1])
		}
	}
	for _, dir := range []string{".", "internal", "internal/billing", "internal/web/widgets", "internal/web/widgets/table", "pkg/api"} {
		if group := groupOf(dir); group != "" {
			t.Errorf("%s is unknown but has the group %s", dir, group)
		}
	}
}

func TestModuleIsTheOneInGoMod(t *testing.T) {
	if !strings.HasPrefix(read(t, "../../go.mod"), "module "+module+"\n") {
		t.Errorf("go.mod does not declare the module %s", module)
	}
}

func TestSyntaxErrorsAreFindings(t *testing.T) {
	root := t.TempDir()
	write(t, root, "internal/plan/plan.go", "package plan\n\nfunc {\n")
	write(t, root, "internal/web/ui/a.templ", "package ui\n\ntempl A() {\n\t<p>\n}\n")
	write(t, root, "internal/web/ui/b.templ", "package ui\n\ntempl B() {\n\t<p style=\"\">{ x, // a comment\n\t}</p>\n}\n")
	found, err := applyRules(root, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 ||
		found[0].file != "internal/plan/plan.go" || found[0].line != 3 ||
		found[1].file != "internal/web/ui/a.templ" ||
		!strings.Contains(found[2].message, "[styles]") {
		t.Errorf("findings = %v", found)
	}
}

func TestFilesThatAreLeftOut(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"", ".claude/worktrees/x/", "tools/htmx/node_modules/x/", "tools/lint/testdata/"} {
		write(t, root, dir+"internal/utils/a.go", "package utils\n")
	}
	// The generated file is left out only while its template exists.
	write(t, root, "internal/web/ui/a.templ", "package ui\n")
	write(t, root, "internal/web/ui/a_templ.go", "package ui\n\nimport _ \"database/sql/driver\"\n")
	write(t, root, "internal/web/ui/gone_templ.go", "package ui\n\nimport _ \"database/sql/driver\"\n")
	found, err := applyRules(root, rules)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range found {
		files = append(files, f.file)
	}
	if want := []string{"internal/utils/a.go", "internal/utils/a.go", "internal/web/ui/gone_templ.go"}; !slices.Equal(files, want) {
		t.Errorf("findings in %v, want %v", files, want)
	}
}

// A run in the wrong directory must not look like a clean project.
func TestNoCodeIsAnError(t *testing.T) {
	if found, err := applyRules(t.TempDir(), rules); err == nil {
		t.Errorf("no error, findings = %v", found)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func write(t *testing.T, root, path, text string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
