package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const limitsFile = "../../test/budget.yml"

func readLimits(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(limitsFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCheckedInLimitsAreValid(t *testing.T) {
	if _, err := parseConfig([]byte(readLimits(t))); err != nil {
		t.Error(err)
	}
}

func TestLimitsAboveFifteenMinutesAreRejected(t *testing.T) {
	limits := readLimits(t)
	for _, tt := range []struct{ key, value, want string }{
		{"ceiling", "901s", "never take more than 15m0s"},
		{"budget", "901s", "above ceiling"},
	} {
		line := regexp.MustCompile("(?m)^" + tt.key + ": .*$")
		if !line.MatchString(limits) {
			t.Fatalf("%s does not set %s", limitsFile, tt.key)
		}
		changed := line.ReplaceAllString(limits, tt.key+": "+tt.value)
		_, err := parseConfig([]byte(changed))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("with %s: %s: error = %v, want one that contains %q", tt.key, tt.value, err, tt.want)
		}
	}
}

func TestInvalidLimitsAreRejected(t *testing.T) {
	const limits = "budget: 1m\nceiling: 2m\npackage: 1s\n"
	const gating = "gating: [{name: unit, packages: [./...]}]\n"
	tests := []struct{ name, yaml, want string }{
		{"missing limit", "budget: 1m\nceiling: 2m\n" + gating, "must all be set"},
		{"unknown key", limits + gating + "pakcage: 1s\n", "pakcage"},
		{"duplicate key", limits + gating + "budget: 9m\n", "budget"},
		{"no tiers", limits, "no gating tiers"},
		{"tier that does nothing", limits + "gating: [{name: unit}]", "exactly one of"},
		{"tier of two kinds", limits + "gating: [{name: unit, packages: [./...], tag: x}]", "exactly one of"},
		{"same name twice", limits + "gating: [{name: a, tag: x}, {name: a, tag: y}]", "unique name"},
		{"same tag twice", limits + "gating: [{name: a, tag: x}, {name: b, tag: x}]", "belongs to another tier"},
		{"pattern outside the module", limits + "gating: [{name: a, packages: [fmt]}]", "must start with ./"},
		{"command marked as empty", limits + "gating: [{name: a, command: [x], no_checks_yet: true}]", "only for tiers with Go tests"},
		{"gating tier on hardware", limits + "gating: [{name: a, tag: x, needs_hardware: true}]", "cannot need hardware"},
		{"packages at once, which is only for GitHub", limits + "gating: [{name: a, packages: [./...], packages_at_once: 2}]", "packages_at_once"},
		{"extended tier without limit", limits + gating + "extended: [{name: a, tag: x}]", "needs a tag and a limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseConfig([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one that contains %q", err, tt.want)
			}
		})
	}
}

func TestPackageBelongsToTheTierWithTheClosestPattern(t *testing.T) {
	cfg := config{Gating: []tier{
		{Name: "unit", Packages: []string{"./..."}},
		{Name: "e2e", Packages: []string{"./test/e2e/...", "./one"}},
		{Name: "slow", Packages: []string{"./one/..."}},
	}}
	for rel, want := range map[string]string{
		".":               "unit",
		"internal/web":    "unit",
		"test/e2e":        "e2e",
		"test/e2e/resume": "e2e",
		"test/e2etools":   "unit",
		"one":             "e2e",
		"one/more":        "slow",
	} {
		if got := cfg.owner(rel); got != want {
			t.Errorf("owner(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestEveryExtendedTierHasAMakeTarget(t *testing.T) {
	cfg, err := loadConfig(limitsFile)
	if err != nil {
		t.Fatal(err)
	}
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for _, tier := range cfg.Extended {
		if want := "\ntest-" + tier.Name + ":\n\t$(testbudget) extended " + tier.Name + "\n"; !strings.Contains(string(makefile), want) {
			t.Errorf("the Makefile has no target test-%s that runs the %s tier", tier.Name, tier.Name)
		}
	}
}
