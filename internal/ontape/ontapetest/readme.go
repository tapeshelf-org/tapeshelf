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
	"strconv"
	"strings"
	"testing"
	"time"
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
	steps, _, _ = strings.Cut(steps, afterPowerCut)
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

// afterPowerCut is the heading of the last part. Its commands read the tape drive itself.
const afterPowerCut = "\nIF LTFS REFUSES A TAPE AFTER A POWER CUT\n"

// ByHand returns the commands with which the README reads a tape that LTFS refuses, in their blocks.
func ByHand(t testing.TB, text string) (blocks []string) {
	t.Helper()
	_, part, found := strings.Cut(text, afterPowerCut)
	if !found {
		t.Fatalf("the README does not say what to do with a tape that LTFS refuses:\n%s", text)
	}
	inside := false
	for line := range strings.SplitSeq(part, "\n") {
		command, ok := strings.CutPrefix(line, "    ")
		if ok && !inside {
			blocks = append(blocks, "")
		}
		if inside = ok; ok {
			blocks[len(blocks)-1] += command + "\n"
		}
	}
	return blocks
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
	return Steps(output.String()), problems.String()
}

// Steps divides what the commands have printed into the output of each step.
func Steps(output string) map[string]string {
	steps := map[string]string{}
	for part := range strings.SplitSeq(output, "=== ") {
		if step, printed, _ := strings.Cut(part, "\n"); step != "" {
			steps[step] = printed
		}
	}
	return steps
}

var getting = regexp.MustCompile(`(?m)^get (\S+)$`)

// SnapshotCommands is Commands for a tape that has snapshots. number is the one to get back, or 0 for the
// newest, with which the README begins. insert returns the commands that bring another tape to mount. They
// stand before each "get" for another tape, and before what comes after the snapshot, which is
// about the first tape itself. asks has the other tapes in the order of the README.
func SnapshotCommands(t testing.TB, text, tape, mount, out string, number int, insert func(tape string) string) (script string, asks []string) {
	t.Helper()
	script = Commands(t, text, mount, out)
	// The reader puts the number of the snapshot into the first line.
	first := regexp.MustCompile(`(?m)^N=\d+$`)
	if len(first.FindAllString(script, -1)) != 1 {
		t.Fatalf("there is no line with the number of the snapshot in\n%s", text)
	}
	if number != 0 {
		script = first.ReplaceAllString(script, fmt.Sprint("N=", number))
	}
	script = getting.ReplaceAllStringFunc(script, func(line string) string {
		wanted := strings.TrimPrefix(line, "get ")
		if wanted == tape {
			return line
		}
		asks = append(asks, wanted)
		return insert(wanted) + line
	})
	return strings.Replace(script, "\nlast=\n", "\n"+insert(tape)+"last=\n", 1), asks
}

// Snapshot gets one snapshot of a tape back with the steps 1 to 4 of its README. tapes are the folders of
// all tapes by their numbers. Only one of them is in the drive at a time, and only those are ever inserted
// for which the README asks. It returns the files, which tapes were in the drive, and everything that the commands of
// step 4 have said, which should be nothing. It also checks the dates of the files.
func Snapshot(t testing.TB, tapes map[string]string, tape string, number int) (files map[string]string, inserted []string, said string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(tapes[tape], "_tapeshelf", "README.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mount, out := filepath.Join(dir, "mount"), filepath.Join(dir, "out")
	insert := func(wanted string) string {
		if tapes[wanted] == "" {
			t.Errorf("the README of %s asks for the tape %q, which does not exist", tape, wanted)
		}
		return "ln -sfn " + quote(tapes[wanted]) + " " + quote(mount) + "\n"
	}
	steps, _, _ := strings.Cut(string(text), "\n5. CHECK")
	script, asks := SnapshotCommands(t, steps, tape, mount, out, number, insert)
	printed, complaints := Run(t, insert(tape)+script)
	dates(t, tapes, tape, out, fmt.Sprint("snapshot", number))
	return ReadTree(t, filepath.Join(out, fmt.Sprint("snapshot", number))), append([]string{tape}, asks...), printed["4"] + complaints
}

var escaped = regexp.MustCompile(`\\\\|\\0[0-7]{3}`)

func unescape(name string) string {
	return escaped.ReplaceAllStringFunc(name, func(code string) string {
		if code == `\\` {
			return `\`
		}
		n, _ := strconv.ParseUint(code[1:], 8, 8)
		return string([]byte{byte(n)})
	})
}

// dates compares the dates of the files of a snapshot with the list. A file that was copied as it is has the
// date that it has on the tape.
func dates(t testing.TB, tapes map[string]string, tape, out, folder string) {
	t.Helper()
	list, err := os.ReadFile(filepath.Join(out, "snapshot.csv"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(list)) {
		names := strings.Split(line, `"`)
		numbers, file, path := strings.Split(names[0], ","), names[1], names[3]
		if numbers[13] == "1" {
			file, path = unescape(file), unescape(path)
		}
		want, err := time.Parse(time.RFC3339Nano, numbers[8])
		if numbers[0] == "file" {
			var on os.FileInfo
			if on, err = os.Stat(filepath.Join(tapes[tape], file)); err == nil {
				want = on.ModTime()
			}
		}
		if err != nil {
			t.Error(err)
			continue
		}
		if got, err := os.Stat(filepath.Join(out, folder, path)); err != nil {
			t.Error(err)
		} else if !got.ModTime().Equal(want) {
			t.Errorf("%q of %s has the date %s, want %s", path, folder, got.ModTime().UTC(), want)
		}
	}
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
