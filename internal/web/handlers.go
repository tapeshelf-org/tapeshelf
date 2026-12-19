package web

import (
	"io"
	"net/http"
)

// healthz is the liveness check. It never requires authentication.
func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"ok":true}`)
}
