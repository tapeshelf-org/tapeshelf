package requestid

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

func TestMiddleware(t *testing.T) {
	var inContext string
	h := Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { inContext = From(r.Context()) }))
	seen := map[string]bool{}
	for range 2 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(Header, "from the client")
		h.ServeHTTP(rec, req)
		if !regexp.MustCompile(`^req_[A-Z2-7]{10}$`).MatchString(inContext) {
			t.Errorf("id = %q", inContext)
		}
		if got := rec.Header().Get(Header); got != inContext {
			t.Errorf("the header has the id %q, the context has %q", got, inContext)
		}
		seen[inContext] = true
	}
	if len(seen) != 2 {
		t.Error("two requests got the same id")
	}
	if got := From(t.Context()); got != "" {
		t.Errorf("outside a request, From = %q, want nothing", got)
	}
}
