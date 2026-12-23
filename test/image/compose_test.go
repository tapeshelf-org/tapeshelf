//go:build image

package image

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// TestComposeFiles lets Docker read compose.yml, also with everything that is only a
// comment there, and with each example of the user interface in it. internal/web/copy
// compares the examples with the documents.
func TestComposeFiles(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(root, "compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	config := func(t *testing.T, files ...string) (environment map[string]string) {
		t.Helper()
		args := []string{"compose"}
		for _, text := range files {
			path := filepath.Join(t.TempDir(), "compose.yml")
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			args = append(args, "--file", path)
		}
		var project struct {
			Services map[string]struct{ Environment map[string]string }
		}
		out := docker(t, append(args, "config", "--format", "json")...)
		if err := json.Unmarshal([]byte(out), &project); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return project.Services["tapeshelf"].Environment
	}

	whole := string(content)
	config(t, whole)
	everything := regexp.MustCompile(`(?m)^( +)# (TAPESHELF_[A-Z0-9_]+: |secrets: )`).ReplaceAllString(whole, "$1$2")
	head, secrets, found := strings.Cut(everything, "\n# secrets:\n")
	if !found {
		t.Fatal("compose.yml has no secrets at its end")
	}
	everything = head + "\nsecrets:\n" + regexp.MustCompile(`(?m)^# `).ReplaceAllString(secrets, "")
	if env := config(t, everything); len(env) < 20 || env["TAPESHELF_DRIVE_DEVICE"] != "auto" {
		t.Errorf("with all variables, the environment is %v", env)
	}

	config(t, copy.SetupCompose)
	// Compose adds the lists of both files up, and Compose 2 refuses a rule that is there twice.
	without := regexp.MustCompile(`(?m)^ +device_cgroup_rules:\n( +- "c .*\n)+`).ReplaceAllString(whole, "")
	if without == whole {
		t.Fatal("compose.yml has no device_cgroup_rules")
	}
	for variable, part := range map[string]string{
		"TAPESHELF_DRIVE_DEVICE":  copy.DrivesCompose,
		"TAPESHELF_TRUSTED_PROXY": copy.SettingsAccessCompose,
		"TAPESHELF_NTFY_URL":      copy.SettingsNotifyCompose,
	} {
		if env := config(t, without, "services:\n  tapeshelf:\n"+part); env[variable] == "" {
			t.Errorf("with the example, there is no %s", variable)
		}
	}
}
