// Package accesstest lets tests and tools use the application without a Gate.
package accesstest

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
)

// Owner is a user whom the reverse proxy has named.
var Owner = access.Caller{Name: "mikolaj", Via: access.ViaProxy, Scope: access.Admin}

// As returns a handler that answers every request as one of caller.
func As(caller access.Caller, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(access.With(r.Context(), caller)))
	})
}
