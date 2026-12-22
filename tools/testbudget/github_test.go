package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
)

const (
	githubLimits = "test/budget-github.yml"
	workflowFile = "../../.github/workflows/ci.yml"
)

// workflow is the part of .github/workflows/ci.yml that these tests need.
type workflow struct {
	Jobs map[string]struct {
		Name     string
		Needs    []string
		If       string
		Strategy struct {
			Matrix struct {
				Include []struct{ Job, Tiers string }
			}
		}
		Steps []struct{ Run string }
	}
}

func readWorkflow(t *testing.T) workflow {
	t.Helper()
	data, err := os.ReadFile(workflowFile)
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Load(data, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// problems says what is wrong with the division of the tiers among the jobs.
func (w workflow) problems(gating []tier) []string {
	jobs := map[string][]string{} // by tier
	for _, j := range w.Jobs["tiers"].Strategy.Matrix.Include {
		for _, name := range strings.Fields(j.Tiers) {
			jobs[name] = append(jobs[name], j.Job)
		}
	}
	var problems []string
	for _, t := range gating {
		if n := len(jobs[t.Name]); n != 1 {
			problems = append(problems, fmt.Sprintf("the gating tier %s runs in %d jobs, want 1", t.Name, n))
		}
		delete(jobs, t.Name)
	}
	for name := range jobs {
		problems = append(problems, fmt.Sprintf("the job %s runs %s, which is no gating tier", jobs[name][0], name))
	}
	return problems
}

func TestEveryGatingTierRunsInOneJobOnGitHub(t *testing.T) {
	cfg, err := loadConfig(limitsFile)
	if err != nil {
		t.Fatal(err)
	}
	w := readWorkflow(t)
	for _, p := range w.problems(cfg.Gating) {
		t.Errorf("%s: %s", workflowFile, p)
	}

	// The check itself finds a tier that is new, gone or there twice.
	first := cfg.Gating[0]
	for _, tt := range []struct {
		name   string
		gating []tier
		want   string
	}{
		{"new", append(slices.Clone(cfg.Gating), tier{Name: "new"}), "tier new runs in 0 jobs"},
		{"gone", cfg.Gating[1:], "runs " + first.Name + ", which is no gating tier"},
	} {
		if got := w.problems(tt.gating); len(got) != 1 || !strings.Contains(got[0], tt.want) {
			t.Errorf("%s: problems = %q, want one with %q", tt.name, got, tt.want)
		}
	}
	jobs := w.Jobs["tiers"].Strategy.Matrix.Include
	jobs[len(jobs)-1].Tiers += " " + first.Name
	if got := w.problems(cfg.Gating); len(got) != 1 || !strings.Contains(got[0], "runs in 2 jobs") {
		t.Errorf("twice: problems = %q", got)
	}
}

// A job must really run the tiers of its row, and the check with the fixed name must not
// pass without the jobs.
func TestTheJobsOnGitHub(t *testing.T) {
	w := readWorkflow(t)
	want := "make ci TIERS='${{ matrix.tiers }}' LIMITS=" + githubLimits
	ran := 0
	for _, step := range w.Jobs["tiers"].Steps {
		if strings.Contains(step.Run, want) {
			ran++
		}
	}
	if ran != 1 {
		t.Errorf("%d steps run %q, want 1", ran, want)
	}

	all := w.Jobs["all"]
	if all.Name != "make ci" || all.If != "always()" {
		t.Errorf("the job all has the name %q and runs if %q", all.Name, all.If)
	}
	for id := range w.Jobs {
		if id != "all" && !slices.Contains(all.Needs, id) {
			t.Errorf("the job all does not wait for %s", id)
		}
	}
}

func TestLimitsOnGitHub(t *testing.T) {
	cfg, err := loadConfig(limitsFile)
	if err != nil {
		t.Fatal(err)
	}
	limited := slices.IndexFunc(cfg.Gating, func(t tier) bool { return t.Limit > 0 })
	if limited < 0 {
		t.Fatal("no gating tier has a limit, so this tests nothing")
	}
	got, err := cfg.override(filepath.Join("../..", githubLimits))
	if err != nil {
		t.Fatal(err)
	}
	if got.Budget != 15*time.Minute || got.Ceiling != 15*time.Minute || got.Package != 8*time.Minute {
		t.Errorf("budget %s, ceiling %s, package %s; the owner has decided 15m, 15m and 8m", got.Budget, got.Ceiling, got.Package)
	}
	if got.Gating[limited].Limit != 0 || cfg.Gating[limited].Limit == 0 {
		t.Errorf("the limit of %s is %s, and %s in the original", got.Gating[limited].Name, got.Gating[limited].Limit, cfg.Gating[limited].Limit)
	}
}

func TestInvalidOverridesAreRejected(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, yaml, want string }{
		{"above 15 minutes", "budget: 15m\nceiling: 16m\npackage: 1m\n", "never take more than 15m0s"},
		{"missing limit", "budget: 15m\nceiling: 15m\n", "must all be set"},
		{"list of tiers", wideLimits + unitTier, "gating"},
	} {
		dir := module(t, wideLimits+`gating: [{name: lint, command: ["true"]}]`, map[string]string{"other.yml": tt.yaml})
		code, out := runTool(t, dir, "-override", "other.yml", "gating")
		if code != exitUsage {
			t.Errorf("%s: exit code = %d, want %d", tt.name, code, exitUsage)
		}
		wantOutput(t, out, "other.yml", tt.want)
	}
}

func TestNamedGatingTiers(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+`
gating:
  - {name: first, command: ["true"]}
  - {name: broken, command: ["false"]}
  - {name: slow, command: [sleep, "0.3"], limit: 1ms}
  - {name: unit, packages: [./...]}
  - {name: e2e, packages: [./e2e]}
`, map[string]string{
		"other.yml":     "budget: 3m\nceiling: 3m\npackage: 1m\n",
		"p/p_test.go":   passingTest,
		"e2e/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fail() }\n",
	})

	// The package of the tier e2e, which does not run, must not move to unit.
	code, out := runTool(t, dir, "-override", "other.yml", "gating", "unit", "slow", "first")
	if code != exitPass {
		t.Errorf("exit code = %d, want %d:\n%s", code, exitPass, out)
	}
	wantOutput(t, out, "PASS: only the first, slow, unit tiers")
	r := readReport(t, dir, "budget-report.json")
	if len(r.Tiers) != 3 || r.Tiers[0].Name != "first" || r.Tiers[2].Name != "unit" || r.CeilingSeconds != 180 {
		t.Errorf("unexpected report: %+v", r)
	}

	// Without the other limits, the tier has its own again.
	code, out = runTool(t, dir, "gating", "slow")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "killed at its limit of 1ms")

	code, out = runTool(t, dir, "gating", "first", "typo")
	if code != exitUsage {
		t.Errorf("exit code = %d, want %d", code, exitUsage)
	}
	wantOutput(t, out, `no gating tier "typo"`)
}
