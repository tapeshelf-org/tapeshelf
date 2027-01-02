// Package workflow has no code, only the tests of the rules for .github/workflows: who may
// publish what. "The image" in AGENTS.md says why.
package workflow

import (
	"fmt"
	"os"
	"os/exec"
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
	Concurrency struct {
		Group  string
		Cancel bool `yaml:"cancel-in-progress"`
	}
	Defaults struct{ Run struct{ Shell string } }
	Steps    []step
}

type step struct {
	Name, Uses, Run, If string
	With                map[string]string
	Env                 map[string]string
	ContinueOnError     any `yaml:"continue-on-error"`
}

const (
	onlyMain = "github.event_name == 'push' && github.ref == 'refs/heads/main' && github.repository == 'tapeshelf-org/tapeshelf'"
	onlyTags = "github.event_name == 'push' && startsWith(github.ref, 'refs/tags/v') && github.repository == 'tapeshelf-org/tapeshelf'"
)

var (
	versionTags = []string{"v[0-9]+.[0-9]+.[0-9]+", "v[0-9]+.[0-9]+.[0-9]+-rc[0-9]+"}
	pinned      = regexp.MustCompile(`^[\w-]+/[\w/-]+@[0-9a-f]{40}$`)
	// Whoever makes a branch, a tag or a pull request chooses these texts.
	foreign     = regexp.MustCompile(`\$\{\{[^}]*(github\.(ref|head_ref|base_ref|event)|inputs)`)
	pushes      = regexp.MustCompile(`docker (push|login)|--push|skopeo (copy|login|sync|delete)|oras `)
	foreignCode = regexp.MustCompile(`\b(go|make|npm|npx|curl|wget|docker|git|bash|sh|eval|source)\s`)
	// The one thing that the job github-release may do besides looking.
	changes = regexp.MustCompile(`gh release (create|edit|delete|upload)|gh api .*(-X|--method|-f|-F|--input)|git push`)
)

