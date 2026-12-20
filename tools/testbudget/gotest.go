package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// goPackage is the part of `go list -json` that this tool needs.
type goPackage struct {
	ImportPath   string
	Module       struct{ Path string }
	TestGoFiles  []string
	XTestGoFiles []string
}

func (p goPackage) testFiles() []string { return slices.Concat(p.TestGoFiles, p.XTestGoFiles) }

// rel is the package directory relative to the module root.
func (p goPackage) rel() string { return shortName(p.ImportPath, p.Module.Path) }

func shortName(importPath, module string) string {
	if importPath == module {
		return "."
	}
	return strings.TrimPrefix(importPath, module+"/")
}

// tierPackages returns the packages with tests that belong to a tier.
func (s *suite) tierPackages(ctx context.Context, t tier) ([]goPackage, error) {
	all, err := s.goList(ctx, t.Tag)
	if err != nil {
		return nil, err
	}
	if t.Tag == "" {
		return slices.DeleteFunc(all, func(p goPackage) bool {
			return len(p.testFiles()) == 0 || s.cfg.owner(p.rel()) != t.Name
		}), nil
	}

	untagged, err := s.goList(ctx, "")
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, p := range untagged {
		for _, f := range p.testFiles() {
			known[p.ImportPath+"/"+f] = true
		}
	}
	return slices.DeleteFunc(all, func(p goPackage) bool {
		return !slices.ContainsFunc(p.testFiles(), func(f string) bool { return !known[p.ImportPath+"/"+f] })
	}), nil
}

func (s *suite) goList(ctx context.Context, tag string) ([]goPackage, error) {
	var stdout bytes.Buffer
	err := runProcess(ctx, s.dir, []string{
		"go", "list", "-tags=" + tag, "-json=ImportPath,Module,TestGoFiles,XTestGoFiles", "./...",
	}, &stdout, s.out)
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	var packages []goPackage
	for dec := json.NewDecoder(&stdout); ; {
		var p goPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return packages, nil
		} else if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		packages = append(packages, p)
	}
}

// Package and tier results. A package without a result has statusUnfinished.
const (
	statusPass       = "pass"
	statusFail       = "fail"
	statusUnfinished = "unfinished"
	statusNotRun     = "not run"
	statusNoChecks   = "no checks yet"
)

type packageResult struct {
	Package string  `json:"package"`
	Status  string  `json:"status"`
	Seconds float64 `json:"seconds"` // run time of the test binary, without compiling it
	Tests   int     `json:"tests"`   // top-level tests that ran, including skipped ones
	Skipped int     `json:"skipped"`

	running int  // tests that started and have not ended
	failed  bool // a test failed
}

// testEvents reads the output of `go test -json`. It prints one line for each
// finished package and the full output of every test that did not pass.
type testEvents struct {
	out     io.Writer
	partial []byte
	results map[string]*packageResult // by import path
	started map[string]time.Time
	logs    map[string][]*testLog // by import path, in order of first output
}

type testLog struct {
	test string // "" for output of the package itself
	text strings.Builder
}

// endPassed drops the log of a test that has not failed. What comes after its result is not
// from the test: go test gives the goroutines of a package that hangs to the test that has
// printed last.
func (l *testLog) endPassed() {
	text := l.text.String()
	l.text.Reset()
	for _, result := range []string{"--- PASS: ", "--- SKIP: "} {
		if _, after, ok := strings.Cut(text, result+l.test+" ("); ok {
			_, after, _ = strings.Cut(after, "\n")
			l.text.WriteString(after)
			return
		}
	}
}

func newTestEvents(out io.Writer, packages []goPackage) *testEvents {
	e := &testEvents{
		out:     out,
		results: map[string]*packageResult{},
		started: map[string]time.Time{},
		logs:    map[string][]*testLog{},
	}
	for _, p := range packages {
		e.results[p.ImportPath] = &packageResult{Package: p.rel(), Status: statusUnfinished}
	}
	return e
}

// Write receives the output in pieces of any size.
func (e *testEvents) Write(data []byte) (int, error) {
	e.partial = append(e.partial, data...)
	for {
		line, rest, found := bytes.Cut(e.partial, []byte("\n"))
		if !found {
			return len(data), nil
		}
		e.handle(line)
		e.partial = rest
	}
}

func (e *testEvents) handle(line []byte) {
	var event struct {
		Action, Package, Test, Output string
		Elapsed                       float64
	}
	if json.Unmarshal(line, &event) != nil {
		fmt.Fprintf(e.out, "%s\n", line)
		return
	}
	if event.Action == "build-output" {
		fmt.Fprint(e.out, event.Output)
		return
	}
	result := e.results[event.Package]
	if result == nil {
		return
	}

	finished := event.Action == "pass" || event.Action == "fail" || event.Action == "skip"
	switch {
	case event.Action == "start":
		e.started[event.Package] = time.Now()
	case event.Action == "run":
		result.running++
	case event.Action == "output":
		log := e.log(event.Package, event.Test)
		log.text.WriteString(event.Output)
	case finished && event.Test != "":
		result.running--
		if !strings.Contains(event.Test, "/") {
			result.Tests++
			if event.Action == "skip" {
				result.Skipped++
			}
		}
		if event.Action == "fail" {
			result.failed = true
			break
		}
		e.log(event.Package, event.Test).endPassed()
	case finished:
		result.Status, result.Seconds = statusPass, event.Elapsed
		// The exit code alone is not enough: a TestMain can drop the result of
		// m.Run, and a test can end the process with exit code 0.
		if event.Action == "fail" || result.failed || result.running > 0 {
			result.Status = statusFail
			e.printLogs(event.Package)
		}
		delete(e.logs, event.Package)
		fmt.Fprintf(e.out, "%-4s  %s  %s\n", result.Status, result.Package, seconds(result.Seconds))
	}
}

func (e *testEvents) log(pkg, test string) *testLog {
	for _, l := range e.logs[pkg] {
		if l.test == test {
			return l
		}
	}
	l := &testLog{test: test}
	e.logs[pkg] = append(e.logs[pkg], l)
	return l
}

func (e *testEvents) printLogs(pkg string) {
	for _, l := range e.logs[pkg] {
		fmt.Fprint(e.out, l.text.String())
	}
}

// finish returns the packages with the slowest first. It prints what is known
// about the ones that were killed while they ran.
func (e *testEvents) finish() []packageResult {
	var results []packageResult
	for _, pkg := range slices.Sorted(maps.Keys(e.results)) {
		r := e.results[pkg]
		if start, ok := e.started[pkg]; ok && r.Status == statusUnfinished {
			r.Seconds = time.Since(start).Seconds()
			e.printLogs(pkg)
		}
		results = append(results, *r)
	}
	sortSlowestFirst(results)
	return results
}

func sortSlowestFirst(results []packageResult) {
	slices.SortStableFunc(results, func(a, b packageResult) int { return cmp.Compare(b.Seconds, a.Seconds) })
}
