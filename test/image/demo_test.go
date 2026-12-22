//go:build image

package image

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDemoImage builds the image of the public demo and runs it with the variables and the
// memory of fly.toml. Whether Fly.io does the same with that file, only Fly.io can say.
func TestDemoImage(t *testing.T) {
	checkout, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	name := "tapeshelf-demo-test-" + regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(checkout)), "-")
	docker(t, "build", "--platform", "linux/amd64", "--target", "demo", "--tag", name, ".")

	fly, err := os.ReadFile(filepath.Join(root, "fly.toml"))
	if err != nil {
		t.Fatal(err)
	}
	memory := regexp.MustCompile(`(?m)^\s*memory = "(\w+)"$`).FindStringSubmatch(string(fly))
	if memory == nil {
		t.Fatal("fly.toml names no memory")
	}
	args := []string{"run", "--detach", "--name", name, "--platform", "linux/amd64", "--publish", "127.0.0.1::8420",
		"--memory", memory[1], "--memory-swap", memory[1], "--cap-drop", "ALL"}
	_, variables, _ := strings.Cut(string(fly), "\n[env]\n")
	variables, _, _ = strings.Cut(variables, "\n[")
	for _, m := range regexp.MustCompile(`(?m)^\s*(\w+) = "(.*)"$`).FindAllStringSubmatch(variables, -1) {
		args = append(args, "--env", m[1]+"="+m[2])
	}
	execute("docker", "rm", "--force", name) // of a run that was killed
	t.Cleanup(func() {
		docker(t, "rm", "--force", name)
		docker(t, "image", "rm", name)
	})
	docker(t, append(args, name)...)
	address := "http://" + docker(t, "port", name, "8420")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if res, err := http.Get(address + "/healthz"); err == nil {
			res.Body.Close()
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the demo does not answer: %v\n%s", err, docker(t, "logs", name))
		}
	}

	if page := get(t, address+"/"); !strings.Contains(page, "job #57") || !strings.Contains(page, "Demo data") {
		t.Errorf("the first page is not the one of the demo:\n%s", page)
	}
	// Together they would need more memory than there is.
	form := append([]byte("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"file\"\r\n\r\n"), make([]byte, 100<<20)...)
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() {
			res, err := http.Post(address+"/demo/everyday/jobs/57/move", "multipart/form-data; boundary=x", bytes.NewReader(form))
			if err == nil { // otherwise the server has ended the connection before it got everything
				res.Body.Close()
			}
		})
	}
	all.Wait()
	get(t, address+"/demo/everyday/jobs")

	if changed := docker(t, "diff", name); changed != "" {
		t.Errorf("the demo has changed files:\n%s", changed)
	}
	if user := docker(t, "inspect", "--format", "{{.Config.User}}", name); user != "65534:65534" {
		t.Errorf("the demo runs as %q", user)
	}
	// The program is the only file, besides those that Docker puts into every container.
	for _, line := range strings.Split(docker(t, "image", "history", "--format", "{{.CreatedBy}}", name), "\n") {
		if strings.Contains(line, "COPY") && !strings.Contains(line, "/tapeshelf /tapeshelf") {
			t.Errorf("the image has more than the program: %s", line)
		}
	}
	if out, err := execute("docker", "exec", name, "/bin/sh", "-c", "true"); err == nil {
		t.Errorf("the image has a shell: %s", out)
	}

	docker(t, "stop", name)
	if state := docker(t, "inspect", "--format", "{{.State.ExitCode}} {{.State.OOMKilled}} {{.RestartCount}}", name); state != "0 false 0" {
		t.Errorf("exit code, out of memory, restarts = %s, want 0 false 0", state)
	}
}
