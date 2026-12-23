package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// environment returns the variables for a server on addr with its data in dir. There
// is no storage folder, so that a test never reads the one of this computer. It is next to
// dir, because one inside would be refused.
func environment(addr, dir string) []string {
	return []string{"TAPESHELF_LISTEN=" + addr, "TAPESHELF_DATA_DIR=" + dir, "TAPESHELF_STORAGE_DIR=" + filepath.Join(filepath.Dir(dir), "none")}
}

// logWatcher sends the address from the "listening" log line to addr, and keeps
// the log.
type logWatcher struct {
	addr chan string
	text strings.Builder
}

var listeningLine = regexp.MustCompile(`msg=listening addr=(\S+)`)

func (w *logWatcher) Write(line []byte) (int, error) {
	w.text.Write(line)
	if m := listeningLine.FindSubmatch(line); m != nil {
		w.addr <- string(m[1])
	}
	return len(line), nil
}

// runUntilSIGTERM starts the application, calls use with its address and stops
// it with a signal.
func runUntilSIGTERM(t *testing.T, environ []string, use func(addr string)) {
	t.Helper()
	log := &logWatcher{addr: make(chan string, 1)}
	runWithLog(t, environ, log, use)
}

// runWithLog is runUntilSIGTERM for a test that reads the log. The catalog has its tables already if the
// data directory was empty: see storetest.Prepare.
func runWithLog(t *testing.T, environ []string, log *logWatcher, use func(addr string)) {
	t.Helper()
	if cfg, err := config.Load(environ); err != nil {
		t.Fatal(err)
	} else if !cfg.Demo.Value { // demo mode must not touch the directory, and has no catalog
		storetest.Prepare(t, cfg.DataDir.Value)
	}
	runWithin(t, 10*time.Second, environ, log, use)
}

// runWithin starts the application with the data directory as it is. limit is for the start.
func runWithin(t *testing.T, limit time.Duration, environ []string, log *logWatcher, use func(addr string)) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- run(environ, log) }()

	select {
	case addr := <-log.addr:
		use(addr)
	case err := <-result:
		t.Fatalf("run returned early: %v", err)
	case <-time.After(limit):
		t.Fatalf("the server did not start within %v", limit)
	}

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop after SIGTERM")
	}
}

func TestRunServesUntilSIGTERM(t *testing.T) {
	dir := t.TempDir()
	catalog := filepath.Join(dir, store.FileName)
	// The first run creates the catalog, and the second one opens it. This is the only test in which the
	// program makes all tables itself. Under the race detector that is more than 3 seconds of computing,
	// and several times as much while other programs want the processors too.
	for range 2 {
		log := &logWatcher{addr: make(chan string, 1)}
		runWithin(t, time.Minute, environment("127.0.0.1:0", dir), log, func(addr string) {
			res, err := http.Get("http://" + addr + "/healthz")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
				t.Errorf("GET /healthz = %d %q, want 200 {\"ok\":true}", res.StatusCode, body)
			}
			if _, err := os.Stat(catalog + "-wal"); err != nil {
				t.Errorf("the catalog is not open while the server runs: %v", err)
			}
		})
		if _, err := os.Stat(catalog); err != nil {
			t.Errorf("no catalog after the run: %v", err)
		}
		// SQLite removes the log only when the last connection is closed.
		if _, err := os.Stat(catalog + "-wal"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the catalog was not closed: stat of its log = %v, want not found", err)
		}
	}
}

// TestRunStopsWithOpenStreams fails when the server waits for a stream until its
// time is up, because run then returns an error.
func TestRunStopsWithOpenStreams(t *testing.T) {
	var stream *http.Response
	runUntilSIGTERM(t, environment("127.0.0.1:0", t.TempDir()), func(addr string) {
		var err error
		if stream, err = http.Get("http://" + addr + "/events?show=shell-job-badge"); err != nil {
			t.Fatal(err)
		}
	})
	defer stream.Body.Close()
	if body, err := io.ReadAll(stream.Body); err != nil || string(body) != "event: stale\ndata: {}\n\n" {
		t.Errorf("the stream had %q, %v, want a proper end", body, err)
	}
}

