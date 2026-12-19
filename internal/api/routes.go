package api

import "github.com/mikolajmikolajczyk/tapeshelf/internal/access"

// table has every endpoint, in the order of docs/api.md.
func (a *API) table() []route {
	return []route{
		{on: "POST /api/v1/settings/notifications/test", scope: access.Admin, do: a.testNotification},
		{on: "GET /api/v1/tokens", scope: access.Admin, do: a.listTokens},
		{on: "POST /api/v1/tokens", scope: access.Admin, do: a.createToken},
		{on: "DELETE /api/v1/tokens/{id}", scope: access.Admin, do: a.revokeToken},
		{on: "GET /api/v1/me", scope: access.Read, do: a.me},
		{on: "GET /healthz", scope: access.None, do: a.healthz},
		{on: "GET /api/v1/version", scope: access.Read, do: a.version},
		{on: "GET /api/v1/openapi.yaml", scope: access.Read, do: a.openAPI},
	}
}
