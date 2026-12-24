// Package ontapetest follows the README of a tape literally, as somebody does who has only the tapes and
// standard tools.
package ontapetest

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Searched is the part of a title that the commands look for.
const Searched = "it's ZAż"

func quote(name string) string { return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'" }

// Commands returns the commands of a README as a script. Before the output of each step is
// a line with its number.
func Commands(t testing.TB, text, tape, out string) string {
	t.Helper()
	_, steps, found := strings.Cut(text, "\n1. PREPARE\n")
	if !found {
		t.Fatalf("there are no steps in\n%s", text)
	}
	var script strings.Builder
	for line := range strings.SplitSeq(steps, "\n") {
		if step := regexp.MustCompile(`^[2-7]\. `).FindString(line); step != "" {
			script.WriteString("echo '=== " + step[:1] + "'\n")
		} else if line == "WHAT IS ON THIS TAPE" {
			script.WriteString("echo '=== W'\n")
		}
		command, ok := strings.CutPrefix(line, "    ")
		switch {
		case !ok || command == "sh": // it is run by one
		case strings.HasPrefix(command, "TAPE="):
			script.WriteString("TAPE=" + quote(tape) + "\n")
		case strings.HasPrefix(command, "TITLE="):
			script.WriteString("TITLE=" + quote(Searched) + "\n")
		case strings.HasPrefix(command, "OUT="):
			script.WriteString("OUT=" + quote(out) + "\n")
		default:
			script.WriteString(command + "\n")
		}
	}
	return script.String()
}

// Run gives a script to a plain shell. It returns the output of each step and the error messages.
func Run(t testing.TB, script string) (steps map[string]string, complaints string) {
	t.Helper()
	for _, tool := range []string{"sh", "zstd", "tar", "dd", "awk", "sqlite3", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("this test follows the README of a tape, which needs %s: install it", tool)
		}
	}
	cmd := exec.CommandContext(t.Context(), "sh")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "LC_ALL=en_US.UTF-8")
	var output, problems bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &problems
	if err := cmd.Run(); err != nil && !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("%v", err) // 1 is from a grep that finds nothing
	}
	t.Logf("the commands\n%s\nprint\n%s\n%s", script, &output, &problems)
	steps = map[string]string{}
	for part := range strings.SplitSeq(output.String(), "=== ") {
		if part != "" {
			steps[part[:1]] = part[2:]
		}
	}
	return steps, problems.String()
}

var getting = regexp.MustCompile(`(?m)^get (\S+)$`)

// Snapshot gets one snapshot of a tape back with the steps 1 to 4 of its README. tapes are the folders of
// all tapes by their numbers. Only one of them is in the drive at a time, and only those are ever inserted
// for which the README asks. It returns the files, which tapes were in the drive, and everything that the commands of
// step 4 have said, which should be nothing.
func Snapshot(t testing.TB, tapes map[string]string, tape string, number int) (files map[string]string, inserted []string, said string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(tapes[tape], "_tapeshelf", "README.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mount, out := filepath.Join(dir, "mount"), filepath.Join(dir, "out")
	insert := func(tape string) string { return "ln -sfn " + quote(tapes[tape]) + " " + quote(mount) + "\n" }
	steps, _, _ := strings.Cut(string(text), "\n5. CHECK")
	script := Commands(t, steps, mount, out)
	// The reader puts the number of the snapshot into the first line.
	first := regexp.MustCompile(`(?m)^N=\d+$`)
	if len(first.FindAllString(script, -1)) != 1 {
		t.Fatalf("there is no line with the number of the snapshot in\n%s", text)
	}
	script = first.ReplaceAllString(script, fmt.Sprint("N=", number))
	inserted = []string{tape}
	script = insert(tape) + getting.ReplaceAllStringFunc(script, func(line string) string {
		wanted := strings.TrimPrefix(line, "get ")
		if tapes[wanted] == "" {
			t.Errorf("the README of %s asks for the tape %q, which does not exist", tape, wanted)
		}
		if wanted == tape {
			return line
		}
		inserted = append(inserted, wanted)
		return insert(wanted) + line
	})
	// What comes after the snapshot is about the tape itself.
	script = strings.Replace(script, "\nlast=\n", "\n"+insert(tape)+"last=\n", 1)
	printed, complaints := Run(t, script)
	return ReadTree(t, filepath.Join(out, fmt.Sprint("snapshot", number))), inserted, printed["4"] + complaints
}

// ReadTree returns the content of all files below a folder by their paths.
func ReadTree(t testing.TB, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(filepath.Join(dir, path))
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
