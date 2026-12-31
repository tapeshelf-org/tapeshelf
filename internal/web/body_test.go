package web

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// oneConn is a listener with a single connection.
type oneConn struct {
	conn   chan net.Conn
	closed chan struct{}
}

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *oneConn) Close() error   { close(l.closed); return nil }
func (l *oneConn) Addr() net.Addr { return &net.TCPAddr{} }

// connected runs f on the fake clock with a connection to a server with h.
func connected(t *testing.T, h http.HandlerFunc, f func(t *testing.T, client net.Conn, answers *bufio.Reader)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		client, conn := net.Pipe()
		ln := &oneConn{conn: make(chan net.Conn, 1), closed: make(chan struct{})}
		ln.conn <- conn
		ctx, stop := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- Serve(ctx, slog.New(slog.DiscardHandler), ln, EndSilentBodies(h)) }()
		f(t, client, bufio.NewReader(client))
		client.Close()
		stop()
		if err := <-result; err != nil {
			t.Errorf("Serve = %v, want nil", err)
		}
		time.Sleep(time.Minute) // until the last goroutines have noticed
	})
}

func write(t *testing.T, client net.Conn, text string) {
	t.Helper()
	if _, err := io.WriteString(client, text); err != nil {
		t.Fatal(err)
	}
}

// answer reads a whole answer.
func answer(t *testing.T, from *bufio.Reader) string {
	t.Helper()
	res, err := http.ReadResponse(from, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

const (
	getRequest  = "GET / HTTP/1.1\r\nHost: test\r\n\r\n"
	postRequest = "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 10\r\n\r\n"
)

func TestAnIdleConnectionEnds(t *testing.T) {
	connected(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "done") }, func(t *testing.T, client net.Conn, answers *bufio.Reader) {
		for range 3 { // as a reverse proxy that uses its connection again
			write(t, client, getRequest)
			if got := answer(t, answers); got != "done" {
				t.Errorf("the answer is %q", got)
			}
			time.Sleep(idleTime - time.Second)
		}
		write(t, client, getRequest)
		answer(t, answers)
		since := time.Now()
		if _, err := answers.ReadByte(); err != io.EOF || time.Since(since) != idleTime {
			t.Errorf("the connection has ended with %v after %s, want %s", err, time.Since(since), idleTime)
		}
	})
}

// Nobody waits for ever for a body that does not come, whether the handler reads it or refuses the request.
func TestASilentBodyEnds(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"read": func(w http.ResponseWriter, r *http.Request) {
			for range 2 { // one that tries again does not wait again
				if _, err := io.ReadAll(r.Body); !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("reading gives %v", err)
				}
			}
			io.WriteString(w, "done")
		},
		"not read": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "done") },
	} {
		t.Run(name, func(t *testing.T) {
			connected(t, h, func(t *testing.T, client net.Conn, answers *bufio.Reader) {
				begun := time.Now()
				write(t, client, postRequest+"12345")
				if got := answer(t, answers); got != "done" {
					t.Errorf("the answer is %q", got)
				}
				if _, err := answers.ReadByte(); err != io.EOF {
					t.Errorf("the connection gives %v, want its end", err)
				}
				if took := time.Since(begun); took < bodyWait || took > bodyWait+time.Second {
					t.Errorf("it took %s, want %s", took, bodyWait)
				}
			})
		})
	}
}

// What is slow and alive goes on for as long as it takes.
func TestWhatIsAliveGoesOn(t *testing.T) {
	const long = time.Hour
	t.Run("a slow body", func(t *testing.T) {
		connected(t, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("reading gives %v", err)
			}
			select { // and then the work takes longer than a body may be silent
			case <-r.Context().Done():
				t.Error("the request was cancelled while the client waits")
			case <-time.After(long):
			}
			w.Write(body)
		}, func(t *testing.T, client net.Conn, answers *bufio.Reader) {
			write(t, client, postRequest)
			for _, one := range strings.Split("1234567890", "") {
				time.Sleep(bodyWait - time.Second)
				write(t, client, one)
			}
			if got := answer(t, answers); got != "1234567890" {
				t.Errorf("the answer is %q", got)
			}
		})
	})
	t.Run("an event stream", func(t *testing.T) {
		connected(t, func(w http.ResponseWriter, r *http.Request) {
			http.NewResponseController(w).Flush()
			select {
			case <-r.Context().Done():
				t.Error("the stream has ended")
			case <-time.After(long):
				io.WriteString(w, "event")
			}
		}, func(t *testing.T, client net.Conn, answers *bufio.Reader) {
			write(t, client, getRequest)
			if got := answer(t, answers); got != "event" {
				t.Errorf("the stream has %q", got)
			}
		})
	})
	t.Run("an upgrade", func(t *testing.T) {
		connected(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			go func() {
				defer conn.Close()
				if _, err := io.CopyN(conn, conn, 1); err != nil {
					t.Errorf("the connection gives %v", err)
				}
			}()
		}, func(t *testing.T, client net.Conn, answers *bufio.Reader) {
			write(t, client, getRequest)
			if res, err := http.ReadResponse(answers, nil); err != nil || res.StatusCode != http.StatusSwitchingProtocols {
				t.Fatalf("%+v, %v", res, err)
			}
			time.Sleep(long)
			write(t, client, "x")
			if got, err := answers.ReadByte(); err != nil || got != 'x' {
				t.Errorf("after an hour, it gives %q, %v", got, err)
			}
		})
	})
}