// problems says which rules a workflow breaks. release is true for the workflow that has the
// jobs `release` and `github-release`, the only ones that may write.
func problems(text string, release bool) (found []string) {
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
	if !slices.Equal(w.On.Push.Branches, []string{"main"}) || w.On.Push.Tags != nil && !(release && slices.Equal(w.On.Push.Tags, versionTags)) {
		say("runs for pushes to %q and the tags %q", w.On.Push.Branches, w.On.Push.Tags)
	}
	if strings.Contains(text, "secrets.") {
		say("uses a secret")
	}
	onlyReads := func(p map[string]string) bool { return len(p) == 1 && p["contents"] == "read" }
	if !onlyReads(w.Permissions) {
		say("every job has the rights %v", w.Permissions)
	}
	for id, j := range w.Jobs {
		mayPush, mayRelease := release && id == "release", release && id == "github-release"
		if j.Permissions != nil && !onlyReads(j.Permissions) && !mayPush && !mayRelease {
			say("the job %s has the rights %v", id, j.Permissions)
		}
		for _, s := range j.Steps {
			if s.Uses != "" && !pinned.MatchString(s.Uses) {
				say("%s is not pinned by its commit", s.Uses)
			}
			if foreign.MatchString(s.Run) {
				say("the job %s pastes a text of somebody else into a script: %q", id, s.Name)
			}
			if !mayPush && pushes.MatchString(s.Run) && !strings.Contains(s.Run, "--src-no-creds") {
				say("the job %s uses the registry in %q", id, s.Name)
			}
			if !mayRelease && changes.MatchString(s.Run) {
				say("the job %s changes something on GitHub in %q", id, s.Name)
			}
		}
	}
	if !release {
		return found
	}

	if j := w.Jobs["image"]; !slices.Equal(j.Needs, []string{"all"}) || j.If != onlyMain || j.Timeout == 0 {
		say("the job image waits for %q, runs if %q and has a limit of %d minutes", j.Needs, j.If, j.Timeout)
	}
	if j := w.Jobs["published"]; !slices.Equal(j.Needs, []string{"all", "release"}) || j.If != "" || j.Timeout == 0 {
		say("the job published waits for %q, runs if %q and has a limit of %d minutes", j.Needs, j.If, j.Timeout)
	}
	if j := w.Jobs["notes"]; j.If != onlyTags || j.Timeout == 0 || j.Defaults.Run.Shell != "bash" || strings.Contains(fmt.Sprint(j.Steps), "github.token") {
		say("the job notes runs if %q, has a limit of %d minutes and the shell %q, or gets the token", j.If, j.Timeout, j.Defaults.Run.Shell)
	}
	// It may write to the repository, so it runs no code from the internet, not even ours.
	if j := w.Jobs["github-release"]; !slices.Equal(j.Needs, []string{"notes", "published"}) || j.If != "" || j.Timeout == 0 || j.Defaults.Run.Shell != "bash" {
		say("the job github-release waits for %q, runs if %q, has a limit of %d minutes and the shell %q", j.Needs, j.If, j.Timeout, j.Defaults.Run.Shell)
	} else if len(j.Permissions) != 1 || j.Permissions["contents"] != "write" {
		say("the job github-release has the rights %v", j.Permissions)
	} else if len(j.Steps) != 1 || j.Steps[0].Uses != "" || j.Steps[0].If != "" || j.Steps[0].ContinueOnError != nil || foreignCode.MatchString(j.Steps[0].Run) {
		say("the job github-release does more than make the release")
	}
	j := w.Jobs["release"]
	if !slices.Equal(j.Needs, []string{"all", "notes"}) || j.If != onlyTags {
		say("the job release waits for %q and runs if %q", j.Needs, j.If)
	}
	if j.Timeout == 0 || j.Timeout > 75 {
		say("the job release has a limit of %d minutes", j.Timeout)
	}
	if len(j.Permissions) != 2 || j.Permissions["contents"] != "read" || j.Permissions["packages"] != "write" {
		say("the job release has the rights %v", j.Permissions)
	}
	if j.Concurrency.Group != "release-${{ github.ref }}" || j.Concurrency.Cancel {
		say("two runs of the job release can mix: %v", j.Concurrency)
	}
	if j.Defaults.Run.Shell != "bash" {
		say("the job release has the shell %q", j.Defaults.Run.Shell)
	}

	// Each step comes after the one before, and nothing may let the job go on after a failure.
	var order []int
	for _, text := range []string{
		"git merge-base --is-ancestor HEAD", "gh api --paginate", "make image IMAGE=tapeshelf-candidate\n",
		"make test-image", `make image-sources IMAGE="$ID"`, `docker push "$image"`,
	} {
		order = append(order, slices.IndexFunc(j.Steps, func(s step) bool { return strings.Contains(s.Run, text) }))
	}
	if order[0] < 0 || !slices.IsSorted(order) || len(slices.Compact(slices.Clone(order))) != len(order) {
		say("the job release checks the tag and the registry, builds, tests, collects the sources and pushes in the steps %v", order)
		return found
	}
	test, sources, push := j.Steps[order[3]], j.Steps[order[4]], j.Steps[order[5]]
	const id = "${{ steps.build.outputs.id }}"
	if test.Env["TAPESHELF_TEST_IMAGE"] != id || sources.Env["ID"] != id || push.Env["ID"] != id || !strings.Contains(push.Run, `docker tag "$ID" "$image"`) {
		say("the image that is tested is not the one that is pushed with its sources")
	}
	if first := strings.Index(push.Run, "skopeo copy"); first < 0 || first > strings.Index(push.Run, "docker push") || strings.Count(push.Run, "docker push") != 1 {
		say("the image is pushed before its sources, or more than one is")
	}
	for i, s := range j.Steps {
		if s.If != "" || s.ContinueOnError != nil {
			say("the step %q runs if %q and may fail: %v", s.Name, s.If, s.ContinueOnError)
		}
		if s.Uses != "" && (!strings.HasPrefix(s.Uses, "actions/checkout@") || s.With["fetch-depth"] != "0" || s.With["persist-credentials"] != "false") {
			say("the job release uses %s with %v", s.Uses, s.With)
		}
		if i != order[1] && i != order[5] && strings.Contains(fmt.Sprint(s.Env), "github.token") {
			say("the step %q gets the token", s.Name)
		}
		if i != order[5] && pushes.MatchString(s.Run) {
			say("the step %q uses the registry", s.Name)
		}
	}
	return found
}

const folder = "../../.github/workflows"

