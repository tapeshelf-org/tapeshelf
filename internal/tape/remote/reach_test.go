package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// mainProgram answers the requests of an Agent in memory, without http.Server.
type mainProgram struct {
	t *testing.T
	// answer gives the status and the body of an error, or 101.
	answer func(*http.Request) (int, string)
	conns  chan net.Conn // that were upgraded

	mu    sync.Mutex
	tries []time.Time
	asked []*http.Request
}

func (m *mainProgram) dial(_ context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" || address != "nas.example.org:80" {
		m.t.Errorf("dial %s %s", network, address)
	}
	client, server := net.Pipe()
	m.mu.Lock()
	m.tries = append(m.tries, time.Now())
	m.mu.Unlock()
	go func() {
		in := bufio.NewReader(server)
		r, err := http.ReadRequest(in)
		if err != nil {
			server.Close()
			return
		}
		m.mu.Lock()
		m.asked = append(m.asked, r)
		m.mu.Unlock()
		status, body := m.answer(r)
		if status == http.StatusSwitchingProtocols {
			fmt.Fprintf(server, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", Upgrade)
			m.conns <- readFirst(server, in)
			return
		}
		fmt.Fprintf(server, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", status, http.StatusText(status), len(body), body)
		server.Close()
	}()
	return client, nil
}

// since returns when each try came, from the first one on.
func (m *mainProgram) since() (all []time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, at := range m.tries {
		all = append(all, at.Sub(m.tries[0]))
	}
	return all
}

// lines counts the lines of a log.
type lines struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *lines) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.text.String(), s)
}

func TestTheAgentConnectsAgain(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		const refusal = `{"error":{"code":"unauthorized","message":"The token is not valid."}}`
		m := &mainProgram{t: t, conns: make(chan net.Conn, 1)}
		m.answer = func(*http.Request) (int, string) {
			if len(m.since()) <= 3 {
				return http.StatusUnauthorized, refusal
			}
			return http.StatusSwitchingProtocols, ""
		}
		log := &lines{}
		agent := NewAgent(AgentOptions{Log: slog.New(slog.NewTextHandler(log, nil)), Computer: Computer{Name: "garage"},
			Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil }})
		server, err := url.Parse("http://nas.example.org/tapes")
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var said []error
		ran := make(chan struct{})
		go func() {
			defer close(ran)
			agent.Run(t.Context(), Reach{Server: server, Token: "ts_secret", Program: "tapeshelf/1.2", Dial: m.dial, Status: func(err error) {
				mu.Lock()
				defer mu.Unlock()
				said = append(said, err)
			}})
		}()

		c, err := Connect(t.Context(), <-m.conns, quiet)
		if err != nil {
			t.Fatal(err)
		}
		// Only the Agent knows that the connection is not encrypted, and says so for Settings › Drives.
		if got := c.Computer(); got.Name != "garage" || got.Scheme != "http" {
			t.Errorf("the computer is %+v", got)
		}
		if got := fmt.Sprint(m.since()); got != "[0s 5s 15s 35s]" {
			t.Errorf("the tries came at %s", got)
		}
		r := m.asked[0]
		if r.URL.Path != "/tapes/api/v1/drive-agent" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer ts_secret" ||
			r.Header.Get("Upgrade") != Upgrade || r.Header.Get("Connection") != "Upgrade" || r.Header.Get("User-Agent") != "tapeshelf/1.2" || r.Header.Get(ComputerHeader) != "garage" {
			t.Errorf("the request is %s %s %v", r.Method, r.URL, r.Header)
		}
		mu.Lock()
		refused, ok := errors.AsType[*Refused](said[0])
		if len(said) != 4 || !ok || refused.Status != http.StatusUnauthorized || refused.Code != "unauthorized" || refused.Message != "The token is not valid." || said[3] != nil {
			t.Errorf("the agent has said %v", said)
		}
		mu.Unlock()
		if n := log.count("does not take this computer"); n != 1 || log.count("not encrypted") != 1 {
			t.Errorf("the log has the refusal %d times:\n%s", n, log.text.String())
		}

		// The connection ends, and the next one comes soon.
		c.Close()
		next, err := Connect(t.Context(), <-m.conns, quiet)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.since(); got[4]-got[3] != firstWait {
			t.Errorf("the tries came at %s", got)
		}
		agent.Shutdown(t.Context())
		<-ran
		next.Close()
	})
}

// The log has the code of the token, to compare it with the one in tapeshelf, and never the token.
func TestTheAgentSaysItsCode(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		m := &mainProgram{t: t, answer: func(*http.Request) (int, string) { return http.StatusUnauthorized, "" }}
		log := &lines{}
		agent := NewAgent(AgentOptions{Log: slog.New(slog.NewTextHandler(log, nil)), Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil }})
		server, err := url.Parse("http://nas.example.org")
		if err != nil {
			t.Fatal(err)
		}
		secret, ran := access.NewSecret(), make(chan struct{})
		go func() {
			defer close(ran)
			agent.Run(t.Context(), Reach{Server: server, Token: secret, Dial: m.dial})
		}()
		time.Sleep(time.Second)
		agent.Shutdown(t.Context())
		<-ran
		if log.count("code="+access.HashOf(secret).Code()) != 1 || log.count(secret) > 0 {
			t.Errorf("the log is\n%s", log.text.String())
		}
	})
}

// Shutdown ends the waiting between two tries.
func TestTheAgentStopsWhileItWaits(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		m := &mainProgram{t: t, answer: func(*http.Request) (int, string) { return http.StatusBadGateway, "" }}
		agent := NewAgent(AgentOptions{Log: quiet, Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil }})
		server, err := url.Parse("http://nas.example.org")
		if err != nil {
			t.Fatal(err)
		}
		ran := make(chan struct{})
		var last error
		go func() {
			defer close(ran)
			agent.Run(t.Context(), Reach{Server: server, Dial: m.dial, Status: func(err error) { last = err }})
		}()
		time.Sleep(time.Second)
		agent.Shutdown(t.Context())
		<-ran
		if refused, ok := errors.AsType[*Refused](last); !ok || refused.Status != http.StatusBadGateway || refused.Message != "502 Bad Gateway" {
			t.Errorf("the last try: %v", last)
		}
	})
}

// With https, the certificate counts. The server listens on port 0.
func TestTheAgentChecksTheCertificate(t *testing.T) {
	t.Parallel()
	upgraded := make(chan net.Conn, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != Upgrade {
			http.Error(w, "no upgrade", http.StatusUpgradeRequired)
			return
		}
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", Upgrade)
		w.WriteHeader(http.StatusSwitchingProtocols)
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		upgraded <- readFirst(conn, rw.Reader)
	}))
	srv.EnableHTTP2 = true // the agent must still get HTTP/1.1
	srv.StartTLS()
	defer srv.Close()
	server, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	r := Reach{Server: server, Token: "ts_secret"}
	if _, err := r.open(t.Context()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("without the authority: %v", err)
	}
	r.TLS = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	conn, err := r.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	other := <-upgraded
	defer other.Close()
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := other.Read(got); err != nil || string(got) != "hello" {
		t.Errorf("%q, %v", got, err)
	}
}
