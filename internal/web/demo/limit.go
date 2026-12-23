package demo

import (
	"io"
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
// trafficPerSecond. The public demo has a limit for the month as well: see Month.
const (
	trafficAtOnce    = 500_000_000
	trafficPerSecond = 500_000
)

// The program sees only the bodies of its answers, and the host bills more than that.
// answerCosts is for the headers and for a new connection with its certificate, and
// packetsPercent for what TCP and TLS add to a body. Both are rather too much than too little.
const (
	answerCosts    = 5_000
	packetsPercent = 6
)

// A refusal costs something too. So only refusalsAtOnce, and then refusalsPerSecond, come at
// once and with a text. Every other one is empty and waits for refusalDelay. Fly.io lets
// only 40 requests in at a time (hard_limit in fly.toml), so that is 10 a second. The delay is
// shorter than what a stop of the server gives to a request.
const (
	refusalsAtOnce    = 50
	refusalsPerSecond = 5
	refusalDelay      = 4 * time.Second
)

// tooBusy is the answer when the traffic is used up. It is short, because it is sent often then.
const tooBusy = "The demo has too many visitors right now. Try again in some minutes."

// robots asks all robots to stay away from every page.
const robots = "User-agent: *\nDisallow: /\n"

// Limited is h with limits for what a request may send, for how many one address may, and for
// what all answers together may. It also answers /robots.txt. It belongs in front of everything
// else. Without a month, there is no limit for a month.
//
// addressHeader names the header that has the address of a visitor. If it is empty, there is no
// limit for one address: only whoever starts the program knows whether a proxy sets the header
// itself, and without a proxy that does, a visitor could write any address into it.
func Limited(h http.Handler, month *Month, addressHeader string) http.Handler {
	var addresses *visitors
	if addressHeader != "" {
		addresses = newVisitors(addressHeader)
	}
	traffic := newBucket(trafficAtOnce, trafficPerSecond)
	refusals := newBucket(refusalsAtOnce, refusalsPerSecond)
	// mayRefuse returns whether there may be a text. If not, it has answered with status.
	mayRefuse := func(w http.ResponseWriter, r *http.Request, status int) bool {
		if refusals.wait() == 0 {
			refusals.take(1)
			return true
		}
		select {
		case <-time.After(refusalDelay):
		case <-r.Context().Done():
		}
		w.WriteHeader(status)
		return false
	}
	return http.HandlerFunc(func(plain http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			// Only with a body: while there is none, the server uses the connection to notice
			// that the client has left. It fails only in tests that have no connection. The
			// server takes the deadline away before the next request.
			http.NewResponseController(plain).SetReadDeadline(time.Now().Add(bodyTime))
			// The pages take what is missing for an empty form, and refuse that like any other.
			r.Body = http.MaxBytesReader(plain, r.Body, maxBody)
		}
		w := &counted{plain, func(n int) {
			traffic.take(float64(n))
			month.count(n)
		}}
		switch {
		case r.URL.Path == "/robots.txt":
			// Always, also when nothing else is answered: a robot may take an error for a
			// permission. The gate behind this would refuse other host names.
			w.count(answerCosts)
			if mayRefuse(w, r, http.StatusServiceUnavailable) {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				io.WriteString(w, robots) // fails only when the client is gone
			}
			return
		case r.URL.Path != "/healthz":
			wait := traffic.wait()
			w.count(answerCosts)
			if until, closed := month.closed(); closed {
				if mayRefuse(w, r, http.StatusServiceUnavailable) {
					sayClosed(w, until)
				}
				return
			}
			if wait > 0 {
				if mayRefuse(w, r, http.StatusServiceUnavailable) {
					w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
					http.Error(w, tooBusy, http.StatusServiceUnavailable)
				}
				return
			}
			if addresses != nil && !addresses.admit(r) {
				w.Header().Set("Retry-After", tooManyWait)
				if mayRefuse(w, r, http.StatusTooManyRequests) {
					http.Error(w, tooMany, http.StatusTooManyRequests)
				}
				return
			}
		case r.Header.Get("X-Forwarded-For") != "":
			// A stranger asks for it, through the proxy of the host, which always adds this
			// header. The host itself asks without it, and would send nobody here without an
			// answer.
			w.count(answerCosts)
			if !mayRefuse(w, r, http.StatusServiceUnavailable) {
				return
			}
		}
		if len(r.RequestURI) > maxURL {
			http.Error(w, "The address is too long.", http.StatusRequestURITooLong)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// bucket is what may still be used of something that comes back with time. It is safe for
// concurrent use.
type bucket struct {
	size, perSecond float64

	mu   sync.Mutex
	left float64 // below 0 after somebody took more than what was left
	at   time.Time
}

func newBucket(size, perSecond float64) *bucket {
	return &bucket{size: size, perSecond: perSecond, left: size, at: time.Now()}
}

// wait returns how long it takes until there is something again, or 0 if there is now.
func (b *bucket) wait() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.left = min(b.size, b.left+now.Sub(b.at).Seconds()*b.perSecond)
	b.at = now
	if b.left > 0 {
		return 0
	}
	return time.Duration((1 - b.left) / b.perSecond * float64(time.Second))
}

func (b *bucket) take(n float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.left -= n
}

// counted counts what is sent, before it is sent.
type counted struct {
	http.ResponseWriter
	count func(n int)
}

func (c *counted) Write(p []byte) (int, error) {
	c.count(len(p) + len(p)*packetsPercent/100)
	return c.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController flush the event stream of the catalogue.
func (c *counted) Unwrap() http.ResponseWriter { return c.ResponseWriter }