// TestRunStopsWithASpareConnection has a connection without a request, as browsers open them in
// advance. It is no reason for an error, or for a line in the log.
func TestRunStopsWithASpareConnection(t *testing.T) {
	log := &logWatcher{addr: make(chan string, 1)}
	runWithLog(t, environment("127.0.0.1:0", t.TempDir()), log, func(addr string) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		status(t, "http://"+addr+"/healthz") // now the server has the first connection too
	})
	text := log.text.String()
	if strings.Contains(text, "cut off") || strings.Contains(text, "level=ERROR") || !strings.HasSuffix(text, "msg=stopped\n") {
		t.Errorf("the log of a normal stop has a problem:\n%s", text)
	}
}

func status(t *testing.T, url string) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	discard(t, res)
	return res.StatusCode
}

// discard reads the rest of an answer. Without that, the next request can open a second
// connection because the first is still busy, and then use the first after all. The server
// waits for a connection without a request as long as for a running one, so it would not
// stop in time.
func discard(t *testing.T, res *http.Response) {
	t.Helper()
	defer res.Body.Close()
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		t.Error(err)
	}
}

// The first run leaves the simulated drive in the directory and in the catalog.
// The second one must not take notice of either.
func TestToolsForDevelopersNeedTheVariable(t *testing.T) {
	dir := t.TempDir()
	simulated := filepath.Join(dir, "dev-drive", "drives", simulator.Serial+".json")
	development := append(environment("127.0.0.1:0", dir), "TAPESHELF_DEV=1")
	runUntilSIGTERM(t, development, func(addr string) {
		for _, path := range []string{"/dev/ui", "/dev/drive"} {
			if got := status(t, "http://"+addr+path); got != http.StatusOK {
				t.Errorf("GET %s with TAPESHELF_DEV=1: status = %d, want 200", path, got)
			}
		}
		// The page has the state of the drive once the registry has found it.
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			res, err := http.Get("http://" + addr + "/dev/drive")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), ">Idle<") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the simulated drive did not become idle:\n%s", body)
			}
		}
	})
	before, err := os.Stat(simulated)
	if err != nil {
		t.Fatalf("the simulated drive is not in the data directory: %v", err)
	}

	runUntilSIGTERM(t, environment("127.0.0.1:0", dir), func(addr string) {
		for _, path := range []string{"/dev/ui", "/dev/drive"} {
			if got := status(t, "http://"+addr+path); got != http.StatusNotFound {
				t.Errorf("GET %s in production: status = %d, want 404", path, got)
			}
		}
	})
	if after, err := os.Stat(simulated); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("production has opened the simulated drive: %v", err)
	}
	st, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	registry, err := drives.Open(t.Context(), slog.New(slog.DiscardHandler), st, events.New(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if list := registry.List(); len(list) != 0 {
		t.Errorf("production has the drives %+v, want none", list)
	}
}

// The server measures the mounts by itself when it starts, and then scans them for the
// first time.
func TestRunChecksTheStorageFolder(t *testing.T) {
	dir, storage := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(storage, "small"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_STORAGE_DIR="+storage, "TAPESHELF_SCAN_AT=04:30")
	runUntilSIGTERM(t, environ, func(addr string) {
		waitForAnswer(t, "http://"+addr+"/api/v1/storage/mounts", `"too_little_data"`)
		waitForAnswer(t, "http://"+addr+"/api/v1/scan", `"result":"complete".*"found":{"files":1,"bytes":4}.*"next_at":"20`)
	})
}

// waitForAnswer asks again and again until the answer matches a pattern.
func waitForAnswer(t *testing.T, url, pattern string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		res, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(pattern).Match(body) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s answers %d %s, want %s", url, res.StatusCode, body, pattern)
		}
	}
}

