// Command releasenotes prints the text of a GitHub release:
//
//	go run ./tools/releasenotes <version>
//
// On top is the section of CHANGELOG.md, which a person has written, and below it the list of
// changes since the version before, which git-cliff makes from the first lines of the commits.
// It fails if the section is missing or not finished. If the version has no tag yet, the text
// is the one that a tag on the newest commit would get. It changes nothing on GitHub; the job
// github-release of .github/workflows/ci.yml does. "The text of a release" in AGENTS.md has
// the rules.
package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	// folder has cliff.toml and package.json, seen from the root of the repository.
	folder = "tools/releasenotes"
	web    = "https://github.com/tapeshelf-org/tapeshelf"
	// maxBytes is less than the 125,000 characters that GitHub allows in a release, and than
	// the 128 KiB that Linux allows in a variable of the environment, which the text goes through.
	maxBytes = 100_000
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "releasenotes:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: releasenotes <version>, such as v1.0.0-rc2")
	}
	cliff, err := install(ctx, folder)
	if err != nil {
		return err
	}
	text, err := notes(ctx, cliff, filepath.Join(folder, "cliff.toml"), ".", args[0])
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, text)
	return err
}

// install gets git-cliff in the version that package.json pins, and returns the path of the
// program. npm compares it with the checksum in the lock file, runs no script of a package,
// and needs the network only if the program is neither installed nor in its cache.
func install(ctx context.Context, dir string) (string, error) {
	arch := map[string]string{"amd64": "x64"}[runtime.GOARCH]
	program, err := filepath.Abs(filepath.Join(dir, "node_modules", "git-cliff-"+runtime.GOOS+"-"+cmp.Or(arch, runtime.GOARCH), "bin", "git-cliff"))
	if err != nil {
		return "", err
	}
	lock, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		return "", err
	}
	// The copy says which lock file the installed program belongs to.
	installed := filepath.Join(dir, "node_modules", ".installed-lock.json")
	if have, err := os.ReadFile(installed); err == nil && bytes.Equal(have, lock) {
		return program, nil
	}
	if _, err := exec.LookPath("npm"); err != nil {
		return "", errors.New("npm is not installed; it gets git-cliff, which lists the changes")
	}
	if _, err := output(ctx, dir, "npm", "ci", "--prefer-offline", "--ignore-scripts", "--no-audit", "--no-fund"); err != nil {
		return "", fmt.Errorf("npm could not install git-cliff: %w", err)
	}
	// npm leaves out a package for another system without an error.
	if _, err := os.Stat(program); err != nil {
		return "", fmt.Errorf("%s/package.json has no git-cliff for this system: %w", folder, err)
	}
	return program, os.WriteFile(installed, lock, 0o644)
}

// notes returns the text for a version of the repository in dir.
func notes(ctx context.Context, cliff, config, dir, version string) (string, error) {
	this, ok := parseVersion(version)
	if !ok {
		return "", fmt.Errorf("%q is no version such as v1.0.0 or v1.0.0-rc1", version)
	}
	var changelog, commit string
	tag, err := output(ctx, dir, "git", "tag", "--list", version)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tag) != "" {
		commit = "refs/tags/" + version
		if changelog, err = output(ctx, dir, "git", "show", commit+"^{commit}:CHANGELOG.md"); err != nil {
			return "", err
		}
	} else {
		commit = "HEAD"
		data, err := os.ReadFile(filepath.Join(dir, "CHANGELOG.md"))
		if err != nil {
			return "", err
		}
		changelog = string(data)
	}
	written, err := section(changelog, strings.TrimPrefix(version, "v"))
	if err != nil {
		return "", err
	}

	tags, err := output(ctx, dir, "git", "tag", "--merged", commit)
	if err != nil {
		return "", err
	}
	before, err := versionBefore(this, strings.Fields(tags))
	if err != nil {
		return "", err
	}
	config, err = filepath.Abs(config)
	if err != nil {
		return "", err
	}
	list, err := output(ctx, dir, cliff, "--offline", "--config", config, "refs/tags/"+before+".."+commit)
	if err != nil {
		return "", err
	}
	return join(written, strings.TrimSpace(list), before, version), nil
}

