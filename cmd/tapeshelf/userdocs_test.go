package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/summary/summarytest"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/test/userdocs"
)

func userPage(t *testing.T, name string) (path, text string) {
	t.Helper()
	path = filepath.Join("../../docs/user", name)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, string(content)
}

// The requests of docs/user/scripts.md go to the program itself, with a token that has the
// scope that the page tells the reader to choose.
func TestTheExamplesForScripts(t *testing.T) {
	path, _ := userPage(t, "scripts.md")
	blocks, err := userdocs.Commands(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 5 {
		t.Fatalf("the page has %d blocks of commands, want 5: the token, the scan, the job, the events and the token for a drive", len(blocks))
	}
	const nas, token = "NAS=http://nas:8420\n", "TOKEN=ts_...\n"
	variables, me, ok := strings.Cut(blocks[0], token)
	if !ok || variables != nas {
		t.Fatalf("the first block does not begin with %s%s", nas, token)
	}

	dir := t.TempDir()
	data, storage := filepath.Join(dir, "data"), filepath.Join(dir, "storage")
	for _, folder := range []string{data, filepath.Join(storage, "films")} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(storage, "films", "Faust (1926).mkv"), bytes.Repeat([]byte("film "), 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	environ := append(environment("127.0.0.1:0", data), "TAPESHELF_DEV=1", "TAPESHELF_STORAGE_DIR="+storage)
	runUntilSIGTERM(t, environ, func(addr string) {
		address := "http://" + addr
		send := func(path, body string, into any) {
			t.Helper()
			res, err := http.Post(address+"/api/v1"+path, "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			answer, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode >= 300 {
				t.Fatalf("POST %s = %d %s, %v", path, res.StatusCode, answer, err)
			}
			if err := json.Unmarshal(answer, into); err != nil {
				t.Fatal(err)
			}
		}
		var ignored any
		var created struct{ Secret string }
		send("/tokens", `{"name":"nas-cron","scopes":["queue"]}`, &created)
		send("/collections", `{"name":"Films","kind":"archive","folders":[{"path":"`+filepath.Join(storage, "films")+`"}]}`, &ignored)
		send("/setup/complete", `{"start_first_tape":false}`, &ignored)
		send("/scan", `{}`, &ignored)
		waitForAnswer(t, address+"/api/v1/scan", `"state":"(done|idle)"`)

		secret := created.Secret
		start := func(block string) *exec.Cmd {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			t.Cleanup(cancel)
			command := exec.CommandContext(ctx, "sh", "-e")
			// The shell becomes curl, so that stopping it stops curl.
			command.Stdin = strings.NewReader("NAS=" + address + "\nTOKEN=" + secret + "\n" + block)
			command.Env = append(command.Environ(), "no_proxy=*")
			return command
		}
		// Each request answers with one line.
		answers := func(block string) []map[string]any {
			t.Helper()
			out, err := start(strings.ReplaceAll(block, "curl ", "curl -sS -w '\\n' ")).Output()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			var all []map[string]any
			for line := range strings.Lines(string(out)) {
				var one map[string]any
				if strings.TrimSpace(line) == "" {
					continue
				}
				if err := json.Unmarshal([]byte(line), &one); err != nil {
					t.Fatalf("%v: %s", err, line)
				}
				all = append(all, one)
			}
			return all
		}

		if got := answers(me); len(got) != 1 || got[0]["user"] != "nas-cron" || got[0]["via"] != "token" {
			t.Errorf("the first example answers %v", got)
		}
		if got := answers(blocks[1]); len(got) != 1 || got[0]["state"] != "walking" {
			t.Errorf("the example of a scan answers %v", got)
		}
		waitForAnswer(t, address+"/api/v1/scan", `"state":"(done|idle)"`)
		got := answers(blocks[2])
		// The drive is free, so the job can begin before the answer is made.
		if len(got) != 2 || got[0]["error"] != nil || got[0]["id"] != nil || got[1]["kind"] != "write" || got[1]["added_by"] != "nas-cron" || !slices.Contains([]any{"queued", "running", "waiting"}, got[1]["state"]) {
			t.Fatalf("the example of a job answers %v", got)
		}
		// The key makes the second request harmless.
		_, second, _ := strings.Cut(strings.TrimSpace(blocks[2]), "\n")
		if again := answers(second + "\n"); len(again) != 1 || again[0]["id"] != got[1]["id"] {
			t.Errorf("the same request again answers %v, want job %v", again, got[1]["id"])
		}

		events := start("exec " + blocks[3])
		out, err := events.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := events.Start(); err != nil {
			t.Fatal(err)
		}
		first, err := bufio.NewReader(out).ReadString('\n')
		if err != nil || first != "event: stale\n" {
			t.Errorf("the example of the events begins with %q, %v", first, err)
		}
		events.Process.Kill()
		events.Wait()

		// The page says that the last one needs a token that can do everything.
		if got := answers(blocks[4]); len(got) != 1 || !strings.Contains(fmt.Sprint(got[0]["error"]), "forbidden_scope") {
			t.Errorf("a token for a drive, made with one that can only queue jobs: %v", got)
		}
		send("/tokens", `{"name":"installer","scopes":["admin"]}`, &created)
		secret = created.Secret
		got = answers(blocks[4])
		if len(got) != 1 || !strings.HasPrefix(fmt.Sprint(got[0]["secret"]), "ts_") || fmt.Sprint(got[0]["scopes"]) != "[drive]" {
			t.Errorf("the example of a token for a drive answers %v", got)
		}
	})
}

// The table of docs/user/summaries.md goes to the sample exporter, and the check that the page
// tells the reader to run finds nothing wrong with it.
func TestTheTableForTheSampleExporter(t *testing.T) {
	t.Parallel()
	path, text := userPage(t, "summaries.md")
	_, table, _ := strings.Cut(text, "```csv\n")
	table, _, ok := strings.Cut(table, "```")
	if !ok {
		t.Fatal("the page has no table")
	}
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "entries.csv"), []byte(table), 0o644); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewGray(image.Rect(0, 0, 40, 60)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "faust.jpg"), picture.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	_, example, _ := strings.Cut(text, "```yaml\n")
	example, _, _ = strings.Cut(example, "```")
	var file struct {
		Services map[string]struct {
			Build       string
			ReadOnly    bool     `yaml:"read_only"`
			CapDrop     []string `yaml:"cap_drop"`
			Ports       []string
			Volumes     []string
			Environment map[string]string
		}
	}
	if err := yaml.Unmarshal([]byte(example), &file); err != nil {
		t.Fatal(err)
	}
	s := file.Services["films"]
	if s.Build != "./exporters/kit" || !s.ReadOnly || !slices.Equal(s.CapDrop, []string{"ALL"}) || len(s.Ports) > 0 ||
		!slices.Contains(s.Volumes, "./exporters/sample:/exporter:ro") || !slices.Contains(s.Volumes, "./films:"+s.Environment["FOLDER"]+":ro") {
		t.Errorf("the service is %+v", s)
	}
	for _, needed := range []string{"kit/Dockerfile", "sample/exporter.py"} {
		if _, err := os.Stat(summarytest.Exporters(t, strings.Split(needed, "/")...)); err != nil {
			t.Error(err)
		}
	}

	blocks, err := userdocs.Commands(path)
	if err != nil {
		t.Fatal(err)
	}
	_, line, ok := strings.Cut(strings.Join(blocks, ""), "docker compose exec tapeshelf tapeshelf exporter check ")
	line, _, _ = strings.Cut(line, "\n")
	args := strings.Fields(line)
	if !ok || len(args) == 0 || args[len(args)-1] != "http://films:8080" {
		t.Fatalf("the page checks the exporter with %q", line)
	}
	sample := summarytest.Python(t, summarytest.Exporters(t, "sample", "exporter.py"), "FOLDER="+folder)
	args[len(args)-1] = sample.Address
	out, err := check(args...)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, out, "exporter   sample 1, contracts [1]\n", "fields     director (filter), genre (filter)\n",
		"entries    3, and 0 left out; 0 are not in the folder films\n", "pictures   1 with ", "No problems.\n")
}