func TestRunReportsAProblemWithTheSimulatedDrive(t *testing.T) {
	dir := t.TempDir()
	occupied := filepath.Join(dir, "file")
	if err := os.WriteFile(occupied, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_DEV_DRIVE_DIR="+occupied)
	if err := run(append(environ, "TAPESHELF_DEV=1"), io.Discard); err == nil || !strings.Contains(err.Error(), "TAPESHELF_DEV_DRIVE_DIR") {
		t.Errorf("run = %v, want an error that names TAPESHELF_DEV_DRIVE_DIR", err)
	}
	// In production nothing looks at it.
	runUntilSIGTERM(t, environ, func(string) {})
}

// TestRunWithoutTheDrive has a drive that is not connected, which must not keep the rest
// from working.
func TestRunWithoutTheDrive(t *testing.T) {
	dir := t.TempDir()
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_DRIVE_DEVICE="+filepath.Join(dir, "sg1"))
	runUntilSIGTERM(t, environ, func(addr string) {
		waitForAnswer(t, "http://"+addr+"/api/v1/drives", `^\[\]`)
	})
	// Next to the simulated drive it is ignored.
	runUntilSIGTERM(t, append(environ, "TAPESHELF_DEV=1"), func(addr string) {
		waitForAnswer(t, "http://"+addr+"/api/v1/drives", `"id":"SIMULATOR"`)
	})
}

// Without the variable no drive ever appears, so the log names it, but only then.
func TestRunNamesTheVariableOfTheDrive(t *testing.T) {
	for variable, want := range map[string]bool{"": true, "TAPESHELF_DRIVE_DEVICE=/dev/sg1": false, "TAPESHELF_DEV=1": false} {
		log := &logWatcher{addr: make(chan string, 1)}
		environ := environment("127.0.0.1:0", t.TempDir())
		if variable != "" {
			environ = append(environ, variable)
		}
		runWithLog(t, environ, log, func(string) {})
		if got := strings.Contains(log.text.String(), "variable=TAPESHELF_DRIVE_DEVICE"); got != want {
			t.Errorf("with %q, the log names the variable: %t, want %t: %s", variable, got, want, &log.text)
		}
	}
}

func TestRunReportsAllConfigurationProblems(t *testing.T) {
	environ := append(environment("not-an-address", t.TempDir()), "TAPESHELF_TAPE_DIGITS=many", "TAPESHELF_TYPO=1")
	err := run(environ, io.Discard)
	if err == nil {
		t.Fatal("run = nil, want an error")
	}
	for _, name := range []string{"TAPESHELF_LISTEN", "TAPESHELF_TAPE_DIGITS", "TAPESHELF_TYPO"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("run = %v, want an error that names %s", err, name)
		}
	}
}

func TestRunDoesNotTouchTheCatalogWhenTheAddressIsTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := t.TempDir()
	err = run(environment(ln.Addr().String(), dir), io.Discard)
	if !errors.Is(err, syscall.EADDRINUSE) || !strings.Contains(err.Error(), "TAPESHELF_LISTEN") {
		t.Errorf("run = %v, want \"address in use\" with TAPESHELF_LISTEN", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("run created %v in the data directory", files)
	}
}

func TestRunRefusesAnInvalidStoredSetting(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	err = st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "numbering.digits", Value: "99"})
	})
	if err := errors.Join(err, st.Close()); err != nil {
		t.Fatal(err)
	}
	err = run(environment("127.0.0.1:0", dir), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "TAPESHELF_TAPE_DIGITS") {
		t.Errorf("run = %v, want an error that names TAPESHELF_TAPE_DIGITS", err)
	}
}

