package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
)

func withScope(scope access.Scope) access.Caller {
	return access.Caller{Name: "nas-cron", Via: access.ViaToken, Scope: scope, Token: "tok_1"}
}

const tokensURL = "/api/v1/tokens"

func TestTokens(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	c.want(200, `[]`, "GET", tokensURL, "")

	rec := c.call("POST", tokensURL, `{"name":" nas-cron ","scopes":["queue"]}`, "Idempotency-Key", "k")
	var created NewToken
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != 201 {
		t.Fatalf("got %d %s, want a token", rec.Code, rec.Body)
	}
	if created.Name != "nas-cron" || !slices.Equal(created.Scopes, []access.Scope{"read", "queue"}) || created.LastUsedAt != nil {
		t.Errorf("created %+v, want nas-cron with read and queue, not used yet", created)
	}

	// The secret is in no other answer and not in the log.
	for _, rec := range []*httptest.ResponseRecorder{
		c.call("GET", tokensURL, ""),
		c.call("POST", tokensURL, `{"name":"nas-cron","scopes":["queue"]}`, "Idempotency-Key", "k"),
		c.call("POST", tokensURL, `{"name":"nas-cron","scopes":["queue"]}`),
	} {
		if strings.Contains(rec.Body.String(), created.Secret[len(access.TokenPrefix):]) {
			t.Errorf("the answer has the secret: %s", rec.Body)
		}
	}
	if strings.Contains(c.log.String(), created.Secret[len(access.TokenPrefix):]) {
		t.Errorf("the log has the secret: %s", c.log)
	}
	c.wantError(409, "answer_unavailable", "POST", tokensURL, `{"name":" nas-cron ","scopes":["queue"]}`, "Idempotency-Key", "k")
	c.wantError(409, "conflict", "POST", tokensURL, `{"name":"nas-cron","scopes":["read"]}`)

	for body, field := range map[string]string{
		`{"scopes":["read"]}`:                                           "name",
		`{"name":"  ","scopes":["read"]}`:                               "name",
		`{"name":"a\nb","scopes":["read"]}`:                             "name",
		`{"name":"` + strings.Repeat("ł", 101) + `","scopes":["read"]}`: "name",
		`{"name":"a"}`:                             "scopes",
		`{"name":"a","scopes":[]}`:                 "scopes",
		`{"name":"a","scopes":["read","root"]}`:    "scopes",
		`{"name":"a","scopes":["none"]}`:           "scopes",
		`{"name":"a","scopes":[""]}`:               "scopes",
		`{"name":"a","scopes":"read"}`:             "scopes",
		`{"name":"a","scopes":["read"],"admin":1}`: "admin",
	} {
		if details := c.wantError(400, "bad_request", "POST", tokensURL, body); details["field"] != field {
			t.Errorf("%s: details = %v, want the field %s", body, details, field)
		}
	}

	c.want(204, "", "DELETE", tokensURL+"/"+created.ID, "")
	c.wantError(404, "not_found", "DELETE", tokensURL+"/"+created.ID, "")
	c.want(200, `[]`, "GET", tokensURL, "")
}

func TestMe(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	const url = "/api/v1/me"
	c.want(200, `{"user":"mikolaj","via":"proxy","scopes":["read","queue","manage","admin"]}`, "GET", url, "")
	c.caller = withScope(access.Queue)
	c.want(200, `{"user":"nas-cron","via":"token","scopes":["read","queue"]}`, "GET", url, "")
	c.caller = access.Caller{Via: access.ViaOpen, Scope: access.Admin}
	c.want(200, `{"user":"","via":"open","scopes":["read","queue","manage","admin"]}`, "GET", url, "")
}

// The example has a route for every scope. None of these requests is valid or asks
// for something that exists, and the answer does not say so.
func TestScopeIsCheckedFirst(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	requests := map[string]access.Scope{
		"GET " + shelvesURL + "?limit=0":              access.Read,
		"PATCH " + shelvesURL + "/7":                  access.Manage,
		"DELETE " + shelvesURL + "/7?dryrun=true":     access.Manage,
		"POST " + shelvesURL + "/7/sort?dry_run=what": access.Queue,
		"POST " + shelvesURL + "/x/key":               access.Admin,
	}
	for _, has := range access.Scopes {
		c.caller = withScope(has)
		for request, needed := range requests {
			method, url, _ := strings.Cut(request, " ")
			if has.Includes(needed) {
				if rec := c.call(method, url, `{"colour":1}`); rec.Code == 401 || rec.Code == 403 {
					t.Errorf("%s with the scope %s = %d, want it to reach the handler", request, has, rec.Code)
				}
			} else if details := c.wantError(403, "forbidden_scope", method, url, `{"colour":1}`); details["scope"] != string(needed) {
				t.Errorf("%s with the scope %s: details = %v, want the scope %s", request, has, details, needed)
			}
		}
	}
}

