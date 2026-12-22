package demo

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

func TestLimitedStopsWhenTheTrafficIsUsedUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer := make([]byte, trafficAtOnce/10)
		h := Limited(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(answer) }))
		// Thrown away, because a recorder would keep all of it.
		status := func(path string) (int, string) {
			w := &thrownAway{header: http.Header{}, status: http.StatusOK}
			h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			return w.status, w.header.Get("Retry-After")
		}
		for i := range 10 {
			if code, _ := status("/"); code != http.StatusOK {
				t.Fatalf("answer %d: status %d", i+1, code)
			}
		}
		if code, wait := status("/"); code != http.StatusServiceUnavailable || wait != "1" {
			t.Errorf("after all traffic: status %d, Retry-After %q", code, wait)
		}
		if code, _ := status("/healthz"); code != http.StatusOK { // 50 MB here, which leaves less than nothing
			t.Errorf("/healthz: status %d", code)
		}
		if code, wait := status("/"); code != http.StatusServiceUnavailable || wait != "101" {
			t.Errorf("50 MB later: status %d, Retry-After %q", code, wait)
		}
		time.Sleep(101 * time.Second)
		if code, _ := status("/"); code != http.StatusOK {
			t.Errorf("after the wait: status %d", code)
		}
		// A quiet day does not add up to more than the start.
		time.Sleep(24 * time.Hour)
		sent := 0
		for range 20 {
			if code, _ := status("/"); code == http.StatusOK {
				sent++
			}
		}
		if sent != 10 {
			t.Errorf("after a day, %d answers were sent, want 10", sent)
		}
	})
}

type thrownAway struct {
	header http.Header
	status int
}

func (w *thrownAway) Header() http.Header         { return w.header }
func (w *thrownAway) WriteHeader(status int)      { w.status = status }
func (w *thrownAway) Write(p []byte) (int, error) { return len(p), nil }

func TestLimitedReadsNoLargeRequest(t *testing.T) {
	var got int
	h := Limited(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = len(body)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/", bytes.NewReader(make([]byte, maxBody))))
	if got != maxBody {
		t.Errorf("of the largest form, %d bytes arrived, want %d", got, maxBody)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/", bytes.NewReader(make([]byte, 10*maxBody))))
	if got != maxBody {
		t.Errorf("of a larger one, %d bytes arrived, want %d", got, maxBody)
	}
	for length, want := range map[int]int{maxURL: http.StatusOK, maxURL + 1: http.StatusRequestURITooLong} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/"+strings.Repeat("a", length-1), nil))
		if rec.Code != want {
			t.Errorf("an address with %d bytes: status %d, want %d", length, rec.Code, want)
		}
	}
}

// Somebody who sends a form one byte after the other gets an answer all the same.
func TestLimitedDoesNotWaitForASlowForm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, conn := net.Pipe()
		srv := &http.Server{Handler: Limited(accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false)))}
		ln := &givenConns{conn: make(chan net.Conn, 1), closed: make(chan struct{})}
		ln.conn <- conn
		done := make(chan struct{})
		go func() { defer close(done); srv.Serve(ln) }()
		started := time.Now()
		go func() {
			io.WriteString(client, "POST "+URL(fixture.Everyday, routes.CollectionPreview())+" HTTP/1.1\r\nHost: nas\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 1000\r\n\r\n")
			for {
				if _, err := io.WriteString(client, "a"); err != nil {
					return
				}
				time.Sleep(time.Second)
			}
		}()
		first := make([]byte, 12)
		if _, err := io.ReadFull(client, first); err != nil || !strings.HasPrefix(string(first), "HTTP/1.1") {
			t.Errorf("the answer begins with %q, %v", first, err)
		}
		if took := time.Since(started); took != bodyTime {
			t.Errorf("the answer came after %s, want %s", took, bodyTime)
		}
		client.Close()
		srv.Close()
		<-done
		time.Sleep(2 * time.Second) // until the last goroutines have noticed
	})
}

// The host stops the machine when nobody looks, or for an update. Neither a form that arrives
// slowly nor a connection without a request may turn that into a failure.
func TestLimitedDoesNotDelayAStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow, conn := net.Pipe()
		silent, silentConn := net.Pipe()
		ln := &givenConns{conn: make(chan net.Conn, 2), closed: make(chan struct{})}
		ln.conn <- conn
		ln.conn <- silentConn
		log := slog.New(slog.DiscardHandler)
		ctx, stop := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- web.Serve(ctx, log, ln, Limited(accesstest.As(accesstest.Owner, New(log, false)))) }()
		go io.Copy(io.Discard, slow)
		if _, err := io.WriteString(slow, "POST "+URL(fixture.Everyday, routes.CollectionPreview())+" HTTP/1.1\r\nHost: nas\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 1000\r\n\r\na"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		stop()
		stopped := time.Now()
		if err := <-result; err != nil {
			t.Errorf("Serve = %v, want nil", err)
		}
		// kill_timeout in fly.toml is 10 seconds.
		if took := time.Since(stopped); took > 8*time.Second {
			t.Errorf("the stop took %s", took)
		}
		slow.Close()
		silent.Close()
		time.Sleep(2 * time.Second) // until the last goroutines have noticed
	})
}

// givenConns is a listener with the connections that it is given.
type givenConns struct {
	conn   chan net.Conn
	closed chan struct{}
}

func (l *givenConns) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *givenConns) Close() error   { close(l.closed); return nil }
func (l *givenConns) Addr() net.Addr { return &net.TCPAddr{} }

// Without the catalogue, nothing ever changes, and an open tab must not keep the computer
// awake on which the demo runs.
func TestNoPageStaysConnected(t *testing.T) {
	h := accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false))
	for _, screen := range AllScreens() {
		if screen.Page == "" || strings.HasPrefix(screen.Page, "/dev/") {
			continue
		}
		if rec := ask(h, "GET", screen.URL()); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hx-sse:connect") {
			t.Errorf("%s: status %d, or the page opens an event stream", screen.URL(), rec.Code)
		}
	}
	gone, leave := context.WithCancel(t.Context()) // so that a stream, if there is one, ends at once
	leave()
	for _, s := range fixture.Scenarios {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(gone, "GET", URL(s, routes.Events("jobs-queue")), nil))
		if strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
			t.Errorf("%s still has the event stream", s)
		}
	}
	if body := ask(server(), "GET", URL(fixture.Everyday, routes.DevUI())).Body.String(); !strings.Contains(body, "hx-sse:connect") {
		t.Error("the catalogue has no event stream")
	}
}