// tapeshelf writes and deletes files in its own folders, so none of them may be a part of the
// storage folder, nor have it inside, also not through a link. Demo mode touches none of them;
// TestDemoModeTouchesNothing has all of them in one.
func TestRunRefusesFoldersInsideTheStorageFolder(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"data", "storage/staging", "elsewhere/staging"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "storage", "staging"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	data, storage := filepath.Join(root, "data"), filepath.Join(root, "storage")
	// The check comes first. Without it, run fails here instead of serving.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	for _, tt := range []struct {
		name, data, staging, storage, want string
	}{
		{"staging inside", data, filepath.Join(storage, "staging"), storage, "the staging folder " + filepath.Join(storage, "staging") + " is inside the storage folder"},
		{"staging through a link", data, filepath.Join(root, "link"), storage, "the staging folder " + filepath.Join(root, "link") + " is inside the storage folder"},
		{"data is the storage folder", data, filepath.Join(root, "elsewhere", "staging"), data, "the data folder " + data + " is the storage folder"},
		{"storage inside data", root, filepath.Join(root, "elsewhere", "staging"), storage, "the storage folder " + storage + " is inside the data folder"},
	} {
		environ := []string{"TAPESHELF_LISTEN=" + taken.Addr().String(), "TAPESHELF_DATA_DIR=" + tt.data, "TAPESHELF_STAGING_DIR=" + tt.staging, "TAPESHELF_STORAGE_DIR=" + tt.storage}
		err := run(environ, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "TAPESHELF_STORAGE_DIR") {
			t.Errorf("%s: run = %v, want an error with %q", tt.name, err, tt.want)
		}
		if _, err := os.Stat(filepath.Join(tt.data, store.FileName)); err == nil {
			t.Errorf("%s: run has created the catalog", tt.name)
		}
	}
}

// The data folder has the catalog, and the staging folder only what tapeshelf deletes, so neither
// may be inside the other. A backup of the catalog must be apart from both, also when it was
// chosen in Settings.
func TestRunRefusesOwnFoldersInsideEachOther(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"data", "staging/data", "storage/backup", "nas"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	data, staging, storage := filepath.Join(root, "data"), filepath.Join(root, "staging"), filepath.Join(root, "storage")
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	for _, tt := range []struct {
		name, data, staging, backups, want string
	}{
		{"staging inside data", data, filepath.Join(data, "staging"), "", "the staging folder " + filepath.Join(data, "staging") + " is inside the data folder " + data},
		{"data inside staging", filepath.Join(staging, "data"), staging, "", "the data folder " + filepath.Join(staging, "data") + " is inside the staging folder " + staging},
		{"backups in the data folder", data, staging, filepath.Join(data, "backup"), "TAPESHELF_BACKUP_DIR must name a folder apart from TAPESHELF_DATA_DIR and TAPESHELF_STAGING_DIR: " +
			"the backup folder " + filepath.Join(data, "backup") + " is inside the data folder " + data},
		{"backups in the staging folder", data, staging, staging, "the backup folder " + staging + " is the staging folder " + staging},
	} {
		// The data and the staging folder are compared before the server listens, and the
		// backups when the catalog is open, which is later.
		addr := taken.Addr().String()
		if tt.backups != "" {
			addr = "127.0.0.1:0"
		}
		environ := []string{"TAPESHELF_LISTEN=" + addr, "TAPESHELF_DATA_DIR=" + tt.data, "TAPESHELF_STAGING_DIR=" + tt.staging, "TAPESHELF_STORAGE_DIR=" + storage}
		if tt.backups != "" {
			environ = append(environ, "TAPESHELF_BACKUP_DIR="+tt.backups)
		}
		err := refusedAtStart(t, environ)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: run = %v, want an error with %q", tt.name, err, tt.want)
		}
		if _, err := os.Stat(filepath.Join(tt.data, store.FileName)); err == nil && tt.backups == "" {
			t.Errorf("%s: run has created the catalog", tt.name)
		}
	}

	// A folder chosen in Settings, which a link has later put into the data folder. Only the
	// variable can replace it, because the server does not start.
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "nas"), link); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	err = st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "catalog.backup_dir", Value: `"` + link + `"`})
	})
	if err := errors.Join(err, st.Close(), os.Remove(link), os.Symlink(data, link)); err != nil {
		t.Fatal(err)
	}
	environ := []string{"TAPESHELF_LISTEN=127.0.0.1:0", "TAPESHELF_DATA_DIR=" + data, "TAPESHELF_STAGING_DIR=" + staging, "TAPESHELF_STORAGE_DIR=" + storage}
	err = refusedAtStart(t, environ)
	if want := "the backup folder " + link + " is the data folder " + data; err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "chosen in Settings, so set TAPESHELF_BACKUP_DIR") {
		t.Errorf("chosen in Settings: run = %v, want an error with %q", err, want)
	}
	if entries, err := os.ReadDir(data); err != nil || slices.ContainsFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "tapeshelf-catalog-") }) {
		t.Errorf("the data folder has %v, %v", entries, err)
	}
	// The variable wins over Settings.
	runUntilSIGTERM(t, append(environ, "TAPESHELF_BACKUP_DIR="+filepath.Join(storage, "backup")), func(string) {})
}