// join puts the two parts together. If the list is too long for a release, its end is missing.
func join(written, list, before, version string) string {
	compare := fmt.Sprintf("[%s...%s](%s/compare/%s...%s)", before, version, web, before, version)
	text := fmt.Sprintf("%s\n\n## All changes since %s\n\n", written, before)
	end := "\n\nAll commits, also those for tests and docs: " + compare + "\n"
	if list == "" {
		return text + "Nothing in the program." + end
	}
	if room := maxBytes - len(text) - len(end) - 100; len(list) > room {
		list = list[:max(room, 0)]
		list = list[:max(strings.LastIndex(list, "\n"), 0)] + "\n\nThe list is too long for this page, so its end is missing."
	}
	return text + list + end
}

var heading = regexp.MustCompile(`^## (\S+)(.*)$`)

// section returns what CHANGELOG.md says about a version, without the heading.
func section(changelog, version string) (string, error) {
	var lines []string
	found, inside := false, false
	for line := range strings.Lines(changelog) {
		line = strings.TrimRight(line, "\r\n")
		if m := heading.FindStringSubmatch(line); m != nil {
			if inside = m[1] == version; !inside {
				continue
			}
			if found {
				return "", fmt.Errorf("CHANGELOG.md has two sections for %s", version)
			}
			found = true
			if !regexp.MustCompile(`^ \(\d{4}-\d\d-\d\d\)$`).MatchString(m[2]) {
				return "", fmt.Errorf("the section of CHANGELOG.md for this version is not finished: its heading is %q and must have the date, such as \"## %s (2027-01-31)\"", line, version)
			}
			continue
		}
		if inside {
			lines = append(lines, line)
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	switch {
	case !found:
		return "", fmt.Errorf("CHANGELOG.md has no section \"## %s\"", version)
	case text == "":
		return "", fmt.Errorf("the section of CHANGELOG.md for %s is empty", version)
	}
	return text, nil
}

// final is the number of the candidate in a version that is none, so that it comes after all
// its candidates.
const final = int(^uint(0) >> 1)

var versionPattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-rc(\d+))?$`)

func parseVersion(tag string) (v [4]int, ok bool) {
	m := versionPattern.FindStringSubmatch(tag)
	if m == nil {
		return v, false
	}
	for i, digits := range m[1:] {
		if digits == "" {
			v[i] = final
			continue
		}
		n, err := strconv.Atoi(digits)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// versionBefore says from which tag on the changes are listed. For a release candidate it is
// the newest version before it. For a release it is the release before it, because most people
// come from there and have read no notes of a candidate; the first release has none, so it
// is the first candidate.
func versionBefore(this [4]int, tags []string) (string, error) {
	older := map[[4]int]string{}
	for _, tag := range tags {
		if v, ok := parseVersion(tag); ok && slices.Compare(v[:], this[:]) < 0 {
			older[v] = tag
		}
	}
	var candidates, releases [][4]int
	for v := range older {
		if v[3] == final {
			releases = append(releases, v)
		} else {
			candidates = append(candidates, v)
		}
	}
	order := func(a, b [4]int) int { return slices.Compare(a[:], b[:]) }
	switch {
	case len(older) == 0:
		return "", errors.New("no version is before this one. Does this copy of the repository have the whole history and the tags?")
	case this[3] != final:
		return older[slices.MaxFunc(append(candidates, releases...), order)], nil
	case len(releases) > 0:
		return older[slices.MaxFunc(releases, order)], nil
	default:
		return older[slices.MinFunc(candidates, order)], nil
	}
}

// output runs a program and returns its standard output. git-cliff reads options from the
// environment, which must not change the text.
func output(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_CLIFF_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w\n%s", filepath.Base(name), err, stderr.String())
	}
	return stdout.String(), nil
}
