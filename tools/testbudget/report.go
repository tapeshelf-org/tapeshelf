package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

// report is the content of test/budget-report.json and test/extended-report.json.
type report struct {
	Suite          string       `json:"suite"`
	Started        time.Time    `json:"started"`
	Status         string       `json:"status"`
	Seconds        float64      `json:"seconds"`
	StartupSeconds float64      `json:"startup_seconds"` // compiling this tool
	BudgetSeconds  float64      `json:"budget_seconds,omitempty"`
	CeilingSeconds float64      `json:"ceiling_seconds,omitempty"`
	Failures       []string     `json:"failures"`
	Tiers          []tierResult `json:"tiers"`

	path string
}

// newReport also replaces the report file of an earlier run with an unfinished
// one, so that the old result is not taken for this run if this run dies.
func (s *suite) newReport(name, path string) report {
	r := report{
		Suite:          name,
		Started:        s.started,
		Status:         statusUnfinished,
		StartupSeconds: time.Since(s.started).Seconds(),
		Failures:       []string{},
		Tiers:          []tierResult{},
		path:           filepath.Join(s.dir, path),
	}
	if err := r.write(); err != nil {
		r.Failures = append(r.Failures, fmt.Sprintf("the report was not written: %v", err))
	}
	return r
}

func (r *report) write() error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.path, append(data, '\n'), 0o644)
}

func (r *report) setStatus() {
	r.Status = statusNoChecks
	for _, t := range r.Tiers {
		if t.Status != statusNoChecks {
			r.Status = statusPass
		}
	}
	if len(r.Failures) > 0 {
		r.Status = statusFail
	}
}

func (r *report) packages() []packageResult {
	var all []packageResult
	for _, t := range r.Tiers {
		all = append(all, t.Packages...)
	}
	sortSlowestFirst(all)
	return all
}

// slowest names the packages that took the longest, for a failure message.
func (r *report) slowest() string {
	var names []string
	for _, p := range r.packages() {
		if len(names) == 5 || p.Seconds == 0 {
			break
		}
		name := p.Package + " " + seconds(p.Seconds)
		if p.Status == statusUnfinished {
			name += " (unfinished)"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "no Go package had run"
	}
	return "slowest packages: " + strings.Join(names, ", ")
}

func (r *report) print(out io.Writer) {
	fmt.Fprintln(out)
	tiers := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tiers, "TIER\tRESULT\tTIME\tLIMIT")
	fmt.Fprintf(tiers, "(startup)\t-\t%s\t-\n", seconds(r.StartupSeconds))
	for _, t := range r.Tiers {
		fmt.Fprintf(tiers, "%s\t%s\t%s\t%s\n", t.Name, t.Status, seconds(t.Seconds), limit(t.LimitSeconds))
	}
	fmt.Fprintf(tiers, "total\t%s\t%s\t%s\n", r.Status, seconds(r.Seconds), limit(r.BudgetSeconds))
	tiers.Flush()
	fmt.Fprintln(out)

	if all := r.packages(); len(all) > 0 {
		packages := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		fmt.Fprintln(packages, "PACKAGE\tRESULT\tTIME\tTESTS\tSKIPPED")
		for _, p := range all {
			fmt.Fprintf(packages, "%s\t%s\t%s\t%d\t%d\n", p.Package, p.Status, seconds(p.Seconds), p.Tests, p.Skipped)
		}
		packages.Flush()
		fmt.Fprintln(out)
	}

	for _, f := range r.Failures {
		fmt.Fprintln(out, "FAIL:", f)
	}
	switch r.Status {
	case statusPass:
		fmt.Fprintf(out, "PASS: %s tiers, %s\n", r.Suite, seconds(r.Seconds))
	case statusNoChecks:
		fmt.Fprintln(out, "NO CHECKS YET: nothing was tested.")
	}
}

func seconds(s float64) string { return fmt.Sprintf("%.1fs", s) }

func limit(s float64) string {
	if s == 0 {
		return "-"
	}
	return time.Duration(s * float64(time.Second)).String()
}
