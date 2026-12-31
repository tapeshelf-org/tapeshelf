package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// repository makes one with a commit for each first line, in their order. A line "tag <name>"
// makes a tag instead.
func repository(t *testing.T, changelog string, lines ...string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(stdin string, args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_AUTHOR_NAME=A", "GIT_AUTHOR_EMAIL=a@example.org",
			"GIT_COMMITTER_NAME=A", "GIT_COMMITTER_EMAIL=a@example.org")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
	}
	run("", "init", "--quiet")
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	run("", "add", "CHANGELOG.md")
	for _, line := range lines {
		if tag, ok := strings.CutPrefix(line, "tag "); ok {
			run("", "tag", "-a", "-m", tag, tag)
			continue
		}
		run(line, "commit", "--quiet", "--allow-empty", "--cleanup=verbatim", "--file=-")
	}
	return dir
}

// gitCliff installs it for all tests, because two at once would disturb each other.
var gitCliff = sync.OnceValues(func() (string, error) { return install(context.Background(), ".") })

// program returns git-cliff. A test needs it and fails without it: npm gets it from its cache,
// or from the network the first time.
func program(t *testing.T) string {
	t.Helper()
	cliff, err := gitCliff()
	if err != nil {
		t.Fatal(err)
	}
	return cliff
}

var link = regexp.MustCompile(`\(\[([0-9a-f]{8})\]\(https://github\.com/tapeshelf-org/tapeshelf/commit/([0-9a-f]{40})\)\)`)