func TestWithoutACaller(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	bare := requestid.Middleware(c.api)
	var bodies []string
	for _, request := range []string{
		"GET /api/v1/version", "GET " + tokensURL, "POST " + tokensURL, "DELETE " + tokensURL + "/tok_1",
		"GET /api/v1/no-such-thing", "PUT /api/v1/version",
	} {
		method, url, _ := strings.Cut(request, " ")
		rec := httptest.NewRecorder()
		bare.ServeHTTP(rec, httptest.NewRequest(method, url, nil))
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" || rec.Header().Get("Allow") != "" {
			t.Errorf("%s = %d with the header %v, want 401 with WWW-Authenticate and nothing else", request, rec.Code, rec.Header())
		}
		bodies = append(bodies, strings.ReplaceAll(rec.Body.String(), rec.Header().Get(requestid.Header), ""))
	}
	if len(slices.Compact(bodies)) != 1 {
		t.Errorf("the answers say whether a resource exists: %q", bodies)
	}
	rec := httptest.NewRecorder()
	bare.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Errorf("GET /healthz = %d, want 200", rec.Code)
	}
}

func TestRouteWithoutAScopeRefusesEverybody(t *testing.T) {
	t.Parallel()
	for _, scope := range []access.Scope{"", "root"} {
		c, _ := newExample(t)
		c.api.register([]route{{on: "GET /api/v1/shelves", scope: scope, do: func(*http.Request) (*response, error) {
			t.Error("the handler ran")
			return done()
		}}})
		c.wantError(500, "internal", "GET", shelvesURL, "")
	}
}

func TestIdempotencyKeysBelongToTheirCaller(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	user := access.Caller{Name: "tok_1", Via: access.ViaProxy, Scope: access.Admin}
	open := access.Caller{Via: access.ViaOpen, Scope: access.Admin}
	for _, caller := range []access.Caller{withScope(access.Manage), user, open} {
		c.caller = caller
		for i := range 2 {
			rec := c.call("POST", shelvesURL, `{"name":"A"}`, "Idempotency-Key", "k")
			if replayed := rec.Header().Get("Idempotency-Replayed") != ""; rec.Code != 201 || replayed != (i == 1) {
				t.Errorf("request %d of %s = %d, replayed: %v", i+1, caller.Key(), rec.Code, replayed)
			}
		}
	}
}

// endpoint matches the methods and the path of an endpoint in docs/api.md, such as
// "GET, PUT `/plan`".
var endpoint = regexp.MustCompile("((?:GET|POST|PUT|PATCH|DELETE)(?:, (?:GET|POST|PUT|PATCH|DELETE))*) `(/[^`?]*)[^`]*`")

