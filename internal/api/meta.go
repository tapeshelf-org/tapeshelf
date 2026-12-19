package api

import (
	_ "embed"
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

// healthz is the liveness check of Docker. It never requires authentication.
func (a *API) healthz(*http.Request) (*response, error) {
	return ok(struct {
		OK bool `json:"ok"`
	}{true})
}

// Version is the installed versions in JSON.
type Version struct {
	Version     string  `json:"version"`
	LTFSVersion *string `json:"ltfs_version"`
}

func toVersion(v app.Versions) Version {
	version := Version{Version: v.Tapeshelf}
	if v.LTFS != "" {
		version.LTFSVersion = &v.LTFS
	}
	return version
}

func (a *API) version(*http.Request) (*response, error) {
	return ok(toVersion(a.app.Versions()))
}

//go:embed openapi.yaml
var openAPI []byte

func (a *API) openAPI(*http.Request) (*response, error) {
	return file("application/yaml", openAPI)
}
