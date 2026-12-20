package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary also plays the programs that tiers run; see
// TestKillReachesProcessesThatLeftTheGroup.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 {
		pidFile := os.Args[2]
		switch os.Args[1] {
		case "escape":
			// This child leaves the process group. On macOS its environment is
			// hidden, so only its parent gives it away.
			child := inNewSession("sleep", "600")
			if err := child.Start(); err != nil {
				panic(err)
			}
			// This one leaves the group too and exits, so the grandchild is neither
			// in the group nor a descendant.
			if err := inNewSession(os.Args[0], "detach", pidFile).Run(); err != nil {
				panic(err)
			}
			writePID(pidFile+".child", child)
			waitForever()
		case "detach":
			child := inNewSession(os.Args[0], "hang", pidFile)
			if err := child.Start(); err != nil {
				panic(err)
			}
			writePID(pidFile+".grandchild", child)
			os.Exit(0)
		case "hang":
			waitForever()
		}
	}
	os.Exit(m.Run())
}

func inNewSession(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// writePID makes the complete file appear at once.
func writePID(path string, cmd *exec.Cmd) {
	if err := os.WriteFile(path+".tmp", []byte(strconv.Itoa(cmd.Process.Pid)), 0o644); err != nil {
		panic(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		panic(err)
	}
}

func waitForever() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGUSR1)
	<-c
}

// Tests below that set a short limit still leave it about a second, because a
// busy machine can stall a process for several hundred milliseconds.

// module creates a Go module named fake with a limits file and other files.
func module(t *testing.T, limits string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module fake\n\ngo 1.26.0\n")
	write("test/budget.yml", limits)
	for name, content := range files {
		write(name, content)
	}
	return dir
}

const (
	wideLimits = "budget: 4m\nceiling: 5m\npackage: 2m\n"
	unitTier   = "gating: [{name: unit, packages: [./...]}]\n"

	passingTest = "package p\n\nimport \"testing\"\n\nfunc TestPass(t *testing.T) {}\n"
)

func runTool(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(t.Context(), dir, args, &out)
	return code, out.String()
}

func wantOutput(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("the output does not contain %q:\n%s", w, out)
		}
	}
}

func readReport(t *testing.T, dir, name string) report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "test", name))
	if err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPassingRun(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+`
gating:
  - {name: lint, command: ["true"]}
  - {name: unit, packages: [./...]}
  - {name: e2e, packages: [./test/e2e/...], no_checks_yet: true}
`, map[string]string{
		"p/p_test.go": `package p

import (
	"os"
	"testing"
)

func TestRecordsThatItRan(t *testing.T) {
	f, err := os.OpenFile("runs", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("x")
	f.Close()
}

func TestSkipped(t *testing.T) { t.Skip() }
`})

	code, out := runTool(t, dir, "gating")
	if code != exitPass {
		t.Fatalf("exit code = %d, want %d:\n%s", code, exitPass, out)
	}
	wantOutput(t, out, "No checks yet: the e2e tier has no tests", "PASS: gating tiers")

	r := readReport(t, dir, "budget-report.json")
	if r.Status != statusPass || r.BudgetSeconds != 240 || r.CeilingSeconds != 300 || len(r.Failures) != 0 {
		t.Errorf("unexpected report: %+v", r)
	}
	if len(r.Tiers) != 3 || r.Tiers[0].Status != statusPass || r.Tiers[1].Status != statusPass || r.Tiers[2].Status != statusNoChecks {
		t.Fatalf("unexpected tiers: %+v", r.Tiers)
	}
	packages := r.Tiers[1].Packages
	if len(packages) != 1 || packages[0].Package != "p" || packages[0].Seconds <= 0 || packages[0].Tests != 2 || packages[0].Skipped != 1 {
		t.Errorf("unexpected packages: %+v", packages)
	}

	// The second run must not take results from the test cache.
	if code, out := runTool(t, dir, "gating"); code != exitPass {
		t.Fatalf("second run: exit code = %d, want %d:\n%s", code, exitPass, out)
	}
	if runs, _ := os.ReadFile(filepath.Join(dir, "p/runs")); string(runs) != "xx" {
		t.Errorf("the test ran %d times in two runs, want 2", len(runs))
	}
}

