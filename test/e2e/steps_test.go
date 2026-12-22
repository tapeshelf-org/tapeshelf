package e2e

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// TestMain compares the steps of every job that a scenario has looked at with the list in
// docs/api.md, "Jobs and queue". Here all kinds of jobs run as they do at home, so when all
// scenarios have run, each step of the list must have come.
func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	all := !slices.ContainsFunc([]string{"test.run", "test.skip", "test.list"}, func(name string) bool {
		return flag.Lookup(name).Value.String() != ""
	})
	if code == 0 {
		content, err := os.ReadFile("../../docs/api.md")
		if err != nil {
			panic(err)
		}
		if problems := stepsSeen.problems(documentedSteps(string(content)), all); len(problems) > 0 {
			fmt.Fprintf(os.Stderr, "the steps of jobs are not as docs/api.md lists them:\n  %s\n", strings.Join(problems, "\n  "))
			code = 1
		}
	}
	os.Exit(code)
}

var (
	stepsLine = regexp.MustCompile("(?m)^- (`[a-z_]+`(?: and `[a-z_]+`)*): (.*?)(?:\\. .*|\\.)$")
	codeWord  = regexp.MustCompile("`([a-z_]+)`")
)

// documentedSteps returns the steps of each kind of job in their order. They are what the first
// sentence of its line names, each where it comes first.
func documentedSteps(document string) map[string][]string {
	_, list, _ := strings.Cut(document, "\nThe steps of each kind, in their order.")
	list, _, _ = strings.Cut(list, "\n#")
	steps := map[string][]string{}
	for _, line := range stepsLine.FindAllStringSubmatch(list, -1) {
		var names []string
		for _, m := range codeWord.FindAllStringSubmatch(line[2], -1) {
			if !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
		for _, kind := range codeWord.FindAllStringSubmatch(line[1], -1) {
			steps[kind[1]] = names
		}
	}
	return steps
}

// stepsSeen has the steps of all jobs that the scenarios of this package have looked at.
var stepsSeen seenSteps

// seenSteps are lists of steps by the kind of the job. Each is there once, as names with
// spaces between them, and is true if a job had it before it began.
type seenSteps struct {
	mu    sync.Mutex
	lists map[string]map[string]bool
}

func (s *seenSteps) add(j api.Job) {
	var names []string
	for _, step := range j.Steps {
		names = append(names, step.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lists == nil {
		s.lists = map[string]map[string]bool{}
	}
	if s.lists[j.Kind] == nil {
		s.lists[j.Kind] = map[string]bool{}
	}
	list := strings.Join(names, " ")
	s.lists[j.Kind][list] = s.lists[j.Kind][list] || j.StartedAt == nil
}

// problems returns how the jobs differ from the document. all says that every scenario has run.
func (s *seenSteps) problems(documented map[string][]string, all bool) (problems []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	came := map[string]bool{}
	for kind, lists := range s.lists {
		order := documented[kind]
		if order == nil {
			report("%s is not in the document", kind)
			continue
		}
		for list, planned := range lists {
			names := strings.Fields(list)
			var places []int
			for _, name := range names {
				came[kind+" "+name] = true
				place := slices.Index(order, name)
				if place < 0 {
					report("%s has the step %s, which the document does not name", kind, name)
				}
				places = append(places, place)
			}
			// A job that has begun may do something again, and a copy that loses one of its two drives
			// reads only then. The order is that of a job which has everything before it.
			if planned && !slices.IsSorted(places) {
				report("%s has the steps in the order %s", kind, list)
			}
		}
	}
	for kind, steps := range documented {
		for _, step := range steps {
			if all && !came[kind+" "+step] {
				report("%s never has the step %s, which the document names", kind, step)
			}
		}
	}
	slices.Sort(problems)
	return slices.Compact(problems)
}

func TestWrongStepsAreFound(t *testing.T) {
	t.Parallel()
	documented := documentedSteps("\nThe steps of each kind, in their order. Text:\n\n" +
		"- `write`: `plan`, `format` for a new tape, `write`, and from `plan` on once more. Without `clean`.\n" +
		"- `check` and `drive_check`: `verify`.\n\n### Drives\n\n- `other`: `read`.\n")
	if got := fmt.Sprint(documented); got != "map[check:[verify] drive_check:[verify] write:[plan format write]]" {
		t.Errorf("the document has %s", got)
	}
	for _, tt := range []struct {
		kind, steps string
		begun       bool
		want        string
	}{
		{"write", "plan format write", false, "check never has the step verify, which the document names; drive_check never has the step verify, which the document names"},
		{"write", "plan write plan format write", true, "check never has the step verify, which the document names; drive_check never has the step verify, which the document names"},
		{"write", "plan write", false, "check never has the step verify, which the document names; drive_check never has the step verify, which the document names; write never has the step format, which the document names"},
		{"write", "plan write format", false, "write has the steps in the order plan write format"},
		{"check", "read", true, "check has the step read, which the document does not name"},
		{"clean", "clean", false, "clean is not in the document"},
	} {
		var seen seenSteps
		j := api.Job{Kind: tt.kind}
		for _, name := range strings.Fields(tt.steps) {
			j.Steps = append(j.Steps, api.JobStep{Name: name, State: job.StepPending})
		}
		if tt.begun {
			j.StartedAt = new(time.Now())
		}
		seen.add(j)
		all := strings.Contains(tt.want, "never")
		if got := strings.Join(seen.problems(documented, all), "; "); got != tt.want {
			t.Errorf("%s with %s: %s\nwant %s", tt.kind, tt.steps, got, tt.want)
		}
	}
}
