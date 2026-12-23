package main

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// answerOf sends a request and returns the status and the body.
func answerOf(t *testing.T, method, url string, headers ...string) (int, string) {
	t.Helper()
	r, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			r.Host = headers[i+1]
		} else {
			r.Header.Set(headers[i], headers[i+1])
		}
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

// Demo mode starts in an instance with real data, which it must not touch. With
// TAPESHELF_DEV=1, as for make run, there is no simulated drive either.
func TestDemoModeTouchesNothing(t *testing.T) {
	dir := t.TempDir()
	// A catalog that cannot be opened, so that opening it would end the program.
	for _, name := range []string{store.FileName, "note.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	log := &logWatcher{addr: make(chan string, 1)}
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_DEMO=1", "TAPESHELF_DEV=1",
		"TAPESHELF_STORAGE_DIR="+dir, "TAPESHELF_STAGING_DIR="+dir, "TAPESHELF_BACKUP_DIR="+dir)
	runWithLog(t, environ, log, func(addr string) {
		base := "http://" + addr
		if code, body := answerOf(t, "GET", base+"/jobs"); code != 200 || !strings.Contains(body, "job #57 · T008") || !strings.Contains(body, "Demo data") {
			t.Errorf("GET /jobs: %d %s", code, body)
		}
		for _, action := range []string{"POST /demo/everyday/jobs/57/pause", "DELETE /demo/everyday/jobs/58", "POST /demo/migration/jobs/59/move?to=up"} {
			method, path, _ := strings.Cut(action, " ")
			if code, body := answerOf(t, method, base+path, "HX-Request", "true"); code != 409 || !strings.Contains(body, "This is demo data, so nothing happens.") {
				t.Errorf("%s: %d %s", action, code, body)
			}
		}
		if code, body := answerOf(t, "GET", base+"/api/v1/jobs"); code != 404 || !strings.Contains(body, "The API is off") {
			t.Errorf("the API: %d %s", code, body)
		}
		if code, _ := answerOf(t, "GET", base+"/healthz"); code != 200 {
			t.Errorf("/healthz: %d", code)
		}
		if code, _ := answerOf(t, "GET", base+"/demo/everyday/dev/drive"); code != 404 {
			t.Errorf("the page of the simulated drive: %d", code)
		}
	})
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if content, err := os.ReadFile(filepath.Join(dir, f.Name())); err != nil || string(content) != "precious" {
			t.Errorf("%s was changed or added: %q, %v", f.Name(), content, err)
		}
	}
	if len(files) != 2 {
		t.Errorf("there are %d files in the data directory, want 2", len(files))
	}
	if !strings.Contains(log.text.String(), "demo mode") {
		t.Errorf("the log does not say that this is demo mode: %s", &log.text)
	}
}

var (
	demoLink   = regexp.MustCompile(`(?:href|src|hx-get|hx-sse:connect)="(/demo/[^"#]+)`)
	demoButton = regexp.MustCompile(`hx-action="(/demo/[^"]+)" hx-method="(\w+)"`)
	demoForm   = regexp.MustCompile(`method="post" action="(/demo/[^"]+)"`)
)