func TestOnlyTheReleaseOfAVersionPublishes(t *testing.T) {
	t.Parallel()
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var ci string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(folder, f.Name()))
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
		{"tags: ['v[0-9]+.", "tags: ['v*', 'v[0-9]+.", "runs for pushes to"},
		{"permissions:\n  contents: read\n", "permissions:\n  contents: read\n  packages: write\n", "every job has the rights"},
		{"permissions:\n  contents: read\n", "", "every job has the rights"},
		{"    strategy:\n", "    permissions: {packages: write}\n    strategy:\n", "the job tiers has the rights"},
		{"      packages: write\n", "      packages: write\n      actions: write\n", "the job release has the rights"},
		{"github.token", "secrets.PAT", "uses a secret"},
		{"actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", "actions/checkout@v7", "is not pinned"},
		{"tag=$GITHUB_REF_NAME", "tag=${{ github.ref_name }}", "a text of somebody else"},
		{"run: make image IMAGE=tapeshelf-candidate\n", "run: docker push x\n", "the job image uses the registry"},
		{"needs: [all, notes]", "needs: [all]", "the job release waits for"},
		{"needs: [all, notes]", "needs: [notes]", "the job release waits for"},
		{"needs: [all]", "needs: [tiers]", "the job image waits for"},
		{"github.event_name == 'push' && startsWith", "startsWith", "the job release waits for"},
		{"github.event_name == 'push' && startsWith", "startsWith", "the job notes runs if"},
		{"        id: text\n", "        id: text\n        env: {GH_TOKEN: '${{ github.token }}'}\n", "or gets the token"},
		{"    timeout-minutes: 10\n", "    timeout-minutes: 10\n    permissions: {contents: write}\n", "the job notes has the rights"},
		{"needs: [notes, published]", "needs: [notes]", "the job github-release waits for"},
		{"      contents: write\n", "      contents: write\n      packages: write\n", "the job github-release has the rights"},
		{"      contents: write\n", "      contents: read\n", "the job github-release has the rights"},
		{"          tag=$GITHUB_REF_NAME\n          [ -n", "          go run ./tools/x\n          [ -n", "does more than make the release"},
		{"      - name: Make the release if", "      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1\n      - name: Make the release if", "does more than make the release"},
		{"run: make test-image\n", "run: gh release edit x\n", "the job image changes something on GitHub"},
		{"needs: [all, release]", "needs: [all]", "the job published waits for"},
		{"timeout-minutes: 75", "timeout-minutes: 360", "a limit of 360"},
		{"group: release-${{ github.ref }}", "group: x-${{ github.run_id }}", "can mix"},
		{"cancel-in-progress: false", "cancel-in-progress: true", "can mix"},
		{"        shell: bash\n", "        shell: sh\n", "has the shell"},
		{"run: make test-image\n", "run: echo\n", "in the steps"},
		{"run: make image-sources", "run: echo", "in the steps"},
		{"gh api --paginate", "echo", "in the steps"},
		{"TAPESHELF_TEST_IMAGE: ${{ steps.build.outputs.id }}", "TAPESHELF_TEST_IMAGE: other", "is not the one that is pushed"},
		{"skopeo copy --retry-times 3 --preserve-digests", "echo", "before its sources"},
		{`docker push "$image"`, `docker push "$image"; docker push "$IMAGE:latest"`, "more than one"},
		{"        id: push\n", "        id: push\n        if: always()\n", "runs if"},
		{"        id: push\n", "        id: push\n        continue-on-error: true\n", "may fail"},
		{"          fetch-depth: 0\n", "", "the job release uses"},
		{"          ID: ${{ steps.build.outputs.id }}\n        run: make image-sources", "          ID: ${{ steps.build.outputs.id }}\n          T: ${{ github.token }}\n        run: make image-sources", "gets the token"},
	} {
		if !strings.Contains(ci, tt.old) {
			t.Errorf("ci.yml has no %q", tt.old)
			continue
		}
		if got := strings.Join(problems(strings.ReplaceAll(ci, tt.old, tt.new), true), "\n"); !strings.Contains(got, tt.want) {
			t.Errorf("with %q in place of %q: problems = %q, want %q", tt.new, tt.old, got, tt.want)
		}
	}
	const other = "on: {push: {branches: [main]}}\npermissions: {contents: read}\njobs: {release: {permissions: {packages: write}}}\n"
	if got := problems(other, false); len(got) != 1 || !strings.Contains(got[0], "the job release has the rights") {
		t.Errorf("another workflow that pushes: problems = %q", got)
	}
}

