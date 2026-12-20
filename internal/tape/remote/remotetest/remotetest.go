// Package remotetest puts a drive into another computer, for the tests of whatever uses drives.
package remotetest

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// Away returns d as the main program has it if d is in another computer, with the real protocol in
// between. The connection is in memory, so it works on the fake clock too. It ends with the test.
func Away(t testing.TB, d tape.Drive) (tape.Drive, *Cable) {
	t.Helper()
	c := &Cable{up: newPipe(), down: newPipe()}
	log := slog.New(slog.DiscardHandler)
	agent := remote.NewAgent(remote.AgentOptions{Log: log, Drives: func(context.Context) ([]tape.Drive, error) { return []tape.Drive{d}, nil }})
	go func() { _ = agent.Serve(&end{in: c.up, out: c.down}) }()
	connection, err := remote.Connect(t.Context(), &end{in: c.down, out: c.up}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		connection.Close()
		agent.Shutdown(context.Background())
	})
	return connection.Offers()[0].Drive, c
}

// Cable joins the two computers.
type Cable struct{ up, down *pipe }

// Bytes is how much has gone through it, in both directions.
func (c *Cable) Bytes() int64 { return c.up.total() + c.down.total() }

// Cut breaks the connection, and both sides notice it at once.
func (c *Cable) Cut() {
	c.up.close()
	c.down.close()
}

// CutAfter does that after so many bytes more from the side of the drive. The last ones arrive.
func (c *Cable) CutAfter(bytes int64) {
	c.down.mu.Lock()
	defer c.down.mu.Unlock()
	c.down.cut, c.down.cutAt = c.Cut, c.down.sent+bytes
}

// pipe is one direction. Writing never waits, as with the buffers of a system that are large enough:
// the windows of the protocol limit what is on the way.
type pipe struct {
	mu      sync.Mutex
	changed *sync.Cond
	data    []byte
	sent    int64
	closed  bool
	limit   time.Time // for Read
	cut     func()    // when sent is cutAt
	cutAt   int64
}

func newPipe() *pipe {
	p := &pipe{}
	p.changed = sync.NewCond(&p.mu)
	return p
}

func (p *pipe) total() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent
}

func (p *pipe) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.changed.Broadcast()
}

// end is the connection of one side.
type end struct{ in, out *pipe }

func (e *end) Write(b []byte) (int, error) {
	p := e.out
	p.mu.Lock()
	n, cut := len(b), func() {}
	if p.closed {
		n = 0
	} else if p.cut != nil && p.sent+int64(n) >= p.cutAt {
		n, cut = int(p.cutAt-p.sent), p.cut
	}
	p.data = append(p.data, b[:n]...)
	p.sent += int64(n)
	p.changed.Broadcast()
	p.mu.Unlock()
	cut()
	if n < len(b) {
		return n, io.ErrClosedPipe
	}
	return n, nil
}

// Read returns what has arrived before it says that the connection has ended.
func (e *end) Read(b []byte) (int, error) {
	p := e.in
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.data) == 0 {
		switch {
		case p.closed:
			return 0, io.EOF
		case !p.limit.IsZero() && !time.Now().Before(p.limit):
			return 0, os.ErrDeadlineExceeded
		}
		p.changed.Wait()
	}
	n := copy(b, p.data)
	if p.data = p.data[n:]; len(p.data) == 0 {
		p.data = nil
	}
	return n, nil
}

func (e *end) Close() error {
	e.in.close()
	e.out.close()
	return nil
}

func (e *end) SetReadDeadline(t time.Time) error {
	e.in.mu.Lock()
	defer e.in.mu.Unlock()
	e.in.limit = t
	e.in.changed.Broadcast()
	if !t.IsZero() {
		time.AfterFunc(time.Until(t), func() {
			e.in.mu.Lock()
			defer e.in.mu.Unlock()
			e.in.changed.Broadcast()
		})
	}
	return nil
}

func (e *end) SetDeadline(t time.Time) error  { return e.SetReadDeadline(t) }
func (*end) SetWriteDeadline(time.Time) error { return nil }
func (*end) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (*end) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
