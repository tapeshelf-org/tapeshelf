package eventstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
)

// server runs a stream of everything on the bus, on the fake clock.
type server struct {
	t       *testing.T
	bus     *events.Bus
	stop    context.CancelFunc
	revoked atomic.Bool   // nobody is allowed any more
	conns   chan net.Conn // to the server
	ended   atomic.Int32  // streams
	load    func()        // is called before a stream makes its messages, if it is not nil
}

func withServer(t *testing.T, test func(s *server)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		stopping, stop := context.WithCancel(t.Context())
		s := &server{t: t, bus: events.New(), stop: stop, conns: make(chan net.Conn)}
		streams := New(s.bus, func(context.Context) error {
			if s.revoked.Load() {
				return errors.New("the token was revoked")
			}
			return nil
		})
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			streams.Serve(w, r, func(waiting []events.Message) []Message {
				if s.load != nil {
					s.load()
				}
				var all []Message
				for _, m := range waiting {
					all = append(all, Message{ID: m.ID, Name: m.Event.Name(), Data: fmt.Sprint(m.Event)})
				}
				return all
			})
			s.ended.Add(1)
		})
		srv := &http.Server{Handler: h, BaseContext: func(net.Listener) context.Context { return WithStop(context.Background(), stopping) }}
		go srv.Serve(listener(s.conns))
		test(s)
		stop()
		close(s.conns)
		srv.Close()
		synctest.Wait()
	})
}

type listener chan net.Conn

func (l listener) Accept() (net.Conn, error) {
	if conn, ok := <-l; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}
func (listener) Close() error   { return nil }
func (listener) Addr() net.Addr { return &net.TCPAddr{} }

// client is one request. Nothing is buffered between it and the server.
type client struct {
	t        *testing.T
	conn     net.Conn
	response *http.Response
	lines    *bufio.Reader
}

func (s *server) connect(lastEventID string) *client {
	s.t.Helper()
	here, there := net.Pipe()
	s.conns <- there
	r := httptest.NewRequest(http.MethodGet, "http://nas/events", nil)
	if lastEventID != "" {
		r.Header.Set("Last-Event-ID", lastEventID)
	}
	if err := r.Write(here); err != nil {
		s.t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(here), r)
	if err != nil {
		s.t.Fatal(err)
	}
	return &client{s.t, here, response, bufio.NewReader(response.Body)}
}

// next returns a message without the empty line at its end, or "end".
func (c *client) next() string {
	c.t.Helper()
	var message string
	for {
		line, err := c.lines.ReadString('\n')
		switch {
		case err == io.EOF:
			return message + "end"
		case err != nil:
			c.t.Fatal(err)
		case line == "\n":
			return message
		}
		message += line
	}
}

func (c *client) expect(want string) {
	c.t.Helper()
	if got := c.next(); got != want {
		c.t.Errorf("the stream has\n%q, want\n%q", got, want)
	}
}

func heartbeatOf(id uint64) string { return fmt.Sprintf("event: heartbeat\nid: %d\ndata: {}\n", id) }

func TestContinuing(t *testing.T) {
	withServer(t, func(s *server) {
		id := s.bus.LastID()
		s.bus.Publish(events.JobUpdated{Job: 57})
		s.bus.Publish(events.QueueChanged{})
		c := s.connect(fmt.Sprint(id))
		defer c.conn.Close()
		for name, want := range map[string]string{
			"Content-Type": "text/event-stream", "Cache-Control": "no-store, no-transform", "X-Accel-Buffering": "no",
		} {
			if got := c.response.Header.Get(name); got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
		}
		c.expect(heartbeatOf(id))
		c.expect(fmt.Sprintf("event: job.updated\nid: %d\ndata: {57}\n", id+1))
		c.expect(fmt.Sprintf("event: queue.changed\nid: %d\ndata: {}\n", id+2))
		s.bus.Publish(events.JobUpdated{Job: 58})
		c.expect(fmt.Sprintf("event: job.updated\nid: %d\ndata: {58}\n", id+3))
	})
}

// The ids are not from this bus, so nobody knows what the client has missed.
func TestStale(t *testing.T) {
	withServer(t, func(s *server) {
		s.bus.Publish(events.QueueChanged{})
		for _, header := range []string{"", "nonsense", "-1", "1"} {
			c := s.connect(header)
			c.expect("event: stale\ndata: {}\n")
			// By now the client has its state. What follows has ids again.
			c.expect(heartbeatOf(s.bus.LastID()))
			c.conn.Close()
		}
	})
}

