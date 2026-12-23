package demo

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

func unpacked(t *testing.T, packed []byte) string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestTextsAreCompressed(t *testing.T) {
	h := accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false))
	file := func(name string) string { return URL(fixture.Everyday, routes.Static(name)) }
	for _, tt := range []struct {
		url    string
		status int
	}{
		{URL(fixture.Everyday, routes.Overview()), 200},
		{URL(fixture.Everyday, "/no-such-page"), 404},
		{file("no-such-file.css"), 404},
		{file("app.css"), 200},
		{file("app.js"), 200},
		{file("favicon.svg"), 200},
		{"/healthz", 200},
	} {
		plain := ask(h, "GET", tt.url)
		for range 2 { // the second time, a file is not compressed again
			packed := ask(h, "GET", tt.url, "Accept-Encoding", "gzip, deflate, br, zstd")
			if plain.Code != tt.status || packed.Code != tt.status {
				t.Fatalf("%s: %d and %d, want %d", tt.url, plain.Code, packed.Code, tt.status)
			}
			if packed.Header().Get("Content-Encoding") != "gzip" || plain.Header().Get("Content-Encoding") != "" {
				t.Fatalf("%s: Content-Encoding is %q, and %q for somebody who does not accept any", tt.url, packed.Header().Get("Content-Encoding"), plain.Header().Get("Content-Encoding"))
			}
			if unpacked(t, packed.Body.Bytes()) != plain.Body.String() {
				t.Errorf("%s has another content when it is compressed", tt.url)
			}
			for _, name := range []string{"Content-Type", "Cache-Control"} {
				if packed.Header().Get(name) != plain.Header().Get(name) {
					t.Errorf("%s: %s is %q, and %q without compression", tt.url, name, packed.Header().Get(name), plain.Header().Get(name))
				}
			}
			for _, rec := range []*httptest.ResponseRecorder{plain, packed} {
				if vary := strings.Join(rec.Header().Values("Vary"), ","); !strings.Contains(vary, "Accept-Encoding") {
					t.Errorf("%s: Vary is %q", tt.url, vary)
				}
			}
		}
	}
	// The page has a Vary of its own, which stays.
	rec := ask(h, "GET", URL(fixture.Everyday, routes.Restore()), "Accept-Encoding", "gzip")
	if vary := strings.Join(rec.Header().Values("Vary"), ","); vary != "HX-Request,Accept-Encoding" {
		t.Errorf("Find and restore: Vary is %q", vary)
	}
}

func TestWhatIsNotCompressed(t *testing.T) {
	const text = "the same words again and again, the same words again and again"
	kind := func(kind string, more ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			for i := 0; i < len(more); i += 2 {
				w.Header().Set(more[i], more[i+1])
			}
			if w.Header().Get("Content-Range") != "" {
				w.WriteHeader(http.StatusPartialContent)
			}
			io.WriteString(w, text)
		}
	}
	for _, tt := range []struct {
		name    string
		h       http.HandlerFunc
		accept  string
		encoded string
	}{
		{"a text", kind("text/html; charset=utf-8"), "gzip", "gzip"},
		{"a browser of today", kind("application/json"), "br;q=1.0, GZIP;q=0.8, *;q=0.1", "gzip"},
		{"a picture", kind("image/jpeg"), "gzip", ""},
		{"a font", kind("font/woff2"), "gzip", ""},
		{"a file to download", kind("application/pdf"), "gzip", ""},
		{"a stream of events", kind("text/event-stream"), "gzip", ""},
		{"no kind", kind(""), "gzip", ""},
		{"a part of a file", kind("text/css", "Content-Range", "bytes 0-61/1000"), "gzip", ""},
		{"a text with a tag", kind("text/csv", "ETag", `"1"`), "gzip", ""},
		{"what is compressed already", kind("text/html", "Content-Encoding", "br"), "gzip, br", "br"},
		{"somebody who accepts nothing", kind("text/html"), "", ""},
		{"somebody who refuses gzip", kind("text/html"), "br, gzip;q=0", ""},
		{"somebody who writes nonsense", kind("text/html"), "gzip;q=often", ""},
	} {
		rec := ask(compressed(tt.h), "GET", "/", "Accept-Encoding", tt.accept)
		if got := rec.Header().Get("Content-Encoding"); got != tt.encoded {
			t.Errorf("%s: Content-Encoding is %q, want %q", tt.name, got, tt.encoded)
		}
		body := rec.Body.String()
		if tt.encoded == "gzip" {
			body = unpacked(t, rec.Body.Bytes())
		}
		if body != text {
			t.Errorf("%s: the answer is %q", tt.name, body)
		}
	}
}

