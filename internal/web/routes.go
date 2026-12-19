package web

import "net/http"

// Routes returns the handler for the whole application. Every route is
// registered in this file.
func Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}
