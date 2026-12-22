package chromium

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(dir, "missing")
	t.Setenv("PATH", dir)

	tests := []struct {
		name, chosen string
		known        []string
		want         string
		errorHas     []string
	}{
		{"the first known one that exists", "", []string{missing, first, second}, first, nil},
		{"a name in PATH", "", []string{"missing", "second"}, second, nil},
		{"the chosen one", second, []string{first}, second, nil},
		{"none", "", []string{"missing"}, "", []string{"no Chrome or Chromium", "132", "CHROME_PATH", "missing"}},
		// Another browser in its place would hide the mistake.
		{"the chosen one is missing", missing, []string{first}, "", []string{"CHROME_PATH", missing}},
	}
	for _, tt := range tests {
		got, err := find(tt.chosen, tt.known)
		if got != tt.want || (err != nil) != (tt.errorHas != nil) {
			t.Errorf("%s: found %q, error %v; want %q", tt.name, got, err, tt.want)
		}
		for _, text := range tt.errorHas {
			if err != nil && !strings.Contains(err.Error(), text) {
				t.Errorf("%s: the error does not contain %q: %v", tt.name, text, err)
			}
		}
	}
}

func TestCheckProduct(t *testing.T) {
	for product, accepted := range map[string]bool{
		"Chrome/159.0.8154.112":         true,
		"HeadlessChrome/132.0.6834.159": true,
		"Chrome/131.0.6778.264":         false,
		"Firefox":                       false,
	} {
		if err := checkProduct(product); (err == nil) != accepted {
			t.Errorf("%s: error %v, accepted should be %t", product, err, accepted)
		}
	}
}

// TestNothingStaysBehind does what happens when the process of the tests is
// killed: the pipe to the cleaner closes while the browser still runs.
func TestNothingStaysBehind(t *testing.T) {
	b, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.stop)
	running := func() string {
		out, _ := exec.Command("pgrep", "-fl", filepath.Base(b.cleaner.profile)).Output() // an error without any
		return string(out)
	}
	if running() == "" {
		t.Fatal("pgrep does not find the browser")
	}
	// macOS only; on Linux it is in the profile.
	socket, _ := os.Readlink(filepath.Join(b.cleaner.profile, "SingletonSocket"))

	if err := b.cleaner.finish(); err != nil {
		t.Error(err)
	}
	if left := running(); left != "" {
		t.Errorf("these processes still run:\n%s", left)
	}
	if socket != "" {
		if _, err := os.Stat(filepath.Dir(socket)); err == nil {
			t.Errorf("%s is still there", filepath.Dir(socket))
		}
	}
}

// TestCleaningEndsWithItsPrograms has an rm that goes on for a moment after it has closed its output,
// as the one of Debian does on a busy machine. The cleaning is over only when that has ended too.
// The sh of macOS always waits for it, so only Linux shows a mistake here.
func TestCleaningEndsWithItsPrograms(t *testing.T) {
	dir := t.TempDir()
	profile, ended := filepath.Join(dir, "profile"), filepath.Join(dir, "ended")
	if err := os.Mkdir(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	slow := "#!/bin/sh\n/bin/rm \"$@\"\nexec >&-\nsleep 0.2\n: > '" + ended + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "rm"), []byte(slow), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c, err := startCleaner(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.finish(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(ended); err != nil {
		t.Errorf("finish has returned before rm has ended: %v", err)
	}
}
