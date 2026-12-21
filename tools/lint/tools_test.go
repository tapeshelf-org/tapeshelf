package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// project creates a module that uses the pinned tools of this one.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "go.mod", "module example\n\ngo 1.26.0\n")
	for path, text := range files {
		write(t, root, path, text)
	}
	tools, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tools, filepath.Join(root, "tools")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestToolSteps(t *testing.T) {
	const printf = "package p\n\nimport \"fmt\"\n\nfunc init() { fmt.Printf(\"%d\", \"x\") }\n"
	bad := project(t, map[string]string{
		"a.go":        "package p\n\nfunc same(a int)  bool { return a == a }\n\nvar _ = same\n",
		"b_linux.go":  printf,
		"b_darwin.go": "package p\n\n" + strings.TrimPrefix(printf, "package p\n"),
		// Only a tier of test/budget.yml compiles it.
		"c_scale_test.go":          "//go:build scale\n\n" + strings.Replace(printf, "init", "Init", 1),
		"test/budget.yml":          "extended:\n  - name: scale\n    tag: scale\n    limit: 30m\n",
		"internal/web/jobs.templ":  "package web\n\ntempl Jobs(x string) {\n\t<p hx-vars={ x }>a</p>\n}\n",
		"internal/web/files.templ": "package web\n\ntempl Files() {\n\t<p>a</p>\n  <p>b</p>\n}\n",

		"internal/web/static/htmax.min.js":    read(t, "../../internal/web/static/htmax.min.js") + " ",
		"internal/web/static/sortable.min.js": read(t, "../../internal/web/static/sortable.min.js"),
	})
	clean := project(t, map[string]string{
		"a.go": "package p\n\nfunc onlyOnLinux() {}\n",
		// The other system does not use the function.
		"b_linux.go":              "package p\n\nfunc init() { onlyOnLinux() }\n",
		"internal/web/jobs.templ": "package web\n\ntempl Jobs(x string) {\n\t<p hx-vals={ x }>a</p>\n}\n",

		"internal/web/static/htmax.min.js":    read(t, "../../internal/web/static/htmax.min.js"),
		"internal/web/static/sortable.min.js": read(t, "../../internal/web/static/sortable.min.js"),
	})
	tests := []struct {
		step step
		want []string
	}{
		{step{"gofmt", gofmt}, []string{"gofmt -w", "a.go\n"}},
		{step{"templ fmt", templFmt}, []string{"internal/web/files.templ:5: ", "tool templ fmt"}},
		{step{"go vet", vet}, []string{"b_linux.go:5", "b_darwin.go:6", "c_scale_test.go:7"}},
		{step{"staticcheck", staticcheck}, []string{"a.go:3", "SA4000"}},
		{step{"htmx", htmxCheck(false)}, []string{"internal/web/jobs.templ:4: ", "hx-vars is removed"}},
		{step{"vendored scripts", vendoredCheck(false)}, []string{"internal/web/static/htmax.min.js differs from htmx.org"}},
	}
	for _, tt := range tests {
		t.Run(tt.step.name, func(t *testing.T) {
			problems, err := tt.step.run(t.Context(), bad)
			if _, ok := errors.AsType[skipped](err); ok {
				// Only the checks of htmx do this, when npm is missing. The lint tier
				// of `make ci` fails then, so it is not left out there.
				t.Log(err)
				return
			}
			for _, want := range tt.want {
				if !strings.Contains(problems, want) {
					t.Errorf("the output lacks %q; error %v, output:\n%s", want, err, problems)
				}
			}
			if problems, err := tt.step.run(t.Context(), clean); problems != "" || err != nil {
				t.Errorf("clean project: %v\n%s", err, problems)
			}
		})
	}
}

func TestMissingNPM(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := htmxCheck(false)(t.Context(), ".")
	if _, ok := errors.AsType[skipped](err); !ok || !strings.Contains(err.Error(), "npm") {
		t.Errorf("without -require-npm: %v, want a reason to skip it", err)
	}
	_, err = htmxCheck(true)(t.Context(), ".")
	if _, ok := errors.AsType[skipped](err); ok || err == nil || !strings.Contains(err.Error(), "npm") {
		t.Errorf("with -require-npm: %v, want an error", err)
	}
}

func TestRun(t *testing.T) {
	tests := []struct {
		name string
		root string
		args []string
		code int
		want []string
	}{
		{"violations", "testdata/styles/bad", []string{"rules"}, 1, []string{
			"=== rules\n",
			"internal/web/pages/jobs/page.templ:11: [styles] a template must not contain style=",
			"internal/web/static/jobs.css:1: ", // all findings in one run
			`See AGENTS.md, "Styles".`,
			"FAIL  rules",
		}},
		{"no violations", "testdata/styles/clean", []string{"rules"}, 0, []string{"ok    rules"}},
		{"unknown argument", ".", []string{"rulez"}, 2, []string{"usage"}},
		{"unknown flag", ".", []string{"-rules"}, 2, []string{"usage"}},
	}
	for _, tt := range tests {
		var out bytes.Buffer
		if code := run(t.Context(), tt.root, tt.args, &out); code != tt.code {
			t.Errorf("%s: exit code %d, want %d", tt.name, code, tt.code)
		}
		for _, want := range tt.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: the output lacks %q:\n%s", tt.name, want, &out)
			}
		}
	}
}