func TestRunOverTheBudgetFailsAlthoughTestsPass(t *testing.T) {
	t.Parallel()
	dir := module(t, "budget: 100ms\nceiling: 5m\npackage: 2m\n"+unitTier, map[string]string{"slow/p_test.go": passingTest})

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "pass  slow", "over the budget of 100ms; slowest packages: slow ")
	if r := readReport(t, dir, "budget-report.json"); r.Status != statusFail || len(r.Failures) != 1 {
		t.Errorf("unexpected report: %+v", r)
	}
}

func TestPackageOverItsLimitFailsAlthoughTestsPass(t *testing.T) {
	t.Parallel()
	dir := module(t, "budget: 4m\nceiling: 5m\npackage: 1s\n"+unitTier, map[string]string{"slow/p_test.go": `package p

import (
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	code := m.Run()
	time.Sleep(1200 * time.Millisecond)
	os.Exit(code)
}

func TestPass(t *testing.T) {}
`})

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "pass  slow", "FAIL: tier unit: slow took ", "over the limit of 1s for one package")
}

func TestHungTestIsStoppedAtThePackageLimit(t *testing.T) {
	t.Parallel()
	dir := module(t, "budget: 4m\nceiling: 5m\npackage: 1s\n"+unitTier, map[string]string{"hung/p_test.go": `package p

import (
	"testing"
	"time"
)

func TestHangs(t *testing.T) { t.Parallel(); <-t.Context().Done() }

// go test gives the goroutines to the test that has printed last, and says only then that it has passed.
func TestPasses(t *testing.T) { t.Parallel(); time.Sleep(100 * time.Millisecond); t.Log("not shown") }
`})

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "test timed out after 1s", "TestHangs (1s)", "goroutine ", "hung took ", "over the limit of 1s")
	if strings.Contains(out, "not shown") {
		t.Errorf("the log of a test that has passed is there:\n%s", out)
	}
}

// Each package here would pass, or go unnoticed, if only the exit code of
// `go test` or only the last tier counted.
func TestFailuresAreNotHidden(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+`
gating:
  - {name: lint, command: ["false"]}
  - {name: unit, packages: [./...]}
  - {name: skipped, packages: [./skipped]}
  - {name: gone, packages: [./gone/...]}
  - {name: stale, packages: [./stale], no_checks_yet: true}
`, map[string]string{
		"fails/p_test.go":   "package p\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Error(\"the reason\") }\n",
		"broken/p_test.go":  "package p\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { undefinedName() }\n",
		"dropped/p_test.go": "package p\n\nimport (\n\"os\"\n\"testing\"\n)\n\nfunc TestMain(m *testing.M) { m.Run(); os.Exit(0) }\n\nfunc TestFails(t *testing.T) { t.Fail() }\n",
		"quits/p_test.go":   "package p\n\nimport (\n\"syscall\"\n\"testing\"\n)\n\nfunc TestQuits(t *testing.T) { syscall.Exit(0) }\n",
		"nothing/p_test.go": "package p\n\nimport (\n\"os\"\n\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n\nfunc TestNeverRuns(t *testing.T) {}\n",
		"skipped/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestSkipped(t *testing.T) { t.Skip() }\n",
		"stale/p_test.go":   passingTest,
	})

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out,
		"FAIL: tier lint: exit status 1",
		"FAIL: tier unit: fails failed", "the reason",
		"FAIL: tier unit: broken failed", "undefined: undefinedName",
		"FAIL: tier unit: dropped failed",
		"FAIL: tier unit: quits has no result",
		"FAIL: tier unit: nothing has test files but ran no test",
		"FAIL: tier skipped: every test was skipped",
		"FAIL: tier gone: it has no tests",
		"FAIL: tier stale: it has tests now; remove no_checks_yet",
	)
}

func TestARaceIsFound(t *testing.T) {
	dir := module(t, "budget: 5m\nceiling: 5m\npackage: 2m\n"+unitTier, map[string]string{"racy/p_test.go": `package p

import "testing"

func TestRacy(t *testing.T) {
	n, done := 0, make(chan bool)
	go func() { n++; done <- true }()
	n++
	<-done
}
`})
	code, out := runTool(t, dir, "gating")
	if code == 0 {
		t.Error("the run passed")
	}
	wantOutput(t, out, "WARNING: DATA RACE", "racy failed")
}

// TestMakeTestHasTheSameFlags is for "a failure in make ci can be repeated with make test".
func TestMakeTestHasTheSameFlags(t *testing.T) {
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if want := "\ngo test " + raceFlags[0] + " '" + strings.Join(raceFlags[1:], "' '") + "' ./...\n"; !strings.Contains(strings.ReplaceAll(string(makefile), "\t", ""), want) {
		t.Errorf("the target test of the Makefile does not run %s", want)
	}
}

