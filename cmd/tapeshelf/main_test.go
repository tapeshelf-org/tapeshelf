package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// environment returns the variables for a server on addr with its data in dir.
func environment(addr, dir string) []string {
	return []string{"TAPESHELF_LISTEN=" + addr, "TAPESHELF_DATA_DIR=" + dir}
}

// logWatcher sends the address from the "listening" log line to addr.
type logWatcher struct{ addr chan string }

var listeningLine = regexp.MustCompile(`msg=listening addr=(\S+)`)

func (w logWatcher) Write(line []byte) (int, error) {
	if m := listeningLine.FindSubmatch(line); m != nil {
		w.addr <- string(m[1])
	}
	return len(line), nil
}

// runUntilSIGTERM starts the application, calls use with its address and stops
// it with a signal.
func runUntilSIGTERM(t *testing.T, environ []string, use func(addr string)) {
	t.Helper()
	log := logWatcher{addr: make(chan string, 1)}
	result := make(chan error, 1)
	go func() { result <- run(environ, log) }()

	select {
	case addr := <-log.addr:
		use(addr)
	case err := <-result:
		t.Fatalf("run returned early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not start")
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
	// The second run opens the catalog that the first one created.
	for range 2 {
		runUntilSIGTERM(t, environment("127.0.0.1:0", dir), func(addr string) {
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

func TestComponentCatalogueIsOnlyForDevelopers(t *testing.T) {
	for setting, want := range map[string]int{"": http.StatusNotFound, "TAPESHELF_DEV=1": http.StatusOK} {
		environ := environment("127.0.0.1:0", t.TempDir())
		if setting != "" {
			environ = append(environ, setting)
		}
		runUntilSIGTERM(t, environ, func(addr string) {
			res, err := http.Get("http://" + addr + "/dev/ui")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != want {
				t.Errorf("GET /dev/ui with %q: status = %d, want %d", setting, res.StatusCode, want)
			}
		})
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
