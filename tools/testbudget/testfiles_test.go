package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// maxSleep is how long the time.Sleep calls in one gating test file may take
// together, each counted once.
const maxSleep = 100 * time.Millisecond

// platforms are the ones tapeshelf is built and developed on.
var platforms = []struct{ os, arch string }{
	{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
}

// platformTags may be used in test files besides the tags of the tiers.
var platformTags = []string{"linux", "darwin", "unix", "amd64", "arm64"}

func TestTestFilesFollowTheRules(t *testing.T) {
	cfg, err := loadConfig(limitsFile)
	if err != nil {
		t.Fatal(err)
	}
	problems, err := checkTestFiles("../..", cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// checkTestFiles finds test files under root that sleep too long, use an
// unknown build tag or run in no tier.
func checkTestFiles(root string, cfg config) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		// Hidden directories hold other checkouts; testdata holds fixtures.
		if dir != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		found, err := checkDirectory(root, dir, cfg)
		problems = append(problems, found...)
		return err
	})
	return problems, err
}

func checkDirectory(root, dir string, cfg config) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || !slices.ContainsFunc(paths, isTestFile) {
		return nil, err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil, err
	}
	rel = filepath.ToSlash(rel)
	ignored, err := ignoredByGo(root, rel)
	if err != nil {
		return nil, err
	}

	var problems []string
	report := func(path, format string, args ...any) {
		problems = append(problems, filepath.Join(rel, filepath.Base(path))+": "+fmt.Sprintf(format, args...))
	}
	sleeps, err := literalSleeps(paths)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if !isTestFile(path) {
			continue
		}
		unknown, err := unknownTags(path, cfg)
		if err != nil {
			return nil, err
		}
		for _, tag := range unknown {
			report(path, "build tag %q belongs to no tier in test/budget.yml", tag)
		}
		gating, extended, err := tiersOf(path, rel, cfg)
		if err != nil {
			return nil, err
		}
		if ignored || !gating && !extended {
			report(path, "no tier in test/budget.yml runs this file")
		}
		if gating && sleeps[path] > maxSleep {
			report(path, "sleeps for %s in total, more than %s; use the fake clock or wait for an event", sleeps[path], maxSleep)
		}
	}
	return problems, nil
}

func isTestFile(path string) bool { return strings.HasSuffix(path, "_test.go") }

// ignoredByGo reports whether ./... leaves out a directory: one below a
// directory that starts with an underscore, or in a nested module.
func ignoredByGo(root, rel string) (bool, error) {
	for ; rel != "."; rel = filepath.ToSlash(filepath.Dir(rel)) {
		if strings.HasPrefix(filepath.Base(rel), "_") {
			return true, nil
		}
		if _, err := os.Stat(filepath.Join(root, rel, "go.mod")); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func unknownTags(path string, cfg config) ([]string, error) {
	known := slices.Clone(platformTags)
	for _, t := range slices.Concat(cfg.Gating, cfg.Extended) {
		known = append(known, t.Tag)
	}
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for line := range bytes.Lines(source) {
		if bytes.HasPrefix(line, []byte("package ")) {
			break
		}
		if !constraint.IsGoBuild(string(line)) {
			continue
		}
		expr, err := constraint.Parse(string(line))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		// Eval calls the function for every tag in the expression.
		expr.Eval(func(tag string) bool {
			if !slices.Contains(known, tag) {
				unknown = append(unknown, tag)
			}
			return true
		})
	}
	return unknown, nil
}

// tiersOf reports whether any gating or extended tier runs a test file on any
// platform.
func tiersOf(path, rel string, cfg config) (gating, extended bool, err error) {
	for _, p := range platforms {
		matches := func(tags ...string) bool {
			ctx := build.Default
			ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled, ctx.BuildTags = p.os, p.arch, true, tags
			ok, matchErr := ctx.MatchFile(filepath.Dir(path), filepath.Base(path))
			err = errors.Join(err, matchErr)
			return ok
		}
		if matches() {
			gating = gating || cfg.owner(rel) != ""
			continue
		}
		hasTag := func(t tier) bool { return t.Tag != "" && matches(t.Tag) }
		gating = gating || slices.ContainsFunc(cfg.Gating, hasTag)
		extended = extended || slices.ContainsFunc(cfg.Extended, hasTag)
	}
	return gating, extended, err
}

// literalSleeps adds up the constant arguments of time.Sleep in each file. The
// type checker evaluates them, so named constants, expressions and renamed
// imports count too. It knows no package except time; the errors this causes
// do not matter here. Sleeps in a bubble of testing/synctest do not count,
// because time is fake there.
func literalSleeps(paths []string) (map[string]time.Duration, error) {
	fset := token.NewFileSet()
	packages := map[string][]*ast.File{}
	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		packages[file.Name.Name] = append(packages[file.Name.Name], file)
	}

	total := map[string]time.Duration{}
	for name, files := range packages {
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
		conf := types.Config{Importer: onlyTime{}, Error: func(error) {}}
		conf.Check(name, fset, files, info)
		bubbles := bubbleFuncs(files, info)
		for _, file := range files {
			ast.Inspect(file, func(n ast.Node) bool {
				if fn, ok := n.(*ast.FuncLit); ok && bubbles[fn] {
					return false
				}
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 || !isTimeSleep(call.Fun, info) {
					return true
				}
				if value := info.Types[call.Args[0]].Value; value != nil {
					ns, _ := constant.Int64Val(constant.ToInt(value))
					total[fset.Position(call.Pos()).Filename] += time.Duration(ns)
				}
				return true
			})
		}
	}
	return total, nil
}

// bubbleFuncs finds the function literals that run in a bubble: arguments of
// synctest.Test, or of a function in the same package that calls synctest.Test.
func bubbleFuncs(files []*ast.File, info *types.Info) map[*ast.FuncLit]bool {
	isTest := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Test" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return false
		}
		pkg, ok := info.Uses[id].(*types.PkgName)
		return ok && pkg.Imported().Path() == "testing/synctest"
	}
	calls := func(root ast.Node, f func(*ast.CallExpr)) {
		ast.Inspect(root, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				f(call)
			}
			return true
		})
	}

	helpers := map[types.Object]bool{}
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				calls(fn, func(call *ast.CallExpr) {
					if isTest(call) {
						helpers[info.Defs[fn.Name]] = true
					}
				})
			}
		}
	}
	bubbles := map[*ast.FuncLit]bool{}
	for _, file := range files {
		calls(file, func(call *ast.CallExpr) {
			id, ok := call.Fun.(*ast.Ident)
			if !isTest(call) && !(ok && helpers[info.Uses[id]]) {
				return
			}
			for _, arg := range call.Args {
				if fn, ok := arg.(*ast.FuncLit); ok {
					bubbles[fn] = true
				}
			}
		})
	}
	return bubbles
}

