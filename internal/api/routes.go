package api

// table has every endpoint, in the order of docs/api.md.
func (a *API) table() []route {
	return []route{
		{on: "GET /healthz", do: a.healthz},
		{on: "GET /api/v1/version", do: a.version},
		{on: "GET /api/v1/openapi.yaml", do: a.openAPI},
	}
}
