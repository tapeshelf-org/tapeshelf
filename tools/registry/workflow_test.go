package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// workflow is the part of a workflow of GitHub Actions that these tests need.
type workflow struct {
	On struct {
		Push struct {
			Branches []string
			Tags     []string
		}
		Others map[string]any `yaml:",inline"`
	}
	Permissions map[string]string
	Jobs        map[string]job
}

type job struct {
	Needs       []string
	If          string
	Timeout     int `yaml:"timeout-minutes"`
	Permissions map[string]string
	Steps       []step
}

type step struct {
	Name, Uses, Run, If string
	With                map[string]string
	Env                 map[string]string
}

const (
	imageOnly = "github.event_name == 'push' && github.ref == 'refs/heads/main' && github.repository == 'tapeshelf-org/tapeshelf'"
	pushOnly  = "vars.PUSH_IMAGE == 'yes'"
)

// problems says which rules a workflow breaks that keep the image private and tested. imageJob
// is true for the workflow that has the job `image`.
func problems(text string, imageJob bool) (found []string) {
	say := func(format string, args ...any) { found = append(found, fmt.Sprintf(format, args...)) }
	var w workflow
	if err := yaml.Load([]byte(text), &w); err != nil {
		return []string{err.Error()}
	}
	for event := range w.On.Others {
		if event != "pull_request" {
			say("runs for %s", event)
		}
	}
	if !slices.Equal(w.On.Push.Branches, []string{"main"}) || w.On.Push.Tags != nil {
		say("runs for pushes to %q and the tags %q", w.On.Push.Branches, w.On.Push.Tags)
	}
	if strings.Contains(text, "secrets.") {
		say("uses a secret")
	}
	onlyReads := func(p map[string]string) bool { return len(p) == 1 && p["contents"] == "read" }
	if !onlyReads(w.Permissions) {
		say("every job has the rights %v", w.Permissions)
	}
	pinned := regexp.MustCompile(`^[\w-]+/[\w/-]+@[0-9a-f]{40}$`)
	for id, j := range w.Jobs {
		if j.Permissions != nil && !onlyReads(j.Permissions) && !(imageJob && id == "image") {
			say("the job %s has the rights %v", id, j.Permissions)
		}
		for _, s := range j.Steps {
			if s.Uses != "" && !pinned.MatchString(s.Uses) {
				say("%s is not pinned by its commit", s.Uses)
			}
		}
	}
	if !imageJob {
		return found
	}

	image := w.Jobs["image"]
	if !slices.Equal(image.Needs, []string{"all"}) || image.If != imageOnly {
		say("the job image waits for %q and runs if %q", image.Needs, image.If)
	}
	if image.Timeout == 0 || image.Timeout > 45 {
		say("the job image has a limit of %d minutes", image.Timeout)
	}
	if len(image.Permissions) != 2 || image.Permissions["contents"] != "read" || image.Permissions["packages"] != "write" {
		say("the job image has the rights %v", image.Permissions)
	}
	// Where something happens, by the number of the step; -1 if it never does.
	first := func(text string) int {
		return slices.IndexFunc(image.Steps, func(s step) bool { return strings.Contains(s.Run, text) })
	}
	var (
		before = first(`registry private "$IMAGE"`)
		build  = first("make image IMAGE=tapeshelf-candidate\n")
		test   = first("make test-image")
		push   = first(`docker push "$IMAGE:$commit"`)
		after  = first(`registry private "$IMAGE" "$COMMIT" ltfs-cache`)
		tags   = first(`docker push "$IMAGE:$tag"`)
	)
	if order := []int{before, build, test, push, after, tags}; order[0] < 0 || !slices.IsSorted(order) || len(slices.Compact(order)) != 6 {
		say("the job image checks, builds, tests, pushes, checks and tags in the steps %v", order)
		return found
	}
	const id = "${{ steps.build.outputs.id }}"
	if image.Steps[test].Env["TAPESHELF_TEST_IMAGE"] != id || image.Steps[push].Env["ID"] != id || image.Steps[tags].Env["ID"] != id {
		say("the image that is tested is not the one that is pushed")
	}
	if image.Steps[test].If != "" {
		say("the test runs only if %s", image.Steps[test].If)
	}
	for i, s := range image.Steps {
		// Artifacts and caches of a public repository can be read by others.
		if s.Uses != "" && !strings.HasPrefix(s.Uses, "actions/checkout@") {
			say("the job image uses %s", s.Uses)
		}
		if strings.HasPrefix(s.Uses, "actions/checkout@") && (s.With["fetch-depth"] != "0" || s.With["persist-credentials"] != "false") {
			say("the job image checks out with %v", s.With)
		}
		if strings.Contains(s.Run, "type=gha") {
			say("the step %q writes to the cache of Actions", s.Name)
		}
		switch usesRegistry := strings.Contains(s.Run, "docker push") || strings.Contains(s.Run, "docker login") || s.Env["GITHUB_TOKEN"] != ""; {
		case i == after:
			// It also runs after a push that has failed.
			if s.If != "${{ !cancelled() && steps.push.outcome != 'skipped' }}" {
				say("the check after the push runs if %q", s.If)
			}
		case usesRegistry && s.If != pushOnly:
			say("the step %q runs if %q", s.Name, s.If)
		}
	}
	return found
}

