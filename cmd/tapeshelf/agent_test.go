package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// tapeshelf and tapeshelf drive-agent with the same program, as two containers would run them. One
// SIGTERM ends both.
func TestTheDriveAgent(t *testing.T) {
	dir := t.TempDir()
	health := filepath.Join(dir, "health")
	agentHealthFile = health
	defer func() { agentHealthFile = filepath.Join(os.TempDir(), "tapeshelf-drive-agent") }()

	server := append(environment("127.0.0.1:0", filepath.Join(dir, "data")), "TAPESHELF_DEV=1")
	if err := os.Mkdir(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	agentLog := &logWatcher{addr: make(chan string, 1)}
	stopped := make(chan error, 1)
	runUntilSIGTERM(t, server, func(addr string) {
		secret := tokenFromTheForm(t, addr)
		file := filepath.Join(dir, "token")
		if err := os.WriteFile(file, []byte(secret+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		environ := []string{"TAPESHELF_AGENT_SERVER=http://" + addr, "TAPESHELF_AGENT_TOKEN_FILE=" + file,
			"TAPESHELF_AGENT_SPOOL_DIR=" + filepath.Join(dir, "spool"), "TAPESHELF_AGENT_SPOOL_GB=1", "TAPESHELF_DEV=1"}
		go func() { stopped <- command([]string{"drive-agent"}, environ, io.Discard, agentLog) }()

		// The simulated drive of the agent is a second one, next to that of tapeshelf.
		waitForAnswer(t, "http://"+addr+"/api/v1/drives", `"id":"`+agentSerial+`"`)
		waitFor(t, "the agent says that it is connected", func() bool { return healthcheck(environ) == nil })
		if state, err := os.ReadFile(health); err != nil || string(state) != "connected\n" {
			t.Errorf("the health is %q, %v", state, err)
		}
	})
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("drive-agent = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not stop after SIGTERM")
	}
	for _, line := range []string{"not encrypted", "connected to tapeshelf", "stopped"} {
		if !strings.Contains(agentLog.text.String(), line) {
			t.Errorf("the log of the agent has no %q:\n%s", line, agentLog.text.String())
		}
	}
	if _, err := os.Stat(health); err == nil {
		t.Error("the health is still there after the end")
	}
}

// tokenFromTheForm makes the token as somebody does it in Settings › Access & API: it takes the
// choice from the page, and the secret from the answer.
func tokenFromTheForm(t *testing.T, addr string) string {
	t.Helper()
	body := func(res *http.Response, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		content, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("%s = %d %s, %v", res.Request.URL.Path, res.StatusCode, content, err)
		}
		return string(content)
	}
	_, choice, ok := strings.Cut(body(http.Get("http://"+addr+"/settings/access")), copy.SettingsTokenNew)
	if name, _ := copy.SettingsTokenScope(string(access.Drive)); !ok || !strings.Contains(choice, name) || !strings.Contains(choice, `name="scopes" value="drive"`) {
		t.Fatalf("the form does not offer %q:\n%s", name, choice)
	}
	made := body(http.PostForm("http://"+addr+"/tokens", url.Values{"name": {"Workshop drive"}, "scopes": {"drive"}}))
	secret := regexp.MustCompile(`ts_[A-Z0-9]{26}`).FindString(made)
	if secret == "" {
		t.Fatalf("the answer has no secret:\n%s", made)
	}
	return secret
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !f(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestTheHealthOfTheAgent(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "health")
	now := time.Now()
	if err := agentHealthyAt(file, now); err == nil || !strings.Contains(err.Error(), "does not run") {
		t.Errorf("without the file: %v", err)
	}
	for state, healthy := range map[string]bool{"connected": true, "connecting: no route to host": true, "refused: 401": false} {
		if err := os.WriteFile(file, []byte(state+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := agentHealthyAt(file, now); (err == nil) != healthy {
			t.Errorf("%s: %v", state, err)
		}
	}
	if err := os.WriteFile(file, []byte("connected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agentHealthyAt(file, now.Add(agentStale+time.Minute)); err == nil || !strings.Contains(err.Error(), "has not said anything") {
		t.Errorf("an old file: %v", err)
	}
}

func TestTheAgentNeedsItsVariables(t *testing.T) {
	t.Parallel()
	err := command([]string{"drive-agent"}, []string{"TAPESHELF_AGENT_SPOOL_GB=0"}, io.Discard, io.Discard)
	for _, name := range []string{"TAPESHELF_AGENT_SERVER", "TAPESHELF_AGENT_TOKEN_FILE", "TAPESHELF_AGENT_SPOOL_GB"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("drive-agent = %v, want a word about %s", err, name)
		}
	}
	// And tapeshelf does not start with the address, which belongs to the other computer.
	err = command(nil, append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_AGENT_SERVER=https://nas.example.org"), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "only for the command drive-agent") {
		t.Errorf("tapeshelf = %v", err)
	}
}
