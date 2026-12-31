// Package eventstream answers a request with a stream of server-sent events. The
// stream for the pages (internal/web/sse) and the one for scripts (internal/api)
// differ only in the messages that they make from the events of the bus. Everything
// else is here: continuing after the last event that a client has seen, heartbeats,
// the check of access, slow clients and the end of the server.
package eventstream

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
)

const (
	// heartbeatInterval is shorter than the 30 to 60 seconds after which a proxy
	// closes a quiet connection. app.js and scripts take a stream for dead when they
	// have missed two.
	heartbeatInterval = 25 * time.Second
	// writeTimeout is how long a client may take nothing while the buffers of the
	// connection are full. It is shorter than the 5 seconds that the server waits
	// for its requests when it stops.
	writeTimeout = 4 * time.Second
)

// These events are in every stream besides those of the bus. Their data are {},
// because a client that follows the standard, such as EventSource, drops an event
// without data.
const (
	// Heartbeat comes at once, so that the client knows that it has reached
	// tapeshelf and not the login page of a proxy, and then regularly. Its id is
	// that of the last event that the client needs not see again.
	Heartbeat = "heartbeat"
	// Stale comes first when the bus does not know what the client has missed. The
	// client must load its state again; the events after that follow. It has no id,
	// so a client that loses the connection before that gets it again.
	Stale = "stale"
)

// Message is one server-sent event.
type Message struct {
	ID   uint64 // of the event. A client that connects again continues after it
	Name string // empty for an unnamed message
	Data string
}

// StaleMessage is for a convert that cannot load what it has to send: the client
// then learns that something has changed, and loads its state again.
var StaleMessage = Message{Name: Stale, Data: "{}"}

func heartbeatAfter(id uint64) Message { return Message{ID: id, Name: Heartbeat, Data: "{}"} }

// Streams serves the events of a bus. It is safe for concurrent use.
type Streams struct {
	bus     *events.Bus
	allowed func(context.Context) error
}

// New returns the streams of bus. allowed is app.StillAllowed.
func New(bus *events.Bus, allowed func(context.Context) error) *Streams {
	return &Streams{bus: bus, allowed: allowed}
}

// LastID returns the id of the newest event. Call it before you load a state: a
// stream that continues after this id then has every later change.
func (s *Streams) LastID() uint64 { return s.bus.LastID() }

// Serve answers r with a stream, until the client leaves or is too slow, until it
// may not read any more, or until the server stops. It continues after the header
// Last-Event-ID. Without one, the client is Stale.
//
// convert gets all events that wait, the oldest first and at least one. It returns
// the messages for them, or none if the client needs not know.
func (s *Streams) Serve(w http.ResponseWriter, r *http.Request, convert func(waiting []events.Message) []Message) {
	stop := Stopping(r.Context())
	if stop.Err() != nil {
		// A client that has just lost its stream can be back before the server
		// stops to accept connections.
		http.Error(w, "The server is stopping.", http.StatusServiceUnavailable)
		return
	}

	// Without a header or with nonsense it is 0, which the bus does not know.
	last, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
	newest := s.bus.LastID()
	sub, complete := s.bus.SubscribeAfter(last)
	defer sub.Close()
	first := heartbeatAfter(last)
	if !complete {
		last, first = newest, StaleMessage
	}

	w.Header().Set("Content-Type", "text/event-stream")
	// no-transform asks a proxy not to compress, which would hold messages back, and
	// the second header asks nginx not to collect them.
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	conn := http.NewResponseController(w)
	defer conn.SetWriteDeadline(time.Time{}) // the connection may serve other requests
	send := func(m Message) bool {
		// Without it, a client that is gone without a word would keep this goroutine.
		// It fails only in tests that have no connection.
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		_, err := io.WriteString(w, m.encode())
		return err == nil && conn.Flush() == nil
	}

	if !send(first) {
		return
	}
	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()
	beat := func() bool { return s.allowed(r.Context()) == nil && send(heartbeatAfter(last)) }
	// load calls convert, which can take longer than a client waits for a sign of life. So another
	// goroutine sends the heartbeats meanwhile, and it has ended when load returns: only one of the two
	// ever writes. ok is false if the stream has to end.
	load := func(waiting []events.Message) (messages []Message, ok bool) {
		loaded, ended := make(chan struct{}), make(chan bool, 1)
		go func() {
			for {
				select {
				case <-heartbeat.C:
					if !beat() {
						ended <- false
						return
					}
				case <-loaded:
					ended <- true
					return
				}
			}
		}()
		defer func() { // also if convert panics
			close(loaded)
			ok = <-ended
		}()
		return convert(waiting), true
	}
	for {
		select {
		case m, ok := <-sub.C:
			if !ok {
				return // too slow; the client connects again
			}
			waiting := []events.Message{m}
			for len(sub.C) > 0 { // nobody else receives, so this never waits
				waiting = append(waiting, <-sub.C)
			}
			messages, ok := load(waiting)
			if !ok {
				return
			}
			for _, m := range messages {
				if !send(m) {
					return
				}
			}
			last = waiting[len(waiting)-1].ID
		case <-heartbeat.C:
			if !beat() {
				return
			}
		case <-r.Context().Done():
			return
		case <-stop.Done():
			return
		}
	}
}

// encode returns the message as it is sent. Each line of the data needs its own
// "data:", and a carriage return ends a line too.
func (m Message) encode() string {
	var b strings.Builder
	if m.Name != "" {
		fmt.Fprintf(&b, "event: %s\n", m.Name)
	}
	if m.ID != 0 {
		fmt.Fprintf(&b, "id: %d\n", m.ID)
	}
	if m.Data != "" {
		fmt.Fprintf(&b, "data: %s\n", lines.Replace(m.Data))
	}
	b.WriteString("\n")
	return b.String()
}

var lines = strings.NewReplacer("\r\n", "\ndata: ", "\n", "\ndata: ", "\r", "\ndata: ")

type stopKey struct{}

// WithStop returns a context for the requests of a server, in which streams end
// when stop does. Otherwise a server that stops would wait for them, because it
// lets its requests finish. Other requests notice nothing.
func WithStop(ctx, stop context.Context) context.Context {
	return context.WithValue(ctx, stopKey{}, stop)
}

// Stopping returns the context from WithStop, for another answer that can take very long.
func Stopping(ctx context.Context) context.Context {
	if stop, ok := ctx.Value(stopKey{}).(context.Context); ok {
		return stop
	}
	return context.Background()
}