func TestRunIsKilledAtTheCeiling(t *testing.T) {
	t.Parallel()
	dir := module(t, `
budget: 2s
ceiling: 3s
package: 1s
gating:
  - {name: stuck, command: [sleep, "600"]}
  - {name: later, command: ["true"]}
`, nil)

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "killed at the ceiling of 3s")
	r := readReport(t, dir, "budget-report.json")
	if r.Tiers[0].Status != statusFail || r.Tiers[1].Status != statusNotRun || r.Seconds > 60 {
		t.Errorf("unexpected report: %+v", r)
	}
}

func TestTierIsKilledAtItsLimit(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+`
gating:
  - {name: stuck, command: [sleep, "600"], limit: 200ms}
  - {name: later, command: ["true"]}
`, nil)

	code, out := runTool(t, dir, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "FAIL: tier stuck: killed at its limit of 200ms")
	if r := readReport(t, dir, "budget-report.json"); r.Tiers[1].Status != statusPass {
		t.Errorf("the tier after the killed one has status %q, want %q", r.Tiers[1].Status, statusPass)
	}
}

func TestTimeBeforeTheToolStartedCounts(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+`gating: [{name: lint, command: ["true"]}]`, nil)

	anHourAgo := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
	code, out := runTool(t, dir, "-started", anHourAgo, "gating")
	if code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out, "killed at the ceiling of 5m0s")
}

func TestKillReachesProcessesThatLeftTheGroup(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	dir := module(t, wideLimits+fmt.Sprintf("gating: [{name: stuck, command: [%q, escape, %q]}]", os.Args[0], pidFile), nil)

	// The run ends as soon as both escaped processes exist.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(pidFile + ".child"); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	var out bytes.Buffer
	if code := run(ctx, dir, []string{"gating"}, &out); code != exitFail {
		t.Errorf("exit code = %d, want %d", code, exitFail)
	}
	wantOutput(t, out.String(), "the run was interrupted")

	all, err := listProcesses("")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"child", "grandchild"} {
		data, err := os.ReadFile(pidFile + "." + name)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(string(data))
		if err != nil {
			t.Fatal(err)
		}
		if _, alive := all[pid]; alive {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("the %s survived", name)
		}
	}
}

func TestExtendedTiers(t *testing.T) {
	t.Parallel()
	dir := module(t, wideLimits+unitTier+`
extended:
  - {name: scale, tag: scale, limit: 1m}
  - {name: image, tag: image, limit: 1m, no_checks_yet: true}
  - {name: hw, tag: hw, limit: 1m, needs_hardware: true}
`, map[string]string{
		"plain/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fail() }\n",
		"big/p_test.go":   "//go:build scale\n\n" + passingTest,
	})

	// The failing package has no test with the tag, so it must not run.
	code, out := runTool(t, dir, "extended")
	if code != exitPass {
		t.Errorf("extended: exit code = %d, want %d:\n%s", code, exitPass, out)
	}
	wantOutput(t, out, "pass  big", "No checks yet: the image tier has no tests")
	if r := readReport(t, dir, "extended-report.json"); r.Status != statusPass || len(r.Tiers) != 2 {
		t.Errorf("unexpected report: %+v", r)
	}

	code, out = runTool(t, dir, "extended", "image")
	if code != exitPass {
		t.Errorf("extended image: exit code = %d, want %d", code, exitPass)
	}
	wantOutput(t, out, "NO CHECKS YET: nothing was tested.")
	if strings.Contains(out, "PASS") {
		t.Errorf("a run without tests claims to have passed:\n%s", out)
	}

	code, out = runTool(t, dir, "extended", "typo")
	if code != exitUsage {
		t.Errorf("extended typo: exit code = %d, want %d", code, exitUsage)
	}
	wantOutput(t, out, `no extended tier "typo"`)
}

func TestOuterMakeCannotPassFlagsToTiers(t *testing.T) {
	t.Setenv("MAKEFLAGS", "i")
	t.Setenv("MFLAGS", "-i")
	for _, v := range tierEnv() {
		if strings.HasPrefix(v, "MAKEFLAGS=") || strings.HasPrefix(v, "MFLAGS=") {
			t.Errorf("the tier environment contains %s", v)
		}
	}
}
