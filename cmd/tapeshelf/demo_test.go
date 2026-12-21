package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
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
