package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// maxCeiling is the owner's limit for the full suite. It is in code so that a
// change to the limits file alone cannot exceed it.
const maxCeiling = 15 * time.Minute

type config struct {
	Budget   time.Duration `yaml:"budget"`
	Ceiling  time.Duration `yaml:"ceiling"`
	Package  time.Duration `yaml:"package"`
	Gating   []tier        `yaml:"gating"`
	Extended []tier        `yaml:"extended"`
}

// tier is one step of a suite. Exactly one of Command, Packages and Tag is set.
type tier struct {
	Name          string        `yaml:"name"`
	Command       []string      `yaml:"command"`
	Packages      []string      `yaml:"packages"`
	Tag           string        `yaml:"tag"`
	Limit         time.Duration `yaml:"limit"`
	NoChecksYet   bool          `yaml:"no_checks_yet"`
	NeedsHardware bool          `yaml:"needs_hardware"`
}

func loadConfig(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config{}, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// overrides is the content of a file such as test/budget-github.yml: limits for another
// computer. It cannot name tiers, so test/budget.yml has the only list of them.
type overrides struct {
	Budget  time.Duration `yaml:"budget"`
	Ceiling time.Duration `yaml:"ceiling"`
	Package time.Duration `yaml:"package"`
}

// override replaces the limits of c with those of the file at path. The gating tiers lose
// the limits of their own, which are for the computer of the limits file.
func (c config) override(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config{}, err
	}
	var o overrides
	if err := yaml.Load(data, &o, yaml.WithKnownFields()); err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	c.Budget, c.Ceiling, c.Package = o.Budget, o.Ceiling, o.Package
	c.Gating = slices.Clone(c.Gating)
	for i := range c.Gating {
		c.Gating[i].Limit = 0
	}
	if err := c.validate(); err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func parseConfig(data []byte) (config, error) {
	var cfg config
	if err := yaml.Load(data, &cfg, yaml.WithKnownFields()); err != nil {
		return config{}, err
	}
	return cfg, cfg.validate()
}

func (c config) validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Budget <= 0 || c.Ceiling <= 0 || c.Package <= 0 {
		bad("budget, ceiling and package must all be set to more than 0")
	}
	if c.Ceiling > maxCeiling {
		bad("ceiling is %s; the full suite may never take more than %s", c.Ceiling, maxCeiling)
	}
	if c.Budget > c.Ceiling {
		bad("budget (%s) is above ceiling (%s)", c.Budget, c.Ceiling)
	}
	if len(c.Gating) == 0 {
		bad("there are no gating tiers")
	}

	names, tags := map[string]bool{}, map[string]bool{}
	for i, t := range append(c.Gating[:len(c.Gating):len(c.Gating)], c.Extended...) {
		extended := i >= len(c.Gating)
		if t.Name == "" || names[t.Name] {
			bad("tier %q: every tier needs a unique name", t.Name)
		}
		names[t.Name] = true

		kinds := 0
		for _, set := range []bool{len(t.Command) > 0, len(t.Packages) > 0, t.Tag != ""} {
			if set {
				kinds++
			}
		}
		if kinds != 1 {
			bad("tier %q needs exactly one of command, packages and tag", t.Name)
		}
		if t.Tag != "" && tags[t.Tag] {
			bad("tier %q: tag %q belongs to another tier", t.Name, t.Tag)
		}
		tags[t.Tag] = true
		for _, p := range t.Packages {
			if p != "." && !strings.HasPrefix(p, "./") {
				bad("tier %q: package pattern %q must start with ./", t.Name, p)
			}
		}
		if t.Limit < 0 {
			bad("tier %q: limit must be more than 0", t.Name)
		}
		if len(t.Command) > 0 && t.NoChecksYet {
			bad("tier %q: no_checks_yet is only for tiers with Go tests", t.Name)
		}
		if extended && (t.Tag == "" || t.Limit == 0) {
			bad("extended tier %q needs a tag and a limit", t.Name)
		}
		if !extended && t.NeedsHardware {
			bad("gating tier %q cannot need hardware", t.Name)
		}
	}
	return errors.Join(errs...)
}

// owner returns the name of the gating tier that runs the untagged tests of a
// package, or "" if none does. rel is the package directory relative to the
// module root, "." for the root itself.
func (c config) owner(rel string) string {
	name, best := "", 0
	for _, t := range c.Gating {
		for _, p := range t.Packages {
			if m := matchPattern(p, rel); m > best {
				name, best = t.Name, m
			}
		}
	}
	return name
}

// matchPattern returns how closely a pattern such as ./test/e2e/... or ./cmd
// matches the package directory rel: 0 for no match, more for a longer path,
// and most for the exact package.
func matchPattern(pattern, rel string) int {
	pattern = strings.TrimPrefix(pattern, "./")
	if pattern == "..." {
		return 1
	}
	if pattern == rel {
		return 2*len(pattern) + 2
	}
	parent, ok := strings.CutSuffix(pattern, "/...")
	if ok && (rel == parent || strings.HasPrefix(rel, parent+"/")) {
		return 2*len(parent) + 1
	}
	return 0
}
