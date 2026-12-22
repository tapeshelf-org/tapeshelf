package demo

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Demo mode can be open to the whole internet; docs/public-demo.md describes that. No page
// needs more than this. The pages alone would take a form of 10 MB into memory, and write a
// larger file that comes with one to the disk.
const (
	maxURL   = 8 << 10
	maxBody  = 64 << 10
	bodyTime = 10 * time.Second
)

// A host such as Fly.io bills every byte that leaves it, and has no limit for that. So demo
// mode sends trafficAtOnce, which is enough for some hundred new visitors, and after that
// trafficPerSecond, which is 1.3 TB in a month. docs/public-demo.md says what that costs.
const (
	trafficAtOnce    = 500_000_000
	trafficPerSecond = 500_000
)

// tooBusy is the answer when the traffic is used up. It is short, because it is sent often then.
const tooBusy = "The demo has too many visitors right now. Try again in some minutes."

// Limited is h with limits for what a request may send, and for what all answers together may.
// It belongs in front of everything else.
func Limited(h http.Handler) http.Handler {
	t := &traffic{left: trafficAtOnce, at: time.Now()}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The host asks for /healthz, and would send nobody here without an answer.
		if r.URL.Path != "/healthz" {
			if wait := t.wait(); wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
				http.Error(w, tooBusy, http.StatusServiceUnavailable)
				return
			}
		}
		if len(r.RequestURI) > maxURL {
			http.Error(w, "The address is too long.", http.StatusRequestURITooLong)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			// Only with a body: while there is none, the server uses the connection to notice
			// that the client has left. It fails only in tests that have no connection. The
			// server takes the deadline away before the next request.
			http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTime))
			// The pages take what is missing for an empty form, and refuse that like any other.
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		h.ServeHTTP(&counted{w, t}, r)
	})
}

// traffic is what may still be sent. It is safe for concurrent use.
type traffic struct {
	mu   sync.Mutex
	left float64 // below 0 after an answer that was larger than what was left
	at   time.Time
}

// wait returns how long it takes until something may be sent again, or 0 if it may be now.
func (t *traffic) wait() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	t.left = min(trafficAtOnce, t.left+now.Sub(t.at).Seconds()*trafficPerSecond)
	t.at = now
	if t.left > 0 {
		return 0
	}
	return time.Duration((1 - t.left) / trafficPerSecond * float64(time.Second))
}

func (t *traffic) sent(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.left -= float64(n)
}

// counted takes what is sent from the traffic.
type counted struct {
	http.ResponseWriter
	traffic *traffic
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.traffic.sent(n)
	return n, err
}

// Unwrap lets http.ResponseController flush the event stream of the catalogue.
func (c *counted) Unwrap() http.ResponseWriter { return c.ResponseWriter }
