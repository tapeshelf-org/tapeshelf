// Package summarytest has an exporter for tests. It answers in memory, so that a test can use
// the fake clock, or at a real address.
package summarytest

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// Address is that of every Exporter in memory.
const Address = "http://films:8080"

// PNG and JPEG are the beginnings of pictures, and enough for whoever only looks at those.
const (
	PNG  = "\x89PNG\r\n\x1a\n and more"
	JPEG = "\xff\xd8\xff and more than enough"
)

// Exporter is an exporter that does what a test wants. It is safe for concurrent use.
type Exporter struct {
	t     testing.TB
	conns chan net.Conn

	mu       sync.Mutex
	answer   http.HandlerFunc // nil for nobody at the address
	requests []Asked
	ended    int
}

// Asked is a request that the exporter got.
type Asked struct {
	summary.Request
	Items []summary.Item
}

// Start returns an exporter whose answer is the bundle with these lines. Create it in the
// bubble of the test, if there is one.
func Start(t testing.TB, entries ...string) *Exporter {
	t.Helper()
	e := &Exporter{t: t, conns: make(chan net.Conn)}
	e.Says(entries...)
	server := &http.Server{Handler: e}
	ln := &listener{conns: e.conns, closed: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Serve(ln)
	}()
	t.Cleanup(func() {
		server.Close()
		<-done
	})
	return e
}

// URL makes the exporter answer at a real address too, and returns it.
func (e *Exporter) URL() string {
	server := httptest.NewServer(e)
	e.t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server.URL
}

// Answer sets how the exporter answers to a request for a bundle.
func (e *Exporter) Answer(answer http.HandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.answer = answer
}

// Says makes the exporter answer with a bundle that has these entries, each as JSON.
func (e *Exporter) Says(entries ...string) { e.Sends(Bundle(e.t, entries)) }

// Sends makes the exporter answer with a stream.
func (e *Exporter) Sends(stream []byte) {
	e.Answer(func(w http.ResponseWriter, _ *http.Request) { w.Write(stream) })
}

// Gone means that nothing answers at the address.
func (e *Exporter) Gone() { e.Answer(nil) }

// Hangs sends the beginning of an answer and nothing more, until the client has had enough.
func (e *Exporter) Hangs(beginning []byte) {
	e.Answer(func(w http.ResponseWriter, r *http.Request) {
		w.Write(beginning)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
}

// Requests returns what the exporter was asked so far.
func (e *Exporter) Requests() []Asked {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Asked(nil), e.requests...)
}

// Ended is how many of the requests are over, for the exporter too.
func (e *Exporter) Ended() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ended
}

func (e *Exporter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		io.WriteString(w, `{"exporter":"films","version":"1.2","contracts":[1]}`)
		return
	}
	lines := bufio.NewScanner(r.Body)
	lines.Buffer(nil, 1<<20)
	var asked Asked
	for first := true; lines.Scan(); first = false {
		var item summary.Item
		var err error
		if first {
			err = json.Unmarshal(lines.Bytes(), &asked.Request)
		} else {
			err = json.Unmarshal(lines.Bytes(), &item)
			asked.Items = append(asked.Items, item)
		}
		if err != nil {
			e.t.Errorf("the request has the line %s: %v", lines.Text(), err)
		}
	}
	e.mu.Lock()
	e.requests = append(e.requests, asked)
	answer := e.answer
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.ended++
	}()
	answer(w, r)
}

// Dial takes the place of a network.
func (e *Exporter) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	e.mu.Lock()
	gone := e.answer == nil
	e.mu.Unlock()
	if gone {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	client, server := net.Pipe()
	select {
	case e.conns <- server:
		return client, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type listener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *listener) Addr() net.Addr { return &net.UnixAddr{Name: "memory"} }

// Header is the first line of a bundle of Start.
const Header = `{"format":"tapeshelf-summary","version":1,"exporter":{"name":"films","version":"1.2"},"generated_at":"2026-12-18T19:00:00Z","entry":{"one":"film","many":"films"},"fields":[{"name":"studio","label":"Studio","filter":true}]}`

// File is one of the files that follow the entries.
type File struct{ Name, Content string }

// Bundle returns a whole stream with Header and these entries, each as JSON.
func Bundle(t testing.TB, entries []string, files ...File) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	files = append([]File{{"summary.jsonl", strings.Join(append([]string{Header}, entries...), "\n")}}, files...)
	for _, f := range files {
		err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Name, Size: int64(len(f.Content)), Mode: 0o644})
		if err == nil {
			_, err = io.WriteString(w, f.Content)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
