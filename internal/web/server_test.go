package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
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

// patient are limits that no test reaches.
var patient = limits{spare: time.Millisecond, requests: testTimeout, cutOff: testTimeout}

func startBlockingServer(t *testing.T, limit limits) *blockingServer {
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
	go func() { s.result <- serve(ctx, slog.New(slog.DiscardHandler), ln, h, limit) }()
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
	s := startBlockingServer(t, patient)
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
	go func() { result <- serve(ctx, slog.New(slog.DiscardHandler), ln, h, patient) }()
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

// A handler that goes on although its request was cut off is a failure: something still works.
func TestServeGivesUpOnHandlersThatDoNotReturn(t *testing.T) {
	s := startBlockingServer(t, limits{spare: time.Millisecond, requests: time.Millisecond, cutOff: time.Millisecond})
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

// startWithLog runs serve with h until stop, which returns the log and the error.
func startWithLog(t *testing.T, h http.HandlerFunc, limit limits) (addr string, stop func() (log string, err error)) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var log strings.Builder
	result := make(chan error, 1)
	go func() { result <- serve(ctx, slog.New(slog.NewTextHandler(&log, nil)), ln, h, limit) }()
	return ln.Addr().String(), func() (string, error) {
		t.Helper()
		cancel()
		err := receive(t, result, "serve to return")
		return log.String(), err
	}
}

// send opens a connection and sends the beginning of a request.
func send(t *testing.T, addr, text string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatal(err)
	}
	return conn
}

// Browsers open connections in advance. Without closeNew, the stop would wait for the limit.
func TestServeDoesNotWaitForConnectionsWithoutARequest(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"nothing sent": "", "half a header": "GET / HTTP/1.1\r\nHo"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Shorter than the 5 seconds after which net/http closes such a connection itself.
			addr, stop := startWithLog(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "done") },
				limits{spare: time.Millisecond, requests: 3 * time.Second, cutOff: testTimeout})
			conn := send(t, addr, text)
			// The server accepts in order, so it has the connection when this one has its answer.
			res, err := http.Get("http://" + addr)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()

			if log, err := stop(); err != nil || log != "" {
				t.Errorf("serve = %v with the log %q, want nil and nothing", err, log)
			}
			conn.SetReadDeadline(time.Now().Add(testTimeout))
			if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("the connection gave %d bytes, %v, want its end", n, err)
			}
		})
	}
}

// Whatever a client does slowly, the handler returns when the request is cut off, and before serve does.
func TestServeCutsOffSlowClients(t *testing.T) {
	t.Parallel()
	for name, handle := range map[string]http.HandlerFunc{
		"sends slowly": func(_ http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) },
		"reads slowly": func(w http.ResponseWriter, _ *http.Request) {
			for err := error(nil); err == nil; {
				_, err = w.Write(make([]byte, 1<<20))
			}
		},
		"waits for something slow": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{})
			var returned atomic.Bool
			addr, stop := startWithLog(t, func(w http.ResponseWriter, r *http.Request) {
				close(started)
				handle(w, r)
				returned.Store(true)
			}, limits{spare: time.Millisecond, requests: 20 * time.Millisecond, cutOff: testTimeout})
			send(t, addr, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 100\r\n\r\n{")
			receive(t, started, "the handler to start")

			log, err := stop()
			if err != nil {
				t.Errorf("serve = %v, want nil", err)
			}
			if !returned.Load() {
				t.Error("serve returned before the handler")
			}
			if !strings.Contains(log, "level=WARN") || !strings.Contains(log, "requests=1") {
				t.Errorf("the log is %q, want a warning about one request", log)
			}
		})
	}
}

func TestServeReportsListenerFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if err := Serve(t.Context(), slog.New(slog.DiscardHandler), ln, http.NotFoundHandler()); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Serve = %v, want net.ErrClosed", err)
	}
}