func TestTheTextOfARelease(t *testing.T) {
	t.Parallel()
	const changelog = `# Changelog

## 1.0.0 (2027-02-01)

The first release.

## 1.0.0-rc2 (2027-01-10)

**Upgrade**

- Do [this](https://example.org/a).

## 1.0.0-rc1 (2026-12-31)

The first candidate.
`
	dir := repository(t, changelog,
		"feat: before everything",
		"tag v1.0.0-rc1",
		"feat: a page for tapes (tapeshelf-gho.112, .113)",
		"fix: one (tapeshelf-uwk.22, gho.68, gho.98)",
		"fix(api): two (tapeshelf-63w.8, tapeshelf-63w.9)\nno empty line above this one, and (tapeshelf-gho.1)",
		"perf: faster lists of tapeshelf (tapeshelf-org/exporters)",
		"feat!: another format (tapeshelf-gho)",
		"test: no test", "ci: no ci", "chore: no chore", "docs: no docs", "refactor: no refactor", "feature: no type", "no type at all",
		"fix: $(touch planted) `touch planted` ${{ github.token }}",
		"fix: @octocat and @org/team, #12, a/b#3, GH-4, a/b/issues/5, <b>x</b> <!-- [a](https://example.org) ![b](c) www.example.org &amp; *_~|\\",
		"fix: 1. a list", "fix: # a heading", "fix: \u202eturned\x1b[31m",
		"tag v1.0.0-rc2",
		"fix: the last fault",
		"tag v1.0.0",
	)
	cliff := program(t)
	text := func(version string) string {
		t.Helper()
		got, err := notes(t.Context(), cliff, "cliff.toml", dir, version)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(got, -1) {
			if !strings.HasPrefix(m[2], m[1]) {
				t.Errorf("the link %q leads to another commit", m[0])
			}
		}
		return link.ReplaceAllString(got, "(LINK)")
	}

	const want = `**Upgrade**

- Do [this](https://example.org/a).

## All changes since v1.0.0-rc1

### New

- **Breaking:** Another format (LINK)
- A page for tapes (LINK)

### Corrected

- turned\[31m (LINK)
- \#&#8203; a heading (LINK)
- &#8203;1. a list (LINK)
- @&#8203;octocat and @&#8203;org/team, \#&#8203;12, a/b\#&#8203;3, GH-&#8203;4, a/b/issues/&#8203;5, \<b\>x\</b\> \<\!-- \[a\](https://&#8203;example.org) \!\[b\](c) www&#8203;.example.org \&amp; \*\_\~\|\\ (LINK)
- <span>$</span>(touch planted) \` + "`touch planted\\`" + ` <span>$</span>{{ github.token }} (LINK)
- api: two (LINK)
- One (LINK)

### Faster

- Faster lists of tapeshelf (tapeshelf-org/exporters) (LINK)

All commits, also those for tests and docs: [v1.0.0-rc1...v1.0.0-rc2](https://github.com/tapeshelf-org/tapeshelf/compare/v1.0.0-rc1...v1.0.0-rc2)
`
	if got := text("v1.0.0-rc2"); got != want {
		t.Errorf("the text of the candidate is\n%s\nwant\n%s", got, want)
	}
	// The release has the changes since the first candidate, in one list.
	got := text("v1.0.0")
	if !strings.HasPrefix(got, "The first release.\n\n## All changes since v1.0.0-rc1\n") ||
		strings.Count(got, "### Corrected") != 1 || !strings.Contains(got, "- The last fault (LINK)") || !strings.Contains(got, "- One (LINK)") {
		t.Errorf("the text of the release is\n%s", got)
	}
}

// Before its tag, a version gets the text for the newest commit and the CHANGELOG.md that is
// there now.
func TestTheTextBeforeTheTag(t *testing.T) {
	t.Parallel()
	dir := repository(t, "## 1.0.1 (to come)\n\nText.\n", "feat: a", "tag v1.0.0", "docs: b")
	cliff := program(t)
	if _, err := notes(t.Context(), cliff, "cliff.toml", dir, "v1.0.1"); err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Errorf("an unfinished section: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("## 1.0.1 (2027-03-01)\n\nText.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := notes(t.Context(), cliff, "cliff.toml", dir, "v1.0.1")
	if want := "Text.\n\n## All changes since v1.0.0\n\nNothing in the program.\n\nAll commits"; err != nil || !strings.HasPrefix(got, want) {
		t.Errorf("notes = %q, %v, want %q at the start", got, err, want)
	}
	if _, err := notes(t.Context(), cliff, "cliff.toml", dir, "1.0.1"); err == nil || !strings.Contains(err.Error(), "is no version") {
		t.Errorf("a version without its v: %v", err)
	}
}

func TestTheSectionMustBeFinished(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ changelog, text, problem string }{
		{"## 1.0.0 (2027-01-31)\n\nA\n\n### B\n\nC\n\n## 0.9.0 (2026-01-01)\n\nD\n", "A\n\n### B\n\nC", ""},
		{"## 1.0.0 (2027-01-31)\r\n\r\nA\r\n", "A", ""},
		{"## 1.0.0 (to come)\n\nA\n", "", "not finished"},
		{"## 1.0.0\n\nA\n", "", "not finished"},
		{"## 1.0.0-rc1 (2027-01-31)\n\nA\n", "", "no section"},
		{"## 1.0.0 (2027-01-31)\n\n## 0.9.0 (2026-01-01)\n\nD\n", "", "is empty"},
		{"## 1.0.0 (2027-01-31)\n\nA\n\n## 1.0.0 (2027-01-31)\n\nB\n", "", "two sections"},
	} {
		text, err := section(tt.changelog, "1.0.0")
		if text != tt.text || (err == nil) != (tt.problem == "") || err != nil && !strings.Contains(err.Error(), tt.problem) {
			t.Errorf("section(%q) = %q, %v, want %q, %q", tt.changelog, text, err, tt.text, tt.problem)
		}
	}
}

func TestWhichVersionIsBefore(t *testing.T) {
	t.Parallel()
	all := []string{"v1.0.0-rc1", "v1.0.0-rc2", "v1.0.0-rc10", "v1.0.0", "v1.0.1", "v1.1.0-rc1", "v1.1.0", "v1.0", "other"}
	for _, tt := range []struct {
		version, want string
		tags          []string
	}{
		{"v1.0.0-rc2", "v1.0.0-rc1", all},
		{"v1.0.0-rc11", "v1.0.0-rc10", all},
		{"v1.0.0", "v1.0.0-rc1", all},
		{"v1.0.1", "v1.0.0", all},
		{"v1.1.0-rc1", "v1.0.1", all},
		{"v1.1.0-rc2", "v1.1.0-rc1", all},
		{"v1.1.0", "v1.0.1", all},
		{"v1.0.0-rc1", "", all},
		{"v1.0.0", "", nil},
	} {
		this, _ := parseVersion(tt.version)
		if got, err := versionBefore(this, tt.tags); got != tt.want || (err == nil) != (tt.want != "") {
			t.Errorf("before %s of %q is %q, %v, want %q", tt.version, tt.tags, got, err, tt.want)
		}
	}
}

func TestALongListIsCut(t *testing.T) {
	t.Parallel()
	const line = "- A change of the program\n"
	got := join("Text.", strings.TrimSpace(strings.Repeat(line, 10_000)), "v1.0.0", "v1.1.0")
	if len(got) > maxBytes || len(got) < maxBytes-200 || !strings.Contains(got, line+"\nThe list is too long") || !strings.HasSuffix(got, "/compare/v1.0.0...v1.1.0)\n") {
		t.Errorf("%d bytes, with the end %q", len(got), got[len(got)-300:])
	}
}