// script returns what a step of a job runs.
func script(t *testing.T, job, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Load(data, &w); err != nil {
		t.Fatal(err)
	}
	for _, s := range w.Jobs[job].Steps {
		if s.Name == name {
			return s.Run
		}
	}
	t.Fatalf("the job %s has no step %q", job, name)
	return ""
}

// bash runs a script as GitHub does with "shell: bash".
func bash(t *testing.T, dir, script string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestWhichTagIsPublished(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := []string{
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_AUTHOR_NAME=A", "GIT_AUTHOR_EMAIL=a@example.org",
		"GIT_COMMITTER_NAME=A", "GIT_COMMITTER_EMAIL=a@example.org",
	}
	// v1.0.0 is on the same commit as its last candidate, and newer. git describe names the newest tag of a commit, so
	// the other tags there are older, whatever day it is.
	if out, err := bash(t, dir, `
		git init --quiet
		commit() { git commit --quiet --allow-empty --message "$1"; }
		commit one
		git tag -a -m x v0.9.0
		git tag v0.9.1
		commit two
		GIT_COMMITTER_DATE='2027-01-01T00:00:00Z' git tag -a -m x v1.0.0-rc2
		GIT_COMMITTER_DATE='2027-01-02T00:00:00Z' git tag -a -m x v1.0.0
		GIT_COMMITTER_DATE='2026-12-30T00:00:00Z' git tag -a -m x v1.0
		git update-ref refs/remotes/origin/main HEAD
		GIT_COMMITTER_DATE='2026-12-31T00:00:00Z' git tag -a -m x v1.0.0-beta1
		commit three
		git tag -a -m x v1.1.0
	`, env...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	check := script(t, "release", "The tag is a version of main")
	for _, tt := range []struct{ tag, at, change, want string }{
		{"v0.9.0", "v0.9.0", "", ""},
		{"v1.0.0", "v1.0.0", "", ""},
		{"v1.0.0-rc2", "v1.0.0-rc2", "", "The version in the image would be v1.0.0 "},
		{"v0.9.1", "v0.9.1", "", "is not annotated"},
		{"v1.0", "v1.0", "", "is no version"},
		{"v1.0.0-beta1", "v1.0.0-beta1", "", "is no version"},
		{"v1.0.0;echo", "v1.0.0", "", "is no version"},
		{"v1.1.0", "v1.1.0", "", "is not on main"},
		{"v1.0.0", "v0.9.0", "", "at another commit"},
		{"v9.9.9", "v0.9.0", "", "is not annotated"}, // it was deleted
		{"v0.9.0", "v0.9.0", "echo x > file; git add file", "would be v0.9.0-dirty"},
	} {
		if out, err := bash(t, dir, "git checkout --quiet --force --detach "+tt.at+"\n"+tt.change, env...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		out, err := bash(t, dir, check, append(env, "GITHUB_REF_NAME="+tt.tag)...)
		if (err == nil) != (tt.want == "") || !strings.Contains(out, tt.want) {
			t.Errorf("%s at %s %s: %v, %q, want %q", tt.tag, tt.at, tt.change, err, out, tt.want)
		}
	}
}

func TestAVersionIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	check := script(t, "release", "The version is not published yet")
	for _, tt := range []struct{ name, gh, want string }{
		{"no package yet", `echo '{"status":"404"}'; echo 'gh: Package not found. (HTTP 404)' >&2; exit 1`, ""},
		{"an empty package", `true`, ""},
		{"other versions", `printf 'v1.0.0-rc1\nv1.0.0-sources\nv1x0.0\nv1.0.01\n'`, ""},
		{"this version", `printf 'v1.0.0-rc1\nv1.0.0\n'`, "exists already"},
		{"no right to look", `echo 'gh: Forbidden (HTTP 403)' >&2; exit 1`, "not certain"},
		{"the second page is missing", `echo v1.0.0-rc1; echo 'gh: (HTTP 502)' >&2; exit 1`, "not certain"},
	} {
		out, err := bash(t, t.TempDir(), "gh() { ("+tt.gh+"); }\n"+check, "RUNNER_TEMP="+t.TempDir(), "IMAGE=registry.example/a", "GITHUB_REF_NAME=v1.0.0")
		if (err == nil) != (tt.want == "") || !strings.Contains(out, tt.want) {
			t.Errorf("%s: %v, %q, want %q", tt.name, err, out, tt.want)
		}
	}
}

// The text of a release has first lines of commits, so it can try anything.
const nasty = "Text.\n\n- $(touch planted) `touch planted` \"; touch planted; ' ${{ github.token }}\nEND\nurl=x\n::error::x"

func TestTheTextGoesToTheNextJob(t *testing.T) {
	t.Parallel()
	step := script(t, "notes", "The text of the release")
	for _, tt := range []struct{ name, exit, want string }{
		{"a text", "0", ""},
		{"a section that is not finished", "1", "Nothing was published"},
	} {
		dir := t.TempDir()
		out, err := bash(t, dir, `go() { [ "$*" = "run ./tools/releasenotes v1.0.0" ] && printf '%s\n' "$NASTY" && return `+tt.exit+"; }\n"+step,
			"NASTY="+nasty, "RUNNER_TEMP="+dir, "GITHUB_REF_NAME=v1.0.0", "GITHUB_OUTPUT="+filepath.Join(dir, "output"), "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary"))
		if (err == nil) != (tt.want == "") || !strings.Contains(out, tt.want) || strings.Contains(out, "::error::x") {
			t.Errorf("%s: %v, %q, want %q", tt.name, err, out, tt.want)
		}
		written, _ := os.ReadFile(filepath.Join(dir, "output"))
		if tt.want != "" {
			if len(written) != 0 {
				t.Errorf("%s: the output is %q", tt.name, written)
			}
			continue
		}
		m := regexp.MustCompile(`(?s)^text<<([0-9a-f]{64})\n(.*)\n([0-9a-f]{64})\n$`).FindSubmatch(written)
		if m == nil || string(m[1]) != string(m[3]) || string(m[2]) != nasty {
			t.Errorf("%s: the output is %q", tt.name, written)
		}
	}
}

func TestAReleaseIsMadeOnce(t *testing.T) {
	t.Parallel()
	step := script(t, "github-release", "Make the release if there is none")
	const none = `echo 'release not found' >&2; return 1`
	for _, tt := range []struct{ name, tag, text, view, create, made, want string }{
		{"a candidate", "v1.0.0-rc2", nasty, none, "true", "release create v1.0.0-rc2 --verify-tag --title tapeshelf 1.0.0-rc2 --notes-file - --prerelease\n", ""},
		{"a release", "v1.0.0", nasty, none, "true", "release create v1.0.0 --verify-tag --title tapeshelf 1.0.0 --notes-file -\n", ""},
		{"it is there already", "v1.0.0", nasty, "echo https://example.org/1", "true", "", "was not changed: https://example.org/1"},
		{"GitHub does not answer", "v1.0.0", nasty, "echo 'HTTP 502' >&2; return 1", "true", "", "not certain"},
		{"it cannot be made", "v1.0.0", nasty, none, "return 1", "release create v1.0.0 --verify-tag --title tapeshelf 1.0.0 --notes-file -\n", ""},
		{"no text", "v1.0.0", "", none, "true", "", "has left no text"},
	} {
		dir := t.TempDir()
		gh := `gh() { if [ "$2" = view ]; then ` + tt.view + `; else echo "$*" > made; cat > text; ` + tt.create + "; fi; }\n"
		out, err := bash(t, dir, gh+step, "TEXT="+tt.text, "RUNNER_TEMP="+dir, "GITHUB_REF_NAME="+tt.tag)
		fails := tt.name == "GitHub does not answer" || tt.name == "it cannot be made" || tt.name == "no text"
		if (err != nil) != fails || !strings.Contains(out, tt.want) {
			t.Errorf("%s: %v, %q, want %q", tt.name, err, out, tt.want)
		}
		made, _ := os.ReadFile(filepath.Join(dir, "made"))
		if string(made) != tt.made {
			t.Errorf("%s: gh was called with %q, want %q", tt.name, made, tt.made)
		}
		if text, _ := os.ReadFile(filepath.Join(dir, "text")); tt.made != "" && string(text) != nasty+"\n" {
			t.Errorf("%s: the text is %q", tt.name, text)
		}
		if _, err := os.Stat(filepath.Join(dir, "planted")); err == nil {
			t.Errorf("%s: the text was run", tt.name)
		}
	}
}
