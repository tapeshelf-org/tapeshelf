// Package requestid gives every HTTP request an id, which connects an answer
// with the lines about it in the log.
package requestid

import (
	"context"
	"crypto/rand"
	"net/http"
)

// Header is the header of the response that carries the id.
const Header = "X-Request-Id"

type key struct{}

// Middleware gives every request that reaches next an id, such as
// "req_4KXQ2M7ZPA". It ignores an id that the client sends, because that could
// be anything.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := "req_" + rand.Text()[:10]
		w.Header().Set(Header, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, id)))
	})
}

// From returns the id of the request to which ctx belongs, or "" if it does not
// belong to one.
func From(ctx context.Context) string {
	id, _ := ctx.Value(key{}).(string)
	return id
}
