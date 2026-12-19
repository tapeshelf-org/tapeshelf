package ltfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		name, output, want string // want is "" for an error
	}{
		{"release in the image", "LTFS version 2.4.9.0 (Prelim).\nLTFS Format Specification version 2.4.0.\n", "2.4.9.0"},
		{"without a suffix", "LTFS version 2.4.9.1.\nLTFS Format Specification version 2.4.0.\n", "2.4.9.1"},
		{"three numbers", "LTFS version 2.4.5.\n", "2.4.5"},
		{"message number and a warning before it", "LTFS9015W Setting the locale to 'en_US.UTF-8'.\nLTFS14058I LTFS version 2.4.8.4 (Prelim).\n", "2.4.8.4"},
		{"only the format version", "LTFS Format Specification version 2.4.0.\n", ""},
		{"another program", "ltfs: unknown option\n", ""},
		{"nothing", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseVersion([]byte(tt.output))
			if got != tt.want || (err == nil) != (tt.want != "") {
				t.Errorf("parseVersion = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// installScript makes a shell script the only ltfs program on PATH.
func installScript(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ltfs"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestVersion(t *testing.T) {
	// The real program writes to standard error.
	installScript(t, `[ "$*" = --version ] && echo "LTFS version 2.4.9.0 (Prelim)." >&2`)
	if got, err := Version(t.Context()); got != "2.4.9.0" || err != nil {
		t.Errorf("Version = %q, %v; want 2.4.9.0", got, err)
	}
}

func TestVersionWithoutLTFS(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got, err := Version(t.Context()); got != "" || !errors.Is(err, ErrNotInstalled) {
		t.Errorf("Version = %q, %v; want ErrNotInstalled", got, err)
	}
}

func TestVersionOfABrokenInstallation(t *testing.T) {
	installScript(t, "echo 'libltfs.so.0: cannot open shared object file' >&2; exit 127")
	_, err := Version(t.Context())
	if err == nil || errors.Is(err, ErrNotInstalled) || !strings.Contains(err.Error(), "cannot open shared object file") {
		t.Errorf("Version error = %v, want the output of the program", err)
	}
}

func TestVersionGivesUpOnAProgramThatHangs(t *testing.T) {
	installScript(t, "exec /bin/sleep 60")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Version(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Version error = %v, want a deadline error", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("Version took %s", took)
	}
}
