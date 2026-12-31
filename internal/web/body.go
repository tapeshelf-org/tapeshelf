package web

import (
	"io"
	"net/http"
	"time"
)

// bodyWait is how long the next bytes of a body may take.
const bodyWait = time.Minute

// EndSilentBodies lets reading the body of a request fail when nothing has come for a minute. It belongs
// around everything else, because a request that is refused has a body too, for which the server waits. A
// slow body that goes on to come has all the time that it needs. A request without a body, such as one for
// an event stream or for the upgrade of a drive agent, has no limit.
func EndSilentBodies(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			b := &awaitedBody{ReadCloser: r.Body, conn: http.NewResponseController(w)}
			b.wait(time.Now().Add(bodyWait)) // also if h does not read it
			r.Body = b
		}
		h.ServeHTTP(w, r)
	})
}

// awaitedBody is a body with a deadline for the next bytes.
type awaitedBody struct {
	io.ReadCloser
	conn *http.ResponseController
	err  error // what ended it
}

func (b *awaitedBody) Read(p []byte) (n int, err error) {
	if b.err != nil {
		return 0, b.err
	}
	b.wait(time.Now().Add(bodyWait))
	n, b.err = b.ReadCloser.Read(p)
	if b.err == io.EOF {
		// From now on, the server reads to notice that the client has left, which has no limit. After any
		// other error, the deadline stays, so that the server does not wait for the rest either.
		b.wait(time.Time{})
	}
	return n, b.err
}

// wait sets the deadline. The server takes it away before the next request.
func (b *awaitedBody) wait(until time.Time) {
	_ = b.conn.SetReadDeadline(until) // fails only without a connection, in tests
}
