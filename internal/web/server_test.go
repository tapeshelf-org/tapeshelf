package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
)

// testTimeout fails a test that would otherwise hang. Passing tests never wait
// for it.
const testTimeout = 10 * time.Second

// blockingServer runs serve with a handler that reports each request on
// started and answers "done" once release is closed.
type blockingServer struct {
	addr    string
	stop    context.CancelFunc
	started chan struct{}
	release chan struct{}
	result  chan error
}

func startBlockingServer(t *testing.T, grace time.Duration) *blockingServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &blockingServer{
		addr:    ln.Addr().String(),
		stop:    cancel,
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		result:  make(chan error, 1),
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.started <- struct{}{}
		<-s.release
		io.WriteString(w, "done")
	})
	go func() { s.result <- serve(ctx, ln, h, grace) }()
	return s
}

type response struct {
	body string
	err  error
}

// get sends a request in the background and returns once the handler runs.
func (s *blockingServer) get(t *testing.T) <-chan response {
	t.Helper()
	got := make(chan response, 1)
	go func() {
		client := http.Client{Transport: &http.Transport{}, Timeout: testTimeout}
		res, err := client.Get("http://" + s.addr)
		if err != nil {
			got <- response{err: err}
			return
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		got <- response{string(body), err}
	}()
	receive(t, s.started, "the handler to start")
	return got
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func TestServeStopsCleanlyWhenContextIsCancelled(t *testing.T) {
	s := startBlockingServer(t, testTimeout)
	got := s.get(t)

	s.stop()
	waitUntilRefused(t, s.addr)
	select {
	case err := <-s.result:
		t.Fatalf("serve returned %v while a request was still running", err)
	default:
	}

	close(s.release)
	if res := receive(t, got, "the response"); res.err != nil || res.body != "done" {
		t.Errorf("running request got %q, %v; want \"done\", nil", res.body, res.err)
	}
	if err := receive(t, s.result, "serve to return"); err != nil {
		t.Errorf("serve = %v, want nil", err)
	}
}

// waitUntilRefused returns once the server no longer accepts connections.
func waitUntilRefused(t *testing.T, addr string) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout); time.Now().Before(deadline); {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return
		}
		conn.Close()
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the server still accepts connections after its context was cancelled")
}

func TestServeEndsEventStreams(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	bus := events.New()
	streams := eventstream.New(bus, func(context.Context) error { return nil })
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streams.Serve(w, r, func([]events.Message) []eventstream.Message { return nil })
	})
	ctx, stop := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- serve(ctx, ln, h, testTimeout) }()
	res, err := http.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	stop()
	if body, err := io.ReadAll(res.Body); err != nil || string(body) != "event: stale\ndata: {}\n\n" {
		t.Errorf("the stream had %q, %v, want a proper end", body, err)
	}
	if err := receive(t, result, "serve to return"); err != nil {
		t.Errorf("serve = %v, want nil", err)
	}
}

func TestServeGivesUpOnRequestsThatOutliveTheGracePeriod(t *testing.T) {
	s := startBlockingServer(t, time.Millisecond)
	defer close(s.release)
	got := s.get(t)

	s.stop()
	if err := receive(t, s.result, "serve to return"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("serve = %v, want a deadline error", err)
	}
	if res := receive(t, got, "the connection to close"); res.err == nil {
		t.Errorf("the abandoned request got %q, want an error", res.body)
	}
}

func TestServeReportsListenerFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if err := Serve(t.Context(), ln, http.NotFoundHandler()); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve = %v, want net.ErrClosed", err)
	}
}
