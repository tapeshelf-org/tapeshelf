package main

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

func listenOn(addr string) func(string) string {
	return func(name string) string {
		if name == "TAPESHELF_LISTEN" {
			return addr
		}
		return ""
	}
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

func TestRunServesUntilSIGTERM(t *testing.T) {
	log := logWatcher{addr: make(chan string, 1)}
	result := make(chan error, 1)
	go func() { result <- run(listenOn("127.0.0.1:0"), log) }()

	var addr string
	select {
	case addr = <-log.addr:
	case err := <-result:
		t.Fatalf("run returned early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not start")
	}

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

func TestRunNamesTheVariableWhenTheAddressIsInvalid(t *testing.T) {
	err := run(listenOn("not-an-address"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "TAPESHELF_LISTEN") {
		t.Errorf("run = %v, want an error that names TAPESHELF_LISTEN", err)
	}
}
