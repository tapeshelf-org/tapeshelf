package remote

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

// line is a connection in memory, for the fake clock. Writing never waits, as with the buffers of a
// system that are large enough: the windows of the protocol limit what is on the way.
type line struct{ up, down *pipe } // up is from the main program to the agent

// pipe is one direction.
type pipe struct {
	mu      sync.Mutex
	changed *sync.Cond
	data    []byte
	sent    int64 // in all
	err     error // of both sides, when data is empty
	held    bool  // nothing arrives
	unread  bool  // the side that reads has closed the line
	cutAt   int64 // the line breaks after so many bytes, if it is not 0
	rate    float64
	limit   time.Time // for Read
}

var errBroken = errors.New("the cable is broken")

func newLine() *line {
	l := &line{&pipe{}, &pipe{}}
	l.up.changed, l.down.changed = sync.NewCond(&l.up.mu), sync.NewCond(&l.down.mu)
	return l
}

// way is for rig.connect.
func (l *line) way(testing.TB) (agent, main net.Conn) {
	return &end{l: l, in: l.up, out: l.down}, &end{l: l, in: l.down, out: l.up}
}

func (l *line) each(f func(*pipe)) {
	for _, p := range []*pipe{l.up, l.down} {
		p.set(f)
	}
}

func (p *pipe) set(f func(*pipe)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
	p.changed.Broadcast()
}

// hold lets nothing arrive any more, as when a computer sleeps. What was sent arrives later.
func (l *line) hold(on bool) { l.each(func(p *pipe) { p.held = on }) }

// cut ends the line, and both sides notice it at once.
func (l *line) cut() {
	l.each(func(p *pipe) {
		if p.err == nil {
			p.err, p.data, p.held = errBroken, nil, false
		}
	})
}

func (p *pipe) total() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent
}

type end struct {
	l       *line
	in, out *pipe
}

func (e *end) Write(p []byte) (int, error) {
	e.out.mu.Lock()
	n, cut := len(p), false
	if e.out.err != nil && !e.out.held { // a held line hides that the other side has closed it
		e.out.mu.Unlock()
		return 0, errBroken
	}
	if at := e.out.cutAt; at > 0 && e.out.sent+int64(n) > at {
		n, cut = int(at-e.out.sent), true
	}
	e.out.data = append(e.out.data, p[:n]...)
	e.out.sent += int64(n)
	if cut {
		e.out.err = errBroken // after what has arrived
	}
	e.out.changed.Broadcast()
	e.out.mu.Unlock()
	if cut {
		e.l.cut()
		return n, errBroken
	}
	return n, nil
}

func (e *end) Read(p []byte) (int, error) {
	e.in.mu.Lock()
	for e.in.unread || e.in.held || len(e.in.data) == 0 {
		if e.in.unread {
			defer e.in.mu.Unlock()
			return 0, net.ErrClosed
		}
		if !e.in.held && e.in.err != nil {
			defer e.in.mu.Unlock()
			return 0, e.in.err
		}
		if l := e.in.limit; !l.IsZero() && !time.Now().Before(l) {
			e.in.mu.Unlock()
			return 0, os.ErrDeadlineExceeded
		}
		e.in.changed.Wait()
	}
	n := copy(p, e.in.data)
	if e.in.rate > 0 {
		n = min(n, 64<<10)
	}
	e.in.data = e.in.data[n:]
	defer e.in.mu.Unlock()
	if e.in.rate > 0 {
		// Close ends this, as it must with every net.Conn.
		there := time.Now().Add(time.Duration(float64(n) / e.in.rate * float64(time.Second)))
		defer time.AfterFunc(time.Until(there), func() { e.in.set(func(*pipe) {}) }).Stop()
		for !e.in.unread && time.Now().Before(there) {
			e.in.changed.Wait()
		}
		if e.in.unread {
			return 0, net.ErrClosed
		}
	}
	return n, nil
}

func (e *end) Close() error {
	e.in.set(func(p *pipe) { p.unread = true })
	e.l.each(func(p *pipe) {
		if p.err == nil {
			p.err = io.EOF
		}
	})
	return nil
}

func (e *end) SetReadDeadline(t time.Time) error {
	e.in.set(func(p *pipe) { p.limit = t })
	if !t.IsZero() {
		time.AfterFunc(time.Until(t), func() { e.in.set(func(*pipe) {}) })
	}
	return nil
}

func (e *end) SetDeadline(t time.Time) error  { return e.SetReadDeadline(t) }
func (*end) SetWriteDeadline(time.Time) error { return nil }
func (*end) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (*end) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