// TestDemoModeLeavesNoTrace opens a page of every route in every scenario and presses every
// button and sends every form on them, each with a large file. Then no program was started, and
// nothing below the folders that the process knows has changed, also not in the one for
// temporary files.
//
// Not parallel: it changes the environment, and runWithLog sends a signal to this process.
func TestDemoModeLeavesNoTrace(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	for _, name := range []string{"data", "storage", "staging", "backup", "tmp", "home"} {
		if err := os.Mkdir(at(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Everything that tapeshelf starts, except the /bin/sh of a command in a collection.
	started, programs := filepath.Join(t.TempDir(), "started"), t.TempDir()
	for _, name := range []string{"ltfs", "mkltfs", "ltfsck", "umount", "fusermount", "exiftool", "vipsthumbnail", "ffmpeg", "ffprobe"} {
		if err := os.WriteFile(filepath.Join(programs, name), []byte("#!/bin/sh\necho $0 >> '"+started+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", programs)
	t.Setenv("TMPDIR", at("tmp"))
	t.Setenv("HOME", at("home"))
	before := treeOf(t, dir)

	// A file of this size goes to the disk when the server reads the whole form.
	form := []byte("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"file\"\r\n\r\n")
	form = append(append(form, make([]byte, 33<<20)...), "\r\n--x--\r\n"...)
	environ := append(environment("127.0.0.1:0", at("data")), "TAPESHELF_DEMO=1",
		"TAPESHELF_STORAGE_DIR="+at("storage"), "TAPESHELF_STAGING_DIR="+at("staging"), "TAPESHELF_BACKUP_DIR="+at("backup"))
	log := &logWatcher{addr: make(chan string, 1)}
	runWithLog(t, environ, log, func(addr string) {
		pressed := 0
		for _, s := range fixture.Scenarios {
			prefix := demo.URL(s, "")
			mux := web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: fixture.Open(s)})
			route := func(method, url string) string {
				_, pattern := mux.Handler(httptest.NewRequest(method, strings.TrimPrefix(url, prefix), nil))
				return pattern
			}
			pages := []string{prefix + routes.Overview(), prefix + routes.Setup()}
			mux.Walk(func(pattern string, _ access.Scope, _ ...any) {
				if path, isPage := strings.CutPrefix(pattern, "GET "); isPage && !strings.Contains(path, "{") {
					pages = append(pages, prefix+path)
				}
			})
			seen := map[string]bool{}
			press := func(method, url string) {
				url = html.UnescapeString(url)
				method = strings.ToUpper(method)
				pattern := route(method, url)
				if method == "GET" || seen[pattern] {
					return
				}
				seen[pattern] = true
				pressed++
				r, err := http.NewRequest(method, "http://"+addr+url, bytes.NewReader(form))
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
				// The server may end the connection before it has got everything.
				if res, err := http.DefaultClient.Do(r); err == nil {
					res.Body.Close()
				}
			}
			for len(pages) > 0 {
				page := pages[0]
				pages = pages[1:]
				pattern := route("GET", page)
				if pattern == "" || seen[pattern] {
					continue
				}
				seen[pattern] = true
				_, body := answerOf(t, "GET", "http://"+addr+page)
				for _, m := range demoLink.FindAllStringSubmatch(body, -1) {
					if link := html.UnescapeString(m[1]); strings.HasPrefix(link, prefix+"/") {
						pages = append(pages, link)
					}
				}
				for _, m := range demoButton.FindAllStringSubmatch(body, -1) {
					press(m[2], m[1])
				}
				for _, m := range demoForm.FindAllStringSubmatch(body, -1) {
					press("POST", m[1])
				}
			}
		}
		if pressed < 100 {
			t.Errorf("only %d buttons and forms were found", pressed)
		}
	})
	if programs, err := os.ReadFile(started); err == nil {
		t.Errorf("demo mode started\n%s", programs)
	}
	if after := treeOf(t, dir); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// treeOf returns a line for each file and folder below dir. The time of a folder changes also
// when a file in it is there only for a moment.
func treeOf(t *testing.T, dir string) string {
	t.Helper()
	var all strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		fmt.Fprintln(&all, path, info.Size(), info.ModTime().UnixNano())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

// TestTheConfigurationForFly starts the demo with the variables of fly.toml.
func TestTheConfigurationForFly(t *testing.T) {
	text, err := os.ReadFile("../../fly.toml")
	if err != nil {
		t.Fatal(err)
	}
	fly := string(text)
	value := func(key string) string {
		m := regexp.MustCompile(`(?m)^\s*` + key + ` = "?([^"\n]*)"?$`).FindStringSubmatch(fly)
		if m == nil {
			t.Fatalf("fly.toml has no %s", key)
		}
		return m[1]
	}
	if regexp.MustCompile(`(?m)^app\b|fly\.dev`).MatchString(fly) {
		t.Error("fly.toml names the app of somebody")
	}
	if got := value("internal_port"); got != "8420" { // the default of TAPESHELF_LISTEN
		t.Errorf("internal_port is %s", got)
	}
	dockerfile, err := os.ReadFile("../../" + value("dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if stage := " AS " + value("build-target") + "\n"; !strings.Contains(string(dockerfile), stage) {
		t.Errorf("the Dockerfile has no stage%s", stage)
	}
	_, variables, _ := strings.Cut(fly, "\n[env]\n")
	variables, _, _ = strings.Cut(variables, "\n[")
	environ, traffic := environment("127.0.0.1:0", t.TempDir()), t.TempDir()
	const trafficDir = "TAPESHELF_DEMO_TRAFFIC_DIR"
	counts := false
	for _, m := range regexp.MustCompile(`(?m)^\s*(\w+) = "(.*)"$`).FindAllStringSubmatch(variables, -1) {
		if m[1] == trafficDir {
			// Without the volume, each start would begin a new month.
			if m[2] != value("destination") {
				t.Errorf("%s is %s, and the volume is at %s", trafficDir, m[2], value("destination"))
			}
			m[2], counts = traffic, true
		}
		environ = append(environ, m[1]+"="+m[2])
	}
	if !counts {
		t.Errorf("fly.toml does not set %s, so the demo has no limit for the month", trafficDir)
	}
	const public, app = "demo.tapeshelf.org", "example.fly.dev"
	check := func(environ []string, appStatus int) {
		runUntilSIGTERM(t, environ, func(addr string) {
			for _, tt := range []struct {
				name, path string
				headers    []string
				want       int
			}{
				{"the check of Fly.io", value("path"), []string{"Host", "172.19.0.2:8420"}, 200},
				{"the public name", "/demo/everyday/", []string{"Host", public, "X-Forwarded-Proto", "https"}, 200},
				{"the name of the app", "/demo/everyday/", []string{"Host", app}, appStatus},
				{"another name", "/demo/everyday/", []string{"Host", "example.org"}, 401},
				{"a made-up user", "/demo/everyday/jobs", []string{"Host", public, "Remote-User", "mallory"}, 200},
				{"the wish to stay away", "/robots.txt", []string{"Host", "example.org"}, 200},
				{"a page for developers", "/demo/everyday/dev/ui", []string{"Host", public}, 404},
			} {
				code, body := answerOf(t, "GET", "http://"+addr+tt.path, tt.headers...)
				if code != tt.want || strings.Contains(body, "mallory") {
					t.Errorf("%s: status %d, want %d: %s", tt.name, code, tt.want, body)
				}
			}
		})
	}
	check(environ, 401)
	// The command of docs/public-demo.md replaces the variable.
	check(append(environ, "TAPESHELF_HOSTS="+public+","+app), 200)

	// The stop has written the count, and the next start goes on with it.
	saved := func() string {
		content, err := os.ReadFile(filepath.Join(traffic, "month.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	before := saved()
	if len(before) > len(`{"month":"2026-12","bytes":999999}`+"\n") { // while it runs, the file says 100 MB more
		t.Errorf("after some pages and a stop, the count is %s", before)
	}
	runUntilSIGTERM(t, environ, func(string) {})
	if after := saved(); after != before || strings.Contains(after, `"bytes":0}`) {
		t.Errorf("the count was %s and is %s after a start and a stop", before, after)
	}

	// One address may not ask without end, and the program finds the address of each visitor.
	runUntilSIGTERM(t, environ, func(addr string) {
		get := func(address string) int {
			code, _ := answerOf(t, "GET", "http://"+addr+"/demo/everyday/dev/ui", "Host", public, "Fly-Client-IP", address)
			return code
		}
		asked := 0
		for asked < 3000 && get("192.0.2.1") != 429 {
			asked++
		}
		if asked < 1000 || asked == 3000 {
			t.Errorf("one address was refused after %d requests", asked)
		}
		if code := get("192.0.2.2"); code != 404 {
			t.Errorf("another address gets %d", code)
		}
	})

	month := time.Now().UTC().Format("2006-01")
	if err := os.WriteFile(filepath.Join(traffic, "month.json"), []byte(`{"month":"`+month+`","bytes":100000000000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runUntilSIGTERM(t, environ, func(addr string) {
		if code, body := answerOf(t, "GET", "http://"+addr+"/demo/everyday/", "Host", public); code != 503 || !strings.Contains(body, "The demo is closed until") {
			t.Errorf("after 100 GB: %d %s", code, body)
		}
		if code, _ := answerOf(t, "GET", "http://"+addr+value("path")); code != 200 {
			t.Errorf("the check of Fly.io after 100 GB: %d", code)
		}
	})
}

// The gate is the same as without demo mode.
func TestDemoModeHasTheSameGate(t *testing.T) {
	environ := func(more ...string) []string {
		return append(append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_DEMO=1"), more...)
	}
	const jobs = "/demo/everyday/jobs"
	runUntilSIGTERM(t, environ(), func(addr string) {
		for _, tt := range []struct {
			name    string
			method  string
			headers []string
			want    int
		}{
			{"a private name", "GET", []string{"Host", "nas.lan:8420"}, 200},
			{"a name that another website could use", "GET", []string{"Host", "evil.example.org"}, 401},
			{"a button on another website", "POST", []string{"Sec-Fetch-Site", "cross-site"}, 401},
			{"a token", "GET", []string{"Authorization", "Bearer ts_made_up"}, 401},
		} {
			url := "http://" + addr + jobs
			if tt.method == "POST" {
				url += "/57/pause"
			}
			if code, body := answerOf(t, tt.method, url, tt.headers...); code != tt.want || tt.want != 200 && strings.Contains(body, "PS5") {
				t.Errorf("%s: %d, want %d: %s", tt.name, code, tt.want, body)
			}
		}
	})
	runUntilSIGTERM(t, environ("TAPESHELF_TRUSTED_PROXY=172.20.0.5"), func(addr string) {
		for _, path := range []string{jobs, "/api/v1/jobs"} {
			if code, body := answerOf(t, "GET", "http://"+addr+path, "Remote-User", "mallory"); code == 200 || strings.Contains(body, "PS5") || strings.Contains(body, "The API is off") {
				t.Errorf("%s without the proxy: %d %s", path, code, body)
			}
		}
	})
}

// Only the variable turns demo mode on.
func TestDemoModeNeedsTheVariable(t *testing.T) {
	runUntilSIGTERM(t, append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_DEV=1"), func(addr string) {
		for _, path := range []string{"/demo/everyday/", "/demo/everyday/jobs", "/demo/"} {
			if code, body := answerOf(t, "GET", "http://"+addr+path); code != 404 || strings.Contains(body, "PS5") {
				t.Errorf("GET %s: %d %s", path, code, body)
			}
		}
		if _, body := answerOf(t, "GET", "http://"+addr+"/jobs?demo=1", "Cookie", "demo=everyday"); strings.Contains(body, "Demo data") || strings.Contains(body, "PS5") {
			t.Errorf("the real page Jobs has sample data: %s", body)
		}
	})
}

// Not parallel: runUntilSIGTERM sends a signal to this process.
func TestDemoModeSendsNoNotification(t *testing.T) {
	var requests atomic.Int64
	phone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer phone.Close()
	environ := append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_DEMO=1", "TAPESHELF_NTFY_URL="+phone.URL+"/tapes")
	runUntilSIGTERM(t, environ, func(addr string) {
		for _, scenario := range []string{"everyday", "fresh-install", "migration"} {
			base := "http://" + addr + "/demo/" + scenario
			if code, _ := answerOf(t, "GET", base+"/settings/notifications"); code != 200 {
				t.Errorf("%s notifications: status %d", scenario, code)
			}
			if code, body := answerOf(t, "POST", base+"/settings/notifications/test?channel=ntfy", "HX-Request", "true"); code != 409 || !strings.Contains(body, "This is demo data, so nothing happens.") {
				t.Errorf("%s test notification: %d %s", scenario, code, body)
			}
		}
	})
	if got := requests.Load(); got != 0 {
		t.Errorf("demo mode sent %d requests to ntfy", got)
	}
}