func TestHeartbeats(t *testing.T) {
	withServer(t, func(s *server) {
		start, id := time.Now(), s.bus.LastID()
		c := s.connect(fmt.Sprint(id))
		c.expect(heartbeatOf(id))
		c.expect(heartbeatOf(id))
		if waited := time.Since(start); waited != heartbeatInterval {
			t.Errorf("the first heartbeat came after %v, want %v", waited, heartbeatInterval)
		}
		s.bus.Publish(events.JobUpdated{Job: 57})
		c.next()
		c.expect(heartbeatOf(id + 1))

		s.revoked.Store(true)
		c.expect("end")
		if waited := time.Since(start); waited != 3*heartbeatInterval {
			t.Errorf("the stream of a revoked token ended after %v, want %v", waited, 3*heartbeatInterval)
		}
	})
}

// A client takes a stream for dead that says nothing for a minute, and what it shows can take
// longer than that to load.
func TestHeartbeatsWhileItLoads(t *testing.T) {
	withServer(t, func(s *server) {
		s.load = func() { time.Sleep(2*heartbeatInterval + time.Second) }
		start, id := time.Now(), s.bus.LastID()
		c := s.connect(fmt.Sprint(id))
		c.expect(heartbeatOf(id))
		s.bus.Publish(events.JobUpdated{Job: 57})
		// Whoever connects again now has not seen the event.
		c.expect(heartbeatOf(id))
		c.expect(heartbeatOf(id))
		if waited := time.Since(start); waited != 2*heartbeatInterval {
			t.Errorf("two heartbeats came within %v, want %v", waited, 2*heartbeatInterval)
		}
		c.expect(fmt.Sprintf("event: job.updated\nid: %d\ndata: {57}\n", id+1))
		c.expect(heartbeatOf(id + 1))

		s.bus.Publish(events.JobUpdated{Job: 58})
		s.revoked.Store(true)
		c.expect("end") // without the message
	})
}

// An error in the code ends one stream, as it does for every other request, and not the program.
func TestPanicWhileItLoads(t *testing.T) {
	withServer(t, func(s *server) {
		s.load = func() { panic(http.ErrAbortHandler) }
		c := s.connect(fmt.Sprint(s.bus.LastID()))
		c.next()
		s.bus.Publish(events.JobUpdated{Job: 57})
		if line, err := c.lines.ReadString('\n'); err == nil {
			t.Errorf("the stream goes on with %q", line)
		}
	})
}

// TestStop stops the streams while the server still accepts connections.
func TestStop(t *testing.T) {
	withServer(t, func(s *server) {
		id := fmt.Sprint(s.bus.LastID())
		c := s.connect(id)
		c.next()
		start := time.Now()
		s.stop()
		c.expect("end")
		if got := s.connect(id).response.StatusCode; got != http.StatusServiceUnavailable {
			t.Errorf("a new stream gets %d, want 503", got)
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("it took %v", waited)
		}
	})
}

// TestSlowClient has clients that take nothing any more.
func TestSlowClient(t *testing.T) {
	withServer(t, func(s *server) {
		id := fmt.Sprint(s.bus.LastID())
		gone, behind := s.connect(id), s.connect(id)
		gone.next()
		behind.next()

		// gone is a computer without power: its connection stays open.
		s.bus.Publish(events.JobUpdated{Job: 57})
		behind.next()
		time.Sleep(writeTimeout)
		synctest.Wait()
		if n := s.ended.Load(); n != 1 {
			t.Errorf("%d streams have ended, want the one whose client takes nothing", n)
		}

		// behind takes the first message and no other, until it has missed too much.
		for range 300 {
			s.bus.Publish(events.JobUpdated{Job: 57})
		}
		synctest.Wait()
		for range 2000 {
			s.bus.Publish(events.JobUpdated{Job: 57})
		}
		received := 0
		for !strings.HasSuffix(behind.next(), "end") {
			received++
		}
		if received == 0 || received >= 2300 {
			t.Errorf("the client got %d of 2300 messages, want some and then the end", received)
		}
	})
}

// Text from outside cannot become a message of its own.
func TestEncode(t *testing.T) {
	for want, m := range map[string]Message{
		"id: 7\ndata: a\ndata: b\ndata: c\ndata: event: x\n\n": {ID: 7, Data: "a\nb\r\nc\revent: x"},
		"event: stale\ndata: {}\n\n":                           StaleMessage,
	} {
		if got := m.encode(); got != want {
			t.Errorf("%+v = %q, want %q", m, got, want)
		}
	}
}
