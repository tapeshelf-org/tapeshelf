package api

import (
	"bytes"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

func TestHealthz(t *testing.T) {
	t.Parallel()
	newClient(t, app.Versions{}).want(200, `{"ok":true}`, "GET", "/healthz", "")
}

func TestVersion(t *testing.T) {
	t.Parallel()
	newClient(t, app.Versions{Tapeshelf: "1.2.3", LTFS: "2.4.9.0"}).
		want(200, `{"version":"1.2.3","ltfs_version":"2.4.9.0"}`, "GET", "/api/v1/version", "")
	newClient(t, app.Versions{Tapeshelf: "1.2.3"}).
		want(200, `{"version":"1.2.3","ltfs_version":null}`, "GET", "/api/v1/version", "")
}

func TestOpenAPI(t *testing.T) {
	t.Parallel()
	rec := newClient(t, app.Versions{}).call("GET", "/api/v1/openapi.yaml", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/yaml" || !bytes.Equal(rec.Body.Bytes(), openAPI) {
		t.Errorf("got %d %s with %d bytes, want the document", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
}
