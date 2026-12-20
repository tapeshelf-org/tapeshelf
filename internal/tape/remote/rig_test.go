package remote

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/spool"
)

// quick is for tests on real connections, which the fake clock cannot have.
var quick = timing{
	ping: 15 * time.Second, hello: 15 * time.Second, agree: 10 * time.Second,
	scan: 20 * time.Millisecond, watch: 5 * time.Millisecond, usage: 10 * time.Millisecond,
}

var quiet = slog.New(slog.DiscardHandler)

// way opens a connection between the two sides.
type way func(t testing.TB) (agent, main net.Conn)

// direct is a connection on port 0.
func direct(t testing.TB) (agent, main net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	agent, err = net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	main, err = l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	return agent, main
}

// proxied is one through a reverse proxy, with the upgrade of docs/drive-agent.md.
func proxied(t testing.TB) (agent, main net.Conn) {
	t.Helper()
	got := make(chan net.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", r.Header.Get("Upgrade"))
		w.WriteHeader(http.StatusSwitchingProtocols)
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			close(got)
			return
		}
		_ = conn.SetDeadline(time.Time{})
		got <- rest{conn, buffered.Reader}
	}))
	to, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(httputil.NewSingleHostReverseProxy(to))
	t.Cleanup(func() { proxy.Close(); server.Close() })

	conn, err := net.Dial("tcp", proxy.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "GET /api/v1/drive-agent HTTP/1.1\r\nHost: tapes\r\nConnection: Upgrade\r\nUpgrade: tapeshelf-drive/1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	in := bufio.NewReader(conn)
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("%+v, %v", res, err)
	}
	return rest{conn, in}, <-got
}

// rest is a connection of which a part was read already.
type rest struct {
	net.Conn
	in *bufio.Reader
}

func (r rest) Read(p []byte) (int, error) { return r.in.Read(p) }

// rig has an Agent with one simulated drive.
type rig struct {
	*testing.T
	timing timing
	log    *slog.Logger
	shelf  *fake.Shelf
	real   *fake.Drive
	tape   *fake.Tape
	agent  *Agent
	conn   *Connection
	ends   chan error // of Agent.Serve

	mu     sync.Mutex
	drives []tape.Drive
}

// newRig makes an Agent without a connection. around can put something around the simulated drive.
func newRig(t *testing.T, tm timing, o fake.DriveOptions, capacity int64, around func(tape.Drive) tape.Drive) *rig {
	t.Helper()
	r := &rig{T: t, timing: tm, log: quiet}
	var err error
	r.shelf, err = fake.Open(t.TempDir())
	r.ok(err)
	if o.Serial == "" {
		o.Serial, o.Generation = "HU1", 5
	}
	r.real, err = r.shelf.AddDrive(o)
	r.ok(err)
	r.tape, err = r.shelf.AddTape(fake.TapeOptions{Generation: o.Generation, Capacity: capacity})
	r.ok(err)
	r.ok(r.real.Insert(r.tape))
	var d tape.Drive = r.real
	if around != nil {
		d = around(d)
	}
	r.drives = []tape.Drive{d}
	r.start()
	return r
}

// start is the next process with the drives.
func (r *rig) start() {
	r.agent = NewAgent(AgentOptions{
		Computer: Computer{Name: "pc", Version: "1.2.3", LTFS: "2.4.8.1", Start: "one"}, Log: r.log,
		Drives: func(context.Context) ([]tape.Drive, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return append([]tape.Drive(nil), r.drives...), nil
		},
	})
	r.agent.timing = r.timing
}

// connect joins the two sides. Both end with the test.
func (r *rig) connect(w way) *Connection {
	r.Helper()
	agent, main := w(r.T)
	r.join(agent, main)
	return r.conn
}

func (r *rig) join(agent, main net.Conn) {
	r.Helper()
	ends := make(chan error, 1)
	r.ends = ends
	a := r.agent
	go func() { ends <- a.Serve(agent) }()
	c, err := connect(r.Context(), main, r.log, r.timing)
	r.ok(err)
	r.conn = c
	r.Cleanup(func() {
		c.Close()
		a.Shutdown(context.Background())
	})
}

// drive returns the only drive that can be used.
func (r *rig) drive() tape.Drive {
	r.Helper()
	offers := r.conn.Offers()
	if len(offers) != 1 || offers[0].Drive == nil {
		r.Fatalf("the drives are %+v", offers)
	}
	return offers[0].Drive
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) is(err, want error) {
	r.Helper()
	if !errors.Is(err, want) {
		r.Errorf("%v, want %v", err, want)
	}
}

var names = tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}

// ready loads and formats the tape, beside the connection.
func (r *rig) ready() {
	r.Helper()
	r.ok(r.real.Load(r.Context()))
	r.ok(r.real.Format(r.Context(), names))
}

func (r *rig) mount() tape.Volume {
	r.Helper()
	v, err := r.drive().Mount(r.Context(), tape.ReadWrite)
	r.ok(err)
	return v
}

func (r *rig) spooled() tape.Spooled {
	r.Helper()
	v, ok := tape.As[tape.Spooled](r.mount())
	if !ok {
		r.Fatal("the volume has no spool")
	}
	return v
}

func put(ctx context.Context, v tape.Volume, name string, content []byte) error {
	w, err := v.Create(ctx, name, time.Time{})
	if err != nil {
		return err
	}
	defer w.Abort()
	if n, err := w.Write(content); err != nil {
		return err
	} else if n != len(content) {
		return io.ErrShortWrite
	}
	return w.Close()
}

// onTape returns the names of the files on the tape, with an index.
func (r *rig) onTape() (names []string) {
	r.Helper()
	files, err := r.tape.Files()
	r.ok(err)
	for _, f := range files {
		names = append(names, f.Path)
	}
	return names
}

func withSpool(t *testing.T, size int64) func(tape.Drive) tape.Drive {
	dir := t.TempDir()
	return func(d tape.Drive) tape.Drive {
		return spool.New(d, spool.Options{Dir: dir, Size: size, Least: 1000, Reserve: 1, Log: quiet})
	}
}

// eventually waits for something on a real connection.
func (r *rig) eventually(what string, f func() bool) {
	r.Helper()
	limit := time.After(20 * time.Second)
	for !f() {
		select {
		case <-limit:
			r.Fatalf("it never came to this: %s", what)
		case <-time.After(time.Millisecond):
		}
	}
}