// refusedAtStart returns the error of run, or stops the server and returns nil if it has started.
func refusedAtStart(t *testing.T, environ []string) error {
	t.Helper()
	log := &logWatcher{addr: make(chan string, 1)}
	result := make(chan error, 1)
	go func() { result <- run(environ, log) }()
	select {
	case err := <-result:
		return err
	case <-log.addr:
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		<-result
		return nil
	}
}

// The engine of the jobs starts with the server and puts the jobs in order that
// the last process left behind.
func TestRunRecoversJobs(t *testing.T) {
	dir := t.TempDir()
	withStore := func(f func(*gen.Queries) error) {
		t.Helper()
		st, err := store.Open(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(st.WriteTx(t.Context(), f), st.Close()); err != nil {
			t.Fatal(err)
		}
	}
	var id int64
	withStore(func(q *gen.Queries) (err error) {
		id, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "write", Tapes: "[]", Params: "{}", State: "running"})
		return err
	})
	runUntilSIGTERM(t, environment("127.0.0.1:0", dir), func(string) {})
	withStore(func(q *gen.Queries) error {
		j, err := q.GetJob(t.Context(), id)
		if j.State != "waiting" {
			t.Errorf("the job is %s, want waiting", j.State)
		}
		return err
	})
}

// Ignoring it would leave an instance open that its owner believes to be closed.
func TestRunRefusesProxyOnlyWithoutAProxy(t *testing.T) {
	environ := append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_PROXY_ONLY=true")
	err := run(environ, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "TAPESHELF_PROXY_ONLY") || !strings.Contains(err.Error(), "TAPESHELF_TRUSTED_PROXY") {
		t.Errorf("run = %v, want an error that names both variables", err)
	}
}

func TestRunWarnsWithoutSignIn(t *testing.T) {
	for proxy, want := range map[string]string{"": "there is no sign-in", "172.20.0.5": "sign-in through the reverse proxy"} {
		log := &logWatcher{addr: make(chan string, 1)}
		environ := append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_TRUSTED_PROXY="+proxy)
		runWithLog(t, environ, log, func(addr string) {
			// The check of the settings is connected to the server.
			if got, open := status(t, "http://"+addr+"/"), proxy == ""; (got == http.StatusOK) != open {
				t.Errorf("with the proxy %q: GET / = %d", proxy, got)
			}
		})
		if !strings.Contains(log.text.String(), want) {
			t.Errorf("with the proxy %q, the log has no %q: %s", proxy, want, &log.text)
		}
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestStoreClosesAfterTheServerAlsoWhenShutdownTimesOut(t *testing.T) {
	var order []string
	closeFailed := errors.New("disk full")
	err := serveThenClose(func() error {
		order = append(order, "server stopped")
		return context.DeadlineExceeded
	}, closerFunc(func() error {
		order = append(order, "store closed")
		return closeFailed
	}))
	if want := []string{"server stopped", "store closed"}; !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, closeFailed) {
		t.Errorf("serveThenClose = %v, want both errors", err)
	}
}

// TestOneFormulaForTheVersion compares how the Makefile and the documents make the version of the image.
// Two texts for one commit look like two versions in Settings › Drives, where that of a computer with a
// drive is next to that of tapeshelf.
func TestOneFormulaForTheVersion(t *testing.T) {
	const formula = "git describe --always --dirty --abbrev=12"
	for _, file := range []string{"Makefile", "docs/install.md", "docs/public-demo.md"} {
		content, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		found := regexp.MustCompile(`git describe[^)]*`).FindAllString(string(content), -1)
		if len(found) == 0 || slices.ContainsFunc(found, func(s string) bool { return s != formula }) {
			t.Errorf("%s has %q, want %q", file, found, formula)
		}
	}
}
