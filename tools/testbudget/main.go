// Command testbudget runs the tiers of the test suite one after another and
// fails when they take longer than test/budget.yml allows, even if every test
// passed. The Makefile calls it; see "Test budget" in AGENTS.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

const usage = `usage:
  testbudget [flags] gating              run every gating tier within the budget
  testbudget [flags] gating <tier>...    run only the named gating tiers
  testbudget [flags] extended            run every extended tier that needs no hardware
  testbudget [flags] extended <tier>...  run the named extended tiers
`

// Exit codes.
const (
	exitPass  = 0
	exitFail  = 1
	exitUsage = 2
)

func main() {
	// SIGPIPE is here so that a closed output, as in `make ci | head`, stops the
	// running tier instead of leaving it behind.
	ctx, stop := signal.NotifyContext(context.Background(),
		syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer stop()
	os.Exit(run(ctx, ".", os.Args[1:], os.Stdout))
}

// run executes the command line args with dir as the module root.
func run(ctx context.Context, dir string, args []string, out io.Writer) int {
	now := time.Now()
	flags := flag.NewFlagSet("testbudget", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() {
		fmt.Fprint(out, usage)
		flags.PrintDefaults()
	}
	configPath := flags.String("config", "test/budget.yml", "limits file, relative to the module root")
	overridePath := flags.String("override", "",
		"file with other limits for the gating tiers, relative to the module root; without it, those of -config apply")
	started := flags.Int64("started", now.Unix(),
		"Unix time at which the run began, so that compiling this tool counts too")
	if err := flags.Parse(args); err != nil {
		return exitUsage
	}

	cfg, err := loadConfig(filepath.Join(dir, *configPath))
	if err != nil {
		fmt.Fprintln(out, "testbudget:", err)
		return exitUsage
	}
	if *overridePath != "" {
		if cfg, err = cfg.override(filepath.Join(dir, *overridePath)); err != nil {
			fmt.Fprintln(out, "testbudget:", err)
			return exitUsage
		}
	}
	s := suite{dir: dir, out: &lockedWriter{w: out}, cfg: cfg, started: now}
	// Subtracting keeps the monotonic clock reading, so later changes to the
	// system clock do not matter.
	if early := now.Sub(time.Unix(*started, 0)); early > time.Second {
		s.started = now.Add(-early)
	}

	switch names := flags.Args(); {
	case len(names) >= 1 && names[0] == "gating":
		tiers, err := cfg.gatingTiers(names[1:])
		if err != nil {
			fmt.Fprintln(out, "testbudget:", err)
			return exitUsage
		}
		return s.runGating(ctx, tiers)
	case len(names) >= 1 && names[0] == "extended":
		tiers, err := cfg.extendedTiers(names[1:])
		if err != nil {
			fmt.Fprintln(out, "testbudget:", err)
			return exitUsage
		}
		return s.runExtended(ctx, tiers)
	default:
		flags.Usage()
		return exitUsage
	}
}

// lockedWriter lets the standard output and the standard error of a tier share
// one destination.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(data)
}

// gatingTiers returns the named tiers in the order of the limits file, or all.
func (c config) gatingTiers(names []string) ([]tier, error) {
	if len(names) == 0 {
		return c.Gating, nil
	}
	for _, name := range names {
		if !slices.ContainsFunc(c.Gating, func(t tier) bool { return t.Name == name }) {
			return nil, fmt.Errorf("there is no gating tier %q in the limits file", name)
		}
	}
	return slices.DeleteFunc(slices.Clone(c.Gating), func(t tier) bool { return !slices.Contains(names, t.Name) }), nil
}

// extendedTiers returns the named tiers, or all that need no hardware.
func (c config) extendedTiers(names []string) ([]tier, error) {
	var tiers []tier
	if len(names) == 0 {
		for _, t := range c.Extended {
			if !t.NeedsHardware {
				tiers = append(tiers, t)
			}
		}
		return tiers, nil
	}
	for _, name := range names {
		i := slices.IndexFunc(c.Extended, func(t tier) bool { return t.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("there is no extended tier %q in the limits file", name)
		}
		tiers = append(tiers, c.Extended[i])
	}
	return tiers, nil
}
