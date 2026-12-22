package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type suite struct {
	dir     string // module root
	out     io.Writer
	cfg     config
	started time.Time
}

type tierResult struct {
	Name         string          `json:"name"`
	Status       string          `json:"status"`
	Seconds      float64         `json:"seconds"` // wall clock, with compiling
	LimitSeconds float64         `json:"limit_seconds,omitempty"`
	Packages     []packageResult `json:"packages,omitempty"`

	failures []string
}

func (r *tierResult) fail(format string, args ...any) {
	r.Status = statusFail
	r.failures = append(r.failures, "tier "+r.Name+": "+fmt.Sprintf(format, args...))
}

// runGating runs gating tiers, also after one has failed, so that one run shows all
// problems. The budget and the ceiling are for all of them together.
func (s *suite) runGating(ctx context.Context, tiers []tier) int {
	ctx, cancel := context.WithDeadline(ctx, s.started.Add(s.cfg.Ceiling))
	defer cancel()

	name := "gating"
	if len(tiers) < len(s.cfg.Gating) {
		// A part must not look like the whole suite.
		var names []string
		for _, t := range tiers {
			names = append(names, t.Name)
		}
		name = "only the " + strings.Join(names, ", ")
	}
	r := s.newReport(name, "test/budget-report.json")
	r.BudgetSeconds = s.cfg.Budget.Seconds()
	r.CeilingSeconds = s.cfg.Ceiling.Seconds()
	s.runTiers(ctx, &r, tiers, true)

	elapsed := time.Since(s.started)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		r.Failures = append(r.Failures, fmt.Sprintf("the run was killed at the ceiling of %s; %s",
			s.cfg.Ceiling, r.slowest()))
	case elapsed > s.cfg.Budget:
		r.Failures = append(r.Failures, fmt.Sprintf("the run took %s, over the budget of %s; %s",
			seconds(elapsed.Seconds()), s.cfg.Budget, r.slowest()))
	}
	return s.finish(r)
}

// runExtended runs extended tiers. Only their own limits apply.
func (s *suite) runExtended(ctx context.Context, tiers []tier) int {
	r := s.newReport("extended", "test/extended-report.json")
	s.runTiers(ctx, &r, tiers, false)
	return s.finish(r)
}

func (s *suite) runTiers(ctx context.Context, r *report, tiers []tier, gating bool) {
	for _, t := range tiers {
		if ctx.Err() != nil {
			r.Tiers = append(r.Tiers, tierResult{Name: t.Name, Status: statusNotRun, LimitSeconds: t.Limit.Seconds()})
			continue
		}
		fmt.Fprintf(s.out, "=== %s\n", t.Name)
		result := s.runTier(ctx, t, gating)
		r.Tiers = append(r.Tiers, result)
		r.Failures = append(r.Failures, result.failures...)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		r.Failures = append(r.Failures, "the run was interrupted")
	}
}

func (s *suite) runTier(parent context.Context, t tier, gating bool) tierResult {
	ctx := parent
	if t.Limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, t.Limit)
		defer cancel()
	}
	start := time.Now()
	r := tierResult{Name: t.Name, Status: statusPass, LimitSeconds: t.Limit.Seconds()}
	if len(t.Command) > 0 {
		if err := runProcess(ctx, s.dir, t.Command, s.out, s.out); err != nil {
			r.fail("%v", err)
		}
	} else {
		s.runGoTier(ctx, t, gating, &r)
	}
	r.Seconds = time.Since(start).Seconds()

	switch {
	case parent.Err() != nil:
		// The whole run ended; the caller reports why.
		r.Status = statusFail
	case ctx.Err() != nil:
		only := report{Tiers: []tierResult{r}}
		r.fail("killed at its limit of %s; %s", t.Limit, only.slowest())
	}
	return r
}

// raceFlags turn the race detector on for everything except the engine of SQLite, where it
// would take most of the time of the suite. "Gating tiers" in AGENTS.md has the reasons,
// and why this must not be all of modernc.org. The library of C functions and the allocator,
// which the engine calls all the time, keep the detector, but not the checks of pointers that
// come with it. `make test` has the same flags.
var raceFlags = []string{
	"-race", "-gcflags=modernc.org/sqlite/lib=-race=false",
	"-gcflags=modernc.org/libc=-d=checkptr=0", "-gcflags=modernc.org/memory=-d=checkptr=0",
}

func (s *suite) runGoTier(ctx context.Context, t tier, gating bool, r *tierResult) {
	packages, err := s.tierPackages(ctx, t)
	switch {
	case err != nil:
		r.fail("%v", err)
		return
	case ctx.Err() != nil:
		return
	case len(packages) == 0 && t.NoChecksYet:
		r.Status = statusNoChecks
		fmt.Fprintf(s.out, "No checks yet: the %s tier has no tests, so it tested nothing.\n", t.Name)
		return
	case len(packages) == 0:
		r.fail("it has no tests. If that is right, set no_checks_yet in the limits file")
		return
	case t.NoChecksYet:
		r.fail("it has tests now; remove no_checks_yet from the limits file")
	}

	// -count=1 turns the test cache off: a cached result would hide the real
	// duration. -timeout makes a hung test print its goroutines and fail.
	argv := []string{"go", "test", "-json", "-count=1", "-tags=" + t.Tag}
	if gating {
		argv = append(append(argv, raceFlags...), "-timeout="+s.cfg.Package.String())
	} else {
		argv = append(argv, "-timeout="+t.Limit.String())
	}
	if t.atOnce > 0 {
		argv = append(argv, "-p="+strconv.Itoa(t.atOnce))
	}
	for _, p := range packages {
		argv = append(argv, p.ImportPath)
	}
	events := newTestEvents(s.out, packages)
	err = runProcess(ctx, s.dir, argv, events, s.out)
	r.Packages = events.finish()
	killed := ctx.Err() != nil

	ran, failed := 0, false
	for _, p := range r.Packages {
		ran += p.Tests - p.Skipped
		switch {
		case p.Status == statusFail:
			failed = true
			r.fail("%s failed", p.Package)
		case p.Status == statusUnfinished && !killed:
			failed = true
			r.fail("%s has no result", p.Package)
		case p.Status == statusPass && p.Tests == 0:
			r.fail("%s has test files but ran no test", p.Package)
		}
		if gating && p.Seconds >= s.cfg.Package.Seconds() {
			r.fail("%s took %s, over the limit of %s for one package", p.Package, seconds(p.Seconds), s.cfg.Package)
		}
	}
	if err != nil && !failed {
		r.fail("go test: %v", err)
	}
	if ran == 0 && !failed && !killed {
		r.fail("every test was skipped, so it tested nothing")
	}
}

// finish prints the tables, writes the report file and returns the exit code.
func (s *suite) finish(r report) int {
	r.Seconds = time.Since(s.started).Seconds()
	r.setStatus()
	if err := r.write(); err != nil {
		r.Failures = append(r.Failures, fmt.Sprintf("the report was not written: %v", err))
		r.setStatus()
	}
	r.print(s.out)
	if r.Status == statusFail {
		return exitFail
	}
	return exitPass
}
