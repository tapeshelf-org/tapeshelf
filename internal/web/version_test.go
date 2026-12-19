package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	tests := []struct {
		versions Versions
		want     string
	}{
		{Versions{Tapeshelf: "1.2.3", LTFS: "2.4.9.0"}, `{"version":"1.2.3","ltfs_version":"2.4.9.0"}`},
		{Versions{Tapeshelf: "1.2.3"}, `{"version":"1.2.3","ltfs_version":null}`},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		Routes(slog.New(slog.DiscardHandler), tt.versions, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/version", nil))
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != tt.want {
			t.Errorf("GET /api/v1/version = %d %s, want 200 %s", rec.Code, got, tt.want)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
	}
}