func TestTheWorkflowKeepsTheImagePrivate(t *testing.T) {
	t.Parallel()
	const dir = "../../.github/workflows"
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ci string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if f.Name() == "ci.yml" {
			ci = string(data)
		}
		for _, p := range problems(string(data), f.Name() == "ci.yml") {
			t.Errorf("%s: %s", f.Name(), p)
		}
	}

	// The check itself finds what it is for.
	for _, tt := range []struct{ old, new, want string }{
		{"  pull_request:\n", "  pull_request_target:\n", "runs for pull_request_target"},
		{"branches: [main]", "branches: [main, next]", "runs for pushes to"},
		{"branches: [main]", "branches: [main]\n    tags: [v1]", "runs for pushes to"},
		{"permissions:\n  contents: read\n", "permissions:\n  contents: read\n  packages: write\n", "every job has the rights"},
		{"permissions:\n  contents: read\n", "", "every job has the rights"},
		{"    strategy:\n", "    permissions: {packages: write}\n    strategy:\n", "the job tiers has the rights"},
		{"      packages: write\n", "      packages: write\n      actions: write\n", "the job image has the rights"},
		{"github.token", "secrets.PAT", "uses a secret"},
		{"actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", "actions/checkout@v7", "is not pinned"},
		{"needs: [all]", "needs: [tiers]", "the job image waits for"},
		{"github.event_name == 'push' && ", "", "the job image waits for"},
		{"timeout-minutes: 45", "timeout-minutes: 360", "a limit of 360"},
		{"run: make test-image\n", "run: echo\n", "in the steps"},
		{`run: go run ./tools/registry private "$IMAGE" "$COMMIT" ltfs-cache`, "run: echo", "in the steps"},
		{"TAPESHELF_TEST_IMAGE: ${{ steps.build.outputs.id }}", "TAPESHELF_TEST_IMAGE: other", "is not the one that is pushed"},
		{"        id: push\n        if: vars.PUSH_IMAGE == 'yes'\n", "        id: push\n", "runs if"},
		{"!cancelled() && steps.push.outcome", "steps.push.outcome", "the check after the push"},
		{"          fetch-depth: 0\n", "", "checks out with"},
		{"--cache-to type=inline", "--cache-to type=gha", "cache of Actions"},
		{"      - name: Delete old images\n", "      - uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9\n      - name: Delete old images\n", "the job image uses"},
	} {
		if !strings.Contains(ci, tt.old) {
			t.Errorf("ci.yml has no %q", tt.old)
			continue
		}
		if got := strings.Join(problems(strings.ReplaceAll(ci, tt.old, tt.new), true), "\n"); !strings.Contains(got, tt.want) {
			t.Errorf("with %q in place of %q: problems = %q, want %q", tt.new, tt.old, got, tt.want)
		}
	}
	const other = "on: {push: {branches: [main]}}\npermissions: {contents: read}\njobs: {image: {permissions: {packages: write}}}\n"
	if got := problems(other, false); len(got) != 1 || !strings.Contains(got[0], "the job image has the rights") {
		t.Errorf("another workflow that pushes: problems = %q", got)
	}
}

// With this label, GitHub connects the package to the repository, which is public, and gives
// it the access rights of the repository.
func TestTheImageDoesNotNameTheRepository(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"Dockerfile", "Makefile", ".github/workflows/ci.yml"} {
		data, err := os.ReadFile(filepath.Join("../..", file))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "org.opencontainers.image.source") {
			t.Errorf("%s connects the package to the public repository", file)
		}
	}
}
