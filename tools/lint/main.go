// Command lint runs every static check of the project: the standard tools, and
// the rules of AGENTS.md that a machine can check. The Makefile calls it.
// "Lint rules" in AGENTS.md lists the rules and says how to add one.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const usage = `usage:
  lint [flags]         run everything
  lint [flags] tools   only the standard tools
  lint [flags] rules   only the rules of this project
`

// step is a check that runs on its own, at the same time as the others. It
// returns what the user has to fix, or "". An error means that it could not
// check anything.
type step struct {
	name string
	run  func(ctx context.Context, root string) (problems string, err error)
}

// skipped is the error of a step whose tools are missing here but not in
// `make ci`.
type skipped string

func (s skipped) Error() string { return string(s) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, ".", os.Args[1:], os.Stdout))
}

// run executes the command line args with root as the module root and returns
// the exit code.
func run(ctx context.Context, root string, args []string, out io.Writer) int {
	flags := flag.NewFlagSet("lint", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() {
		fmt.Fprint(out, usage)
		flags.PrintDefaults()
	}
	requireNPM := flags.Bool("require-npm", false, "fail instead of skipping the checks of htmx when npm or Python is missing")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	tools := []step{
		{"gofmt", gofmt},
		{"templ fmt", templFmt},
		{"go vet", vet},
		{"staticcheck", staticcheck},
		{"htmx upgrade check", htmxCheck(*requireNPM)},
		{"vendored scripts", vendoredCheck(*requireNPM)},
	}
	own := []step{{"rules", checkRules}}
	switch strings.Join(flags.Args(), " ") {
	case "":
		return runSteps(ctx, root, append(tools, own...), out)
	case "tools":
		return runSteps(ctx, root, tools, out)
	case "rules":
		return runSteps(ctx, root, own, out)
	}
	flags.Usage()
	return 2
}

// runSteps runs all steps, also after one has failed, so that one run shows
// every problem. It prints the problems first and then one line for each step.
func runSteps(ctx context.Context, root string, steps []step, out io.Writer) int {
	type result struct {
		problems string
		err      error
		took     time.Duration
	}
	results := make([]chan result, len(steps))
	for i, s := range steps {
		results[i] = make(chan result, 1)
		go func() {
			start := time.Now()
			problems, err := s.run(ctx, root)
			results[i] <- result{problems, err, time.Since(start)}
		}()
	}

	code := 0
	var summary strings.Builder
	for i, s := range steps {
		r := <-results[i]
		status, note := "ok", ""
		if reason, ok := r.err.(skipped); ok {
			status, note = "skip", ": "+string(reason)
		} else if r.err != nil || r.problems != "" {
			status, code = "FAIL", 1
			fmt.Fprintf(out, "=== %s\n%s", s.name, r.problems)
			if r.err != nil {
				fmt.Fprintln(out, r.err)
			}
			fmt.Fprintln(out)
		}
		fmt.Fprintf(&summary, "%-4s  %s  %.1fs%s\n", status, s.name, r.took.Seconds(), note)
	}
	fmt.Fprint(out, summary.String())
	return code
}
