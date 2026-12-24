package browser

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/web"
)

// restartable is a server that can stop and start again at the same address.
//
// It keeps the port while it is stopped, because another test could get it. It
// then closes every connection at once, which a page cannot tell from a refused
// one: fetch fails in both cases.
type restartable struct {
	URL string

	t    *testing.T
	stop func() // ends the running server; nil while there is none

	mu          sync.Mutex
	server      *listener // of the newest server
	connections map[net.Conn]bool
}

// serveRestartable starts a server that runs like the program itself.
func serveRestartable(t *testing.T, h http.Handler) *restartable {
	t.Helper()
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &restartable{URL: "http://" + port.Addr().String(), t: t}
	s.Start(h)
	go s.accept(port)
	t.Cleanup(func() {
		port.Close()
		if s.stop != nil {
			s.Stop()
		}
	})
	return s
}

func (s *restartable) accept(port net.Listener) {
	for {
		conn, err := port.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		server := s.server
		s.connections[conn] = true
		s.mu.Unlock()
		select {
		case server.incoming <- conn:
		case <-server.closed:
			conn.Close()
		}
	}
}

// Start starts a server after Stop.
func (s *restartable) Start(h http.Handler) {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	server := &listener{incoming: make(chan net.Conn), closed: make(chan struct{})}
	s.mu.Lock()
	s.server, s.connections = server, map[net.Conn]bool{}
	s.mu.Unlock()
	result := make(chan error, 1)
	go func() { result <- web.Serve(ctx, slog.New(slog.DiscardHandler), server, watch(h)) }()
	s.stop = func() {
		cancel()
		if err := receive(s.t, "the end of the server", result); err != nil {
			s.t.Errorf("the server did not stop properly: %v", err)
		}
	}
}

// Stop does what a stop signal does: the server finishes its requests and ends.
func (s *restartable) Stop() {
	s.t.Helper()
	s.stop()
	s.stop = nil
}

// Cut closes all connections while the server goes on, as a problem in the
// network does.
func (s *restartable) Cut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for conn := range maps.Keys(s.connections) {
		conn.Close()
	}
	clear(s.connections)
	// The next request of the test must not go into one of those.
	client.CloseIdleConnections()
}

// listener gives a server the connections that restartable accepts.
type listener struct {
	incoming chan net.Conn
	once     sync.Once
	closed   chan struct{}
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.incoming:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *listener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

// recorder writes down the requests that a server gets.
type recorder struct {
	http.Handler
	mu       sync.Mutex
	requests []*http.Request
}

func record(h http.Handler) *recorder {
	s := &recorder{}
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The application works with copies of r, so the form is read here.
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seen := r.Clone(r.Context())
		seen.Body, r.Body = io.NopCloser(bytes.NewReader(body)), io.NopCloser(bytes.NewReader(body))
		seen.ParseForm()
		s.mu.Lock()
		s.requests = append(s.requests, seen)
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	})
	return s
}

// all returns the requests such as "GET /events" so far.
func (s *recorder) all(request string) []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []*http.Request
	for _, r := range s.requests {
		if r.Method+" "+r.URL.Path == request {
			found = append(found, r)
		}
	}
	return found
}

// held keeps back the answers to some requests. The server has done everything
// by then, only the browser does not know it yet.
type held struct {
	http.Handler
	ready   chan struct{} // receives a value when an answer is ready
	release chan struct{} // an answer leaves for each value, or all when it is closed
}

// wait returns when an answer is ready.
func (s *held) wait(t *testing.T) {
	t.Helper()
	receive(t, "the request that is held back", s.ready)
}

// letOne lets one answer go.
func (s *held) letOne(t *testing.T) {
	t.Helper()
	give(t, "the answer that is held back", s.release, struct{}{})
}

// hold keeps back the answers to requests such as "POST /dev/ui/57/pause".
func hold(h http.Handler, request string) *held {
	s := &held{ready: make(chan struct{}, 10), release: make(chan struct{})}
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != request {
			h.ServeHTTP(w, r)
			return
		}
		answer := httptest.NewRecorder()
		h.ServeHTTP(answer, r)
		s.ready <- struct{}{}
		select {
		case <-s.release:
		case <-r.Context().Done():
			return
		}
		maps.Copy(w.Header(), answer.Header())
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	})
	return s
}