func isTimeSleep(fun ast.Expr, info *types.Info) bool {
	var id *ast.Ident
	switch fun := ast.Unparen(fun).(type) {
	case *ast.Ident: // import . "time"
		id = fun
	case *ast.SelectorExpr:
		id = fun.Sel
	default:
		return false
	}
	obj := info.Uses[id]
	return obj != nil && obj.Name() == "Sleep" && obj.Pkg() != nil && obj.Pkg().Path() == "time"
}

// onlyTime imports a small copy of package time and no other package.
type onlyTime struct{}

func (onlyTime) Import(path string) (*types.Package, error) {
	if path != "time" {
		return nil, errors.New("not needed")
	}
	const source = `package time
type Duration int64
const (
	Nanosecond  Duration = 1
	Microsecond = 1000 * Nanosecond
	Millisecond = 1000 * Microsecond
	Second      = 1000 * Millisecond
	Minute      = 60 * Second
	Hour        = 60 * Minute
)
func Sleep(d Duration) {}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "time.go", source, 0)
	if err != nil {
		return nil, err
	}
	return new(types.Config).Check("time", fset, []*ast.File{file}, nil)
}

func TestCheckTestFilesReportsProblems(t *testing.T) {
	cfg := config{
		Gating:   []tier{{Name: "unit", Packages: []string{"./..."}}, {Name: "browser", Tag: "browser"}},
		Extended: []tier{{Name: "scale", Tag: "scale"}, {Name: "hw", Tag: "hw"}},
	}
	// sleeper returns a test file whose test runs body.
	sleeper := func(body string) string {
		return "package p\n\nimport (\n\"testing\"\n\"time\"\n)\n\nfunc TestX(t *testing.T) { " + body + " }\n"
	}
	// bubble is the same with a helper that calls synctest.Test.
	bubble := func(body string) string {
		return strings.Replace(sleeper(body), "\"time\"\n)\n", "\"time\"\n\"testing/synctest\"\n)\n\n"+
			"func inBubble(t *testing.T, f func()) { synctest.Test(t, func(t *testing.T) { f() }) }\n", 1)
	}
	tests := []struct {
		name  string
		files map[string]string
		want  string // "" for no problem
	}{
		{"plain test", map[string]string{"a_test.go": passingTest}, ""},
		{"short sleeps", map[string]string{"a_test.go": sleeper("time.Sleep(60*time.Millisecond); time.Sleep(40*time.Millisecond)")}, ""},
		{"sleeps that add up", map[string]string{"a_test.go": sleeper("time.Sleep(60*time.Millisecond); time.Sleep(41*time.Millisecond)")}, "sleeps for 101ms"},
		{"two files are counted apart", map[string]string{"a_test.go": sleeper("time.Sleep(60*time.Millisecond)"), "b_test.go": sleeper("time.Sleep(60*time.Millisecond)")}, ""},
		{"sleep without a unit", map[string]string{"a_test.go": sleeper("time.Sleep(2e9)")}, "sleeps for 2s"},
		{"sleep for a constant of another file", map[string]string{
			"a.go": "package p\n\nimport \"time\"\n\nconst delay = 2 * time.Second\n", "a_test.go": sleeper("time.Sleep(delay / 2)"),
		}, "sleeps for 1s"},
		{"renamed import", map[string]string{"a_test.go": "package p\n\nimport clock \"time\"\n\nfunc init() { clock.Sleep(clock.Second) }\n"}, "sleeps for 1s"},
		{"dot import", map[string]string{"a_test.go": "package p\n\nimport . \"time\"\n\nfunc init() { Sleep(Second) }\n"}, "sleeps for 1s"},
		{"other Sleep", map[string]string{"a_test.go": "package p\n\nimport \"fake/clock\"\n\nfunc init() { clock.Sleep(5000000000) }\n"}, ""},
		{"sleep outside tests", map[string]string{"a.go": "package p\n\nimport \"time\"\n\nfunc wait() { time.Sleep(time.Second) }\n", "a_test.go": passingTest}, ""},
		{"sleep in a synctest bubble", map[string]string{"a_test.go": bubble("synctest.Test(t, func(t *testing.T) { time.Sleep(time.Hour) })")}, ""},
		{"sleep in a bubble of a helper", map[string]string{"a_test.go": bubble("inBubble(t, func() { time.Sleep(time.Hour) })")}, ""},
		{"sleep next to a bubble", map[string]string{"a_test.go": bubble("synctest.Test(t, func(t *testing.T) {}); time.Sleep(time.Second)")}, "sleeps for 1s"},
		{"sleep in another function literal", map[string]string{"a_test.go": bubble("func() { time.Sleep(time.Second) }()")}, "sleeps for 1s"},
		{"sleep in an extended tier", map[string]string{"a_test.go": "//go:build scale\n\n" + sleeper("time.Sleep(time.Minute)")}, ""},
		{"sleep in a tagged gating tier", map[string]string{"a_test.go": "//go:build browser\n\n" + sleeper("time.Sleep(time.Minute)")}, "sleeps for 1m0s"},
		{"unknown tag", map[string]string{"a_test.go": "//go:build integration\n\n" + passingTest}, `build tag "integration"`},
		{"unknown negated tag", map[string]string{"a_test.go": "//go:build !race\n\n" + passingTest}, `build tag "race"`},
		{"unknown tag behind a known one", map[string]string{"a_test.go": "//go:build linux || slow\n\n" + passingTest}, `build tag "slow"`},
		{"platform tag", map[string]string{"a_test.go": "//go:build linux\n\n" + passingTest}, ""},
		{"platform in the file name", map[string]string{"a_linux_test.go": passingTest}, ""},
		{"platform that is never used", map[string]string{"a_windows_test.go": passingTest}, "no tier"},
		{"two tags that no tier sets together", map[string]string{"a_test.go": "//go:build scale && hw\n\n" + passingTest}, "no tier"},
		{"nested module", map[string]string{"sub/go.mod": "module sub\n", "sub/deep/a_test.go": passingTest}, "no tier"},
		{"directory that go ignores", map[string]string{"_old/a_test.go": passingTest}, "no tier"},
		{"fixtures and hidden directories", map[string]string{"testdata/a_test.go": "broken", ".other/a_test.go": "broken"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems, err := checkTestFiles(module(t, "", tt.files), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" && len(problems) > 0 || tt.want != "" && !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems = %q, want %q", problems, tt.want)
			}
		})
	}

	t.Run("package without a tier", func(t *testing.T) {
		cfg := config{Gating: []tier{{Name: "e2e", Packages: []string{"./test/..."}}}}
		problems, err := checkTestFiles(module(t, "", map[string]string{"p/a_test.go": passingTest}), cfg)
		if err != nil || len(problems) != 1 || !strings.Contains(problems[0], "no tier") {
			t.Errorf("problems = %q, %v; want one about a missing tier", problems, err)
		}
	})
}
