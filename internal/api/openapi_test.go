package api

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

func TestDocumentMatchesTheRoutes(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	for _, problem := range c.spec.problems(c.api) {
		t.Error(problem)
	}
	example, _ := newExample(t)
	for _, problem := range example.spec.problems(example.api) {
		t.Errorf("the example: %s", problem)
	}
}

func TestErrorCodesAreDocumented(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	enum := c.spec.at(node{c.spec.doc, "#"}, "components", "schemas", "Error", "properties", "error", "properties", "code", "enum")
	var documented []fault.Code
	for _, code := range enum.value.([]any) {
		documented = append(documented, fault.Code(code.(string)))
	}
	if !slices.Equal(documented, fault.Codes()) {
		t.Errorf("openapi.yaml has the codes %q, want %q", documented, fault.Codes())
	}
	docs, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range fault.Codes() {
		if row := fmt.Sprintf("\n| `%s` | %d |", code, code.Status()); !strings.Contains(string(docs), row) {
			t.Errorf("the table of error codes in docs/api.md has no row %q", row[1:])
		}
	}
}

func TestDeliberateViolationsAreFound(t *testing.T) {
	t.Parallel()
	nothing := func(*http.Request) (*response, error) { return done() }
	// The smallest entry without a mistake.
	const entry = `
paths:
  /api/v1/shelves/{id}/move:
    post:
      operationId: moveShelf
      security: [{ token: [manage] }]
      parameters:
        - { name: id, in: path, required: true, schema: { type: integer } }
        - { $ref: "#/components/parameters/IdempotencyKey" }
      responses:
        "204": { description: Moved. }
        default: { $ref: "#/components/responses/Error" }
`
	const on = "POST /api/v1/shelves/{id}/move"
	tests := []struct {
		name     string
		route    route
		old, new string // a change of entry
		want     string
	}{
		{name: "no mistake", route: route{on: on, scope: access.Manage, do: nothing}},
		{name: "route is not documented", route: route{on: "POST /api/v1/shelves/{id}/paint", scope: access.Manage, do: nothing},
			want: "POST /api/v1/shelves/{id}/paint is not in the OpenAPI document"},
		{name: "documented, but no route", route: route{on: "GET /api/v1/shelves/{id}/move", scope: access.Manage, do: nothing},
			want: on + " is in the OpenAPI document, but is not a route"},
		{name: "path parameter", route: route{on: on, scope: access.Manage, do: nothing}, old: "name: id", new: "name: shelf", want: "path parameters"},
		{name: "no Idempotency-Key", route: route{on: on, scope: access.Manage, do: nothing},
			old: `        - { $ref: "#/components/parameters/IdempotencyKey" }` + "\n", want: "IdempotencyKey"},
		{name: "dry run is not documented", route: route{on: on, scope: access.Manage, do: nothing, dryRun: nothing}, want: "DryRun"},
		{name: "documented dry run does not exist", route: route{on: on, scope: access.Manage, do: nothing},
			old: "      responses:", new: `        - { $ref: "#/components/parameters/DryRun" }` + "\n      responses:", want: "DryRun"},
		{name: "limit without cursor", route: route{on: on, scope: access.Manage, do: nothing},
			old: "      responses:", new: `        - { $ref: "#/components/parameters/Limit" }` + "\n      responses:", want: "Limit and Cursor"},
		{name: "no error response", route: route{on: on, scope: access.Manage, do: nothing},
			old: `        default: { $ref: "#/components/responses/Error" }` + "\n", want: "default response"},
		{name: "another scope than documented", route: route{on: on, scope: access.Queue, do: nothing}, want: `needs the scope "queue", but "manage" in the document`},
		{name: "no scope", route: route{on: on, do: nothing}, want: `needs the scope ""`},
		{name: "scope is not documented", route: route{on: on, scope: access.Manage, do: nothing},
			old: "      security: [{ token: [manage] }]\n", want: `but "none" in the document`},
		{name: "operationId is taken", route: route{on: on, scope: access.Manage, do: nothing}, old: "moveShelf", new: "version", want: "operationId"},
		{name: "reference to nothing", route: route{on: on, scope: access.Manage, do: nothing}, old: "schema: { type: integer }",
			new: `schema: { $ref: "#/components/schemas/Nothing" }`, want: "does not exist"},
		{name: "invalid schema", route: route{on: on, scope: access.Manage, do: nothing}, old: "type: integer", new: "type: whole", want: "/type"},
		{name: "not in snake_case", route: route{on: on, scope: access.Manage, do: nothing}, old: "schema: { type: integer }",
			new: `schema: { type: object, properties: { sizeBytes: {} } }`, want: "sizeBytes is not in snake_case"},
	}
	for _, tt := range tests {
		changed := strings.Replace(entry, tt.old, tt.new, 1)
		if tt.old != "" && changed == entry {
			t.Fatalf("%s: the change does not apply", tt.name)
		}
		spec, err := newContract(openAPI, []byte(changed))
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		a := &API{}
		a.register(append(a.table(), tt.route))
		problems := strings.Join(spec.problems(a), "\n")
		if tt.want == "" && problems != "" || !strings.Contains(problems, tt.want) {
			t.Errorf("%s: found %q, want %q", tt.name, problems, tt.want)
		}
	}
}

