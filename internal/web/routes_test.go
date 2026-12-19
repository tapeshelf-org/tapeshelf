package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func request(method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	Routes().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	rec := request(http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got := rec.Body.String(); got != `{"ok":true}` {
		t.Errorf("body = %q, want {\"ok\":true}", got)
	}
}

func TestIndex(t *testing.T) {
	rec := request(http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html; charset=utf-8", got)
	}
	if !strings.Contains(rec.Body.String(), "<h1>tapeshelf</h1>") {
		t.Errorf("body does not contain the heading:\n%s", rec.Body)
	}
}

func TestUnmatchedRequests(t *testing.T) {
	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/no-such-page", http.StatusNotFound},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		if got := request(tt.method, tt.path).Code; got != tt.want {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.path, got, tt.want)
		}
	}
}
