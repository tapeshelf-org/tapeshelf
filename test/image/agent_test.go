//go:build image

package image

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// storedToken is what the user pastes in step 1 of docs/install.md, "A drive in another computer".
const storedToken = "ts_made_up_for_the_test"

// TestDriveAgent starts the image with the settings of compose.agent.yml, and with a token that was
// stored with the commands of docs/install.md. No tapeshelf answers it.
func TestDriveAgent(t *testing.T) {
	i := install(t)
	image := docker(t, "inspect", "--format", "{{.Image}}", i.container())
	folder := i.compose[2] + "-agent" // after the name of the project
	remove := func() {
		_, _ = execute("docker", "rm", "--force", folder)
		_, _ = execute("docker", "volume", "rm", folder)
	}
	remove() // what a run that was killed has left
	docker(t, "volume", "create", folder)
	t.Cleanup(remove)

	// host runs a command in the folder with compose.agent.yml, as a user of that computer. The folder
	// is a volume, because Docker Desktop gives the files of a Mac to whoever asks.
	host := func(uid, command string) {
		t.Helper()
		cmd := exec.Command("docker", "run", "--rm", "--interactive", "--platform", "linux/amd64", "--user", uid, "--volume", folder+":/home/me",
			"--workdir", "/home/me", "--entrypoint", "sh", image, "-euc", command)
		cmd.Stdin = strings.NewReader(storedToken + "\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
	}
	const user, root = "1000:1000", "0:0"
	// Docker takes the owner of an empty volume from the image each time, so there is a file in it.
	host(root, "touch compose.agent.yml && chown "+user+" . compose.agent.yml")

	content, err := os.ReadFile(filepath.Join("..", "..", "docs", "install.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(content), "\n### 1. Make a token\n")
	commands := regexp.MustCompile("(?s)\n```bash\n(.*?)\n```\n").FindStringSubmatch(section)
	if commands == nil || !strings.Contains(commands[1], "secrets/drive_token") {
		t.Fatalf("docs/install.md does not say how to store the token: %q", commands)
	}
	for command := range strings.Lines(commands[1]) {
		if asRoot, found := strings.CutPrefix(command, "sudo "); found {
			host(root, asRoot)
		} else {
			host(user, command)
		}
	}
	// Nobody else but root can read it.
	host(user, "! cat secrets/drive_token 2> /dev/null")

	file := agentComposeFile(t, image, folder)
	// logs starts the agent and returns its log when it has the text want.
	logs := func(want string) string {
		t.Helper()
		compose := []string{"compose", "--project-name", folder, "--file", file}
		defer docker(t, append(compose, "down", "--timeout", "5", "--volumes")...)
		docker(t, append(compose, "up", "--detach")...)
		var out string
		for range 120 {
			if out = docker(t, append(compose, "logs", "--no-color")...); strings.Contains(out, want) {
				return out
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("the agent never says %q:\n%s", want, out)
		return out
	}
	// The next line comes only with a token.
	if out := logs("msg=versions"); strings.Contains(out, "TAPESHELF_AGENT_TOKEN_FILE") || strings.Contains(out, storedToken) {
		t.Errorf("the agent with the token of the documents:\n%s", out)
	}
	// Stored without sudo, it is of no use, and the agent says who has to own the file.
	host(root, "chown "+user+" secrets/drive_token")
	if out := logs("names a file that cannot be read"); !strings.Contains(out, "The file has to belong to root") {
		t.Errorf("the agent with a token of another user:\n%s", out)
	}
}

// agentComposeFile returns a copy of compose.agent.yml for this machine. The capabilities, the devices and
// the user stay. The volume folder is in place of the folder with the file, and has the secret.
func agentComposeFile(t *testing.T, image, folder string) string {
	t.Helper()
	var project map[string]any
	config := docker(t, "compose", "--file", "compose.agent.yml", "config", "--format", "json")
	if err := json.Unmarshal([]byte(config), &project); err != nil {
		t.Fatalf("docker compose config: %v\n%s", err, config)
	}
	delete(project, "name")
	delete(project, "secrets")
	service := project["services"].(map[string]any)["tapeshelf-drive-agent"].(map[string]any)
	delete(service, "secrets")
	service["image"], service["platform"], service["pull_policy"] = image, "linux/amd64", "never"
	service["volumes"] = []any{
		map[string]any{"type": "bind", "source": "/dev", "target": "/dev"},
		map[string]any{"type": "volume", "target": "/spool"},
		map[string]any{"type": "volume", "source": "folder", "target": "/run/agent", "read_only": true},
	}
	project["volumes"] = map[string]any{"folder": map[string]any{"name": folder, "external": true}}
	environment := service["environment"].(map[string]any)
	environment["TAPESHELF_AGENT_SERVER"] = "http://127.0.0.1:9"
	environment["TAPESHELF_AGENT_TOKEN_FILE"] = "/run/agent/secrets/drive_token"

	content, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "compose.json")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