func TestDocumentMustBeOpenAPI(t *testing.T) {
	t.Parallel()
	for name, part := range map[string]string{
		"version":                "openapi: 2.0.0",
		"unknown field":          "paths: { /api/v1/version: { get: { response: {} } } }",
		"response without text":  `paths: { /new: { get: { responses: { "200": {} } } } }`,
		"parameter without in":   "components: { parameters: { Limit: { in: null } } }",
		"path without a slash":   "paths: { version: {} }",
		"status that is no text": "paths: { /api/v1/version: { get: { responses: { 2xy: { description: a } } } } }",
	} {
		if _, err := newContract(openAPI, []byte(part)); err == nil {
			t.Errorf("%s: the document is accepted", name)
		}
	}
}

// An answer that differs from the document in any way fails the test that gets it.
func TestAnswersThatDoNotMatchAreFound(t *testing.T) {
	t.Parallel()
	respond := func(status int, contentType, body string) handler {
		return func(*http.Request) (*response, error) {
			return &response{Status: status, ContentType: contentType, Body: []byte(body)}, nil
		}
	}
	const valid = `{"id":1,"name":"A","places":10,"version":1,"created_at":"2026-12-19T08:14:02Z"}`
	with := func(old, new string) string { return strings.Replace(valid, old, new, 1) }
	tests := map[string]struct {
		do   handler
		body string // of the request
		want string
	}{
		"nothing wrong":                     {respond(200, "application/json", valid), `{"version":1}`, ""},
		"unknown field":                     {respond(200, "application/json", with(`"id":1`, `"id":1,"secret":"x"`)), "", "secret"},
		"missing field":                     {respond(200, "application/json", with(`"places":10,`, ``)), "", "places"},
		"wrong type":                        {respond(200, "application/json", with(`"A"`, `null`)), "", "/name"},
		"local time":                        {respond(200, "application/json", with(`02Z`, `02+01:00`)), "", "/created_at"},
		"undocumented status":               {respond(201, "application/json", valid), "", "no response 201"},
		"wrong content type":                {respond(200, "text/plain", valid), "", "text/plain"},
		"no body":                           {respond(200, "", ""), "", "Content-Type"},
		"error without form":                {respond(409, "application/json", `{"error":"conflict"}`), "", "/error"},
		"undocumented field in the request": {respond(200, "application/json", valid), `{"version":1,"colour":"red"}`, "colour"},
	}
	for name, tt := range tests {
		c, _ := newExample(t)
		c.api.register([]route{{on: "PATCH /api/v1/shelves/{id}", scope: access.Manage, do: tt.do}})
		_, err := c.send("PATCH", shelvesURL+"/1", tt.body)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: %v, want an error about %q", name, err, tt.want)
		}
	}
}

func TestEndpointsWithoutATestAreFound(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	c.call("GET", shelvesURL, "")
	c.call("GET", shelvesURL+"?limit=0", "") // an error does not count
	c.call("POST", shelvesURL, "")
	untested := c.spec.untested(c.api)
	if slices.Contains(untested, "GET "+shelvesURL) || !slices.Contains(untested, "POST "+shelvesURL) {
		t.Errorf("untested = %q", untested)
	}
}