// docs/user/settings.md has a section for each page of the settings, and docs/user/drives.md is about the page
// Drives and those behind it. Both have the names that the pages have on the screen.
func TestTheDocsHaveEachPageOfTheSettingsAndOfDrives(t *testing.T) {
	t.Parallel()
	const settings, drives = "settings.md", "drives.md"
	sections := map[string]struct{ file, heading string }{
		"/drives":                 {drives, "# Drives"},
		"/drives/buffer":          {drives, "## A buffer for slow folders"},
		"/settings/notifications": {settings, "## Notifications"},
		"/settings/access":        {settings, "## Access & API"},
		"/settings/catalog":       {settings, "## Catalog & previews"},
	}
	moved := []string{"/settings/drives", "/settings/buffer"} // they lead to the new addresses
	texts := map[string]string{}
	for _, file := range []string{settings, drives} {
		_, texts[file] = userPage(t, file)
	}
	seen := map[string]bool{}
	web.Routes(slog.New(slog.DiscardHandler), nil, nil, &simulator.Simulator{}).Walk(func(pattern string, _ access.Scope, _ ...any) {
		page, ok := strings.CutPrefix(pattern, "GET ")
		// One with a part in braces is a dialog or a file.
		if !ok || page != "/drives" && !strings.HasPrefix(page, "/drives/") && !strings.HasPrefix(page, "/settings/") || strings.Contains(page, "{") || slices.Contains(moved, page) {
			return
		}
		seen[page] = true
		if s := sections[page]; s.file == "" {
			t.Errorf("the docs for users say nothing about the page %s: write a section, and add it to this test", page)
		} else if !strings.Contains("\n"+texts[s.file], "\n"+s.heading+"\n") {
			t.Errorf("docs/user/%s has no heading %q for the page %s", s.file, s.heading, page)
		}
	})
	for page := range sections {
		if !seen[page] {
			t.Errorf("the application has no page %s", page)
		}
	}
}