// documentedScopes returns the scopes in the tables of docs/api.md by the pattern
// of the route.
func documentedScopes(document string) (map[string]access.Scope, error) {
	letters := map[string]access.Scope{"R": access.Read, "Q": access.Queue, "M": access.Manage, "A": access.Admin, "drive": access.Drive, "none": access.None}
	_, tables, _ := strings.Cut(document, "\n## Endpoints\n")
	tables, _, _ = strings.Cut(tables, "\n## ")
	scopes := map[string]access.Scope{}
	column := -1
	for line := range strings.Lines(tables) {
		if !strings.HasPrefix(line, "|") {
			column = -1
			continue
		}
		cells := strings.Split(strings.ReplaceAll(line, `\|`, ""), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if column < 0 {
			if column = slices.Index(cells, "Scope"); column < 0 {
				return nil, fmt.Errorf("the table has no column Scope: %s", line)
			}
			continue
		}
		if strings.HasPrefix(cells[1], "---") {
			continue
		}
		if rest := strings.Trim(endpoint.ReplaceAllString(cells[1], ""), ",; "); rest != "" {
			return nil, fmt.Errorf("%q is not a list of methods with paths", cells[1])
		}
		get, other, two := strings.Cut(cells[column], " / ")
		if !two {
			other = get
		}
		for _, m := range endpoint.FindAllStringSubmatch(cells[1], -1) {
			path := m[2]
			if path != "/healthz" {
				path = "/api/v1" + path
			}
			for _, method := range strings.Split(m[1], ", ") {
				letter := other
				if method == http.MethodGet {
					letter = get
				}
				scope, ok := letters[letter]
				if _, twice := scopes[method+" "+path]; !ok || twice {
					return nil, fmt.Errorf("%s %s is there twice or has the unknown scope %q", method, path, letter)
				}
				scopes[method+" "+path] = scope
			}
		}
	}
	return scopes, nil
}

func TestScopesMatchTheDocument(t *testing.T) {
	t.Parallel()
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	documented, err := documentedScopes(string(document))
	if err != nil {
		t.Fatal(err)
	}
	// One of each kind, so that a change of the tables cannot make this test blind.
	for pattern, want := range map[string]access.Scope{
		"GET /healthz": access.None, "POST /api/v1/scan": access.Queue, "GET /api/v1/scan": access.Read,
		"DELETE /api/v1/places/{id}": access.Manage, "GET /api/v1/collections/{id}/files": access.Read, "GET /api/v1/collections/{id}/snapshots/files": access.Read,
		"POST /api/v1/jobs/{id}/resume": access.Queue, "GET /api/v1/overview": access.Read, "PATCH /api/v1/settings": access.Admin,
	} {
		if documented[pattern] != want {
			t.Errorf("docs/api.md gives %s the scope %q, want %q", pattern, documented[pattern], want)
		}
	}
	if len(documented) < 100 {
		t.Errorf("docs/api.md has only %d endpoints", len(documented))
	}
	newClient(t, app.Versions{}).api.Walk(func(pattern string, scope access.Scope, _ ...any) {
		if documented[pattern] != scope {
			t.Errorf("%s needs the scope %q, but %q in docs/api.md", pattern, scope, documented[pattern])
		}
	})
}

// notRoutes returns the patterns that the tables of docs/api.md have and
// the API does not, in order.
func notRoutes(documented map[string]access.Scope, a *API) []string {
	routes := map[string]bool{}
	a.Walk(func(pattern string, _ access.Scope, _ ...any) { routes[pattern] = true })
	var missing []string
	for pattern := range documented {
		if !routes[pattern] {
			missing = append(missing, pattern)
		}
	}
	slices.Sort(missing)
	return missing
}

// TestScopesMatchTheDocument goes from the routes to docs/api.md. This test goes the
// other way, so that a script never gets an endpoint from the document that does not exist.
func TestEveryDocumentedEndpointExists(t *testing.T) {
	t.Parallel()
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	a := New(slog.New(slog.DiscardHandler), nil, nil)
	documented, err := documentedScopes(string(document))
	if err != nil {
		t.Fatal(err)
	}
	if missing := notRoutes(documented, a); len(missing) > 0 {
		t.Errorf("docs/api.md has endpoints that do not exist: %q", missing)
	}

	// A row with endpoints that do not exist is found.
	row := "\n## Endpoints\n\n| Method and path | Purpose | Scope |\n| --- | --- | --- |\n| GET `/tapes/{id}/colour`; POST `/jobs/{id}/rewind` | | R / Q |\n"
	documented, err = documentedScopes(strings.Replace(string(document), "\n## Endpoints\n", row, 1))
	if err != nil {
		t.Fatal(err)
	}
	if missing, want := notRoutes(documented, a), []string{"GET /api/v1/tapes/{id}/colour", "POST /api/v1/jobs/{id}/rewind"}; !slices.Equal(missing, want) {
		t.Errorf("a row with endpoints that do not exist gives %q, want %q", missing, want)
	}
}

func TestMistakesInTheScopeTableAreFound(t *testing.T) {
	t.Parallel()
	table := func(row string) string {
		return "\n## Endpoints\n\n| Method and path | Purpose | Scope |\n| --- | --- | --- |\n" + row + "\n"
	}
	for row, valid := range map[string]bool{
		"| GET, POST `/a`; DELETE `/a/{id}?x=1\\|2` | | R / M |": true,
		"| GET `/a`, `/b` | | R |":                               false,
		"| GET `/a`, DELETE same | | R |":                        false,
		"| `/a` | | R |":                                         false,
		"| GET `/a` | | |":                                       false,
		"| GET `/a` | | X |":                                     false,
		"| GET `/a`, GET `/a` | | R |":                           false,
	} {
		if _, err := documentedScopes(table(row)); (err == nil) != valid {
			t.Errorf("%s: %v", row, err)
		}
	}
}