// Half a page must not look like a whole one, so nothing of it is sent.
func TestABrokenAnswerIsNotFinished(t *testing.T) {
	rec, sent := httptest.NewRecorder(), 0
	h := compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "half a page")
		panic(http.ErrAbortHandler)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic is gone")
			}
		}()
		h.ServeHTTP(&counted{rec, func(n int) { sent += n }}, r)
	}()
	if sent != 0 {
		t.Errorf("%d bytes were sent", sent)
	}
}

// Only files are kept compressed. Otherwise addresses of files that do not exist would fill the
// memory.
func TestAnErrorIsNotKept(t *testing.T) {
	status, text := http.StatusNotFound, "there is no such file"
	h := compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.WriteHeader(status)
		io.WriteString(w, text)
	}))
	get := func() string {
		return unpacked(t, ask(h, "GET", URL(fixture.Everyday, routes.Static("app.css")), "Accept-Encoding", "gzip").Body.Bytes())
	}
	if got := get(); got != text {
		t.Errorf("the error says %q", got)
	}
	status, text = http.StatusOK, "the file"
	if got := get(); got != text {
		t.Errorf("the file is %q", got)
	}
	text = "something else"
	if got := get(); got != "the file" {
		t.Errorf("the file was compressed again: %q", got)
	}
}

// TestTheCountIsWhatLeaves compares the count with what the server writes to its connections.
// It is never less, and for the texts not much more.
func TestTheCountIsWhatLeaves(t *testing.T) {
	month := OpenMonth(slog.New(slog.DiscardHandler), t.TempDir())
	defer month.Close()
	wire := &countedListener{}
	srv := httptest.NewUnstartedServer(Limited(accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false)), month, ""))
	wire.Listener, srv.Listener = srv.Listener, wire
	srv.Start()
	defer srv.Close()

	urls := []string{"/robots.txt", "/healthz", "/", "/api/v1/tapes", URL(fixture.Everyday, "/no-such-page")}
	for _, name := range []string{"app.css", "app.js", "htmax.min.js", "fonts/InterVariable.woff2"} {
		urls = append(urls, URL(fixture.Everyday, routes.Static(name)))
	}
	for i, s := range AllScreens() {
		if i%5 == 0 && s.URL() != "" { // enough to have small and large ones
			urls = append(urls, s.URL())
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	total := func() int64 {
		month.mu.Lock()
		defer month.mu.Unlock()
		return month.sent
	}
	for _, accept := range []string{"gzip", "identity"} {
		for _, url := range urls {
			sent, counted := wire.sent.Load(), total()
			r, err := http.NewRequest("GET", srv.URL+url, nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Accept-Encoding", accept)
			r.Header.Set("X-Forwarded-For", "192.0.2.1") // so that /healthz counts
			res, err := client.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			sent, counted = wire.sent.Load()-sent, total()-counted
			if counted < sent || counted > sent+sent*packetsPercent/100+answerCosts {
				t.Errorf("%s with %s: %d bytes were sent, and %d counted", url, accept, sent, counted)
			}
		}
	}
}

// countedListener counts what is written to its connections.
type countedListener struct {
	net.Listener
	sent atomic.Int64
}

func (l *countedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	return &countedConn{c, &l.sent}, err
}

type countedConn struct {
	net.Conn
	sent *atomic.Int64
}

func (c *countedConn) Write(p []byte) (int, error) {
	c.sent.Add(int64(len(p))) // before it arrives
	return c.Conn.Write(p)
}

// The samples of the catalogue have a stream of events, which must not wait for anything.
func TestAStreamArrivesAtOnce(t *testing.T) {
	srv := httptest.NewServer(Limited(server(), nil, ""))
	defer srv.Close()
	r, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+URL(fixture.Everyday, routes.Events("jobs-queue")), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("Content-Encoding") != "" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%s: %v", res.Status, res.Header)
	}
	// The stream never ends, so this returns only if the first message does not wait for the rest.
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || !strings.HasPrefix(line, "event: ") {
		t.Errorf("the first line is %q, %v", line, err)
	}
}
