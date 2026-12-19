package api

import (
	_ "embed"
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

// healthz is the liveness check of Docker. It never requires authentication.
func (a *API) healthz(*http.Request) (*response, error) {
	return ok(struct {
		OK bool `json:"ok"`
	}{true})
}

// Me is the caller in JSON.
type Me struct {
	User   string         `json:"user"`
	Via    access.Via     `json:"via"`
	Scopes []access.Scope `json:"scopes"`
}

func (a *API) me(r *http.Request) (*response, error) {
	caller, err := a.app.Me(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(Me{User: caller.Name, Via: caller.Via, Scopes: caller.Scope.List()})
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
