package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v4"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// published is openapi.yaml.
var published = sync.OnceValues(func() (*contract, error) { return newContract(openAPI) })

// TestMain fails when an endpoint has no test that gets a successful answer from
// it through a client, which compares the answer with openapi.yaml.
func TestMain(m *testing.M) {
	flag.Parse()
	// A time in the zone of the machine by mistake then fails everywhere.
	time.Local = time.FixedZone("CET", 60*60)
	code := m.Run()
	if code == 0 && runsAllTests() {
		spec, err := published()
		if err != nil {
			panic(err)
		}
		a := New(slog.New(slog.DiscardHandler), nil, nil)
		if untested := spec.untested(a); len(untested) > 0 {
			fmt.Fprintf(os.Stderr, "no test gets a successful answer from these endpoints; call them with newClient:\n  %s\n", strings.Join(untested, "\n  "))
			code = 1
		}
	}
	os.Exit(code)
}

func runsAllTests() bool {
	for _, name := range []string{"test.run", "test.skip", "test.list"} {
		if flag.Lookup(name).Value.String() != "" {
			return false
		}
	}
	return true
}

// client calls an API and compares every request and answer with the contract.
// Use it in all tests of handlers.
type client struct {
	t    *testing.T
	api  *API
	spec *contract
	// log is what the API wrote to the log.
	log *strings.Builder
	// storage is the storage directory, with the folders games and games/retro.
	storage string
	store   *store.Store
	// caller sends the requests. It is accesstest.Owner at first.
	caller access.Caller
}

// newClient returns a client for the whole API with an empty catalog.
func newClient(t *testing.T, versions app.Versions) *client {
	spec, err := published()
	if err != nil {
		t.Fatal(err)
	}
	log := &strings.Builder{}
	logger := slog.New(slog.NewTextHandler(log, nil))
	st := storetest.New(t)
	bus := events.New()
	registry, err := drives.Open(t.Context(), logger, st, bus, nil) // without a drive
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(logger, st, registry, nil, versions)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "games", "retro"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.UseCollections(collection.New(st, bus, storage.New(storage.Config{Root: root, Log: logger, Bus: bus})))
	current := openSettings(t, st)
	tapes := library.New(st, bus, current)
	a.UseLibrary(tapes)
	a.UseLabels(printing.New(st, bus, tapes, current))
	a.UseSetup(setuptest.Done(t, st, bus))
	return &client{t: t, api: New(logger, a, bus), spec: spec, log: log, storage: root, store: st, caller: accesstest.Owner}
}

// call sends a request. body may be empty, and headers are names and values.
func (c *client) call(method, url, body string, headers ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	rec, err := c.send(method, url, body, headers...)
	if err != nil {
		c.t.Errorf("%s %s answers %d %s\nwhich is not what the OpenAPI document says: %v", method, url, rec.Code, rec.Body, err)
	}
	return rec
}

// send is call without a test that fails.
func (c *client) send(method, url, body string, headers ...string) (*httptest.ResponseRecorder, error) {
	r := httptest.NewRequestWithContext(c.t.Context(), method, url, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	requestid.Middleware(accesstest.As(c.caller, c.api)).ServeHTTP(rec, r)
	_, pattern := c.api.mux.Handler(r)
	return rec, c.spec.check(pattern, r, body, rec)
}

// want is call for a test that expects a certain answer.
func (c *client) want(status int, answer, method, url, body string, headers ...string) {
	c.t.Helper()
	rec := c.call(method, url, body, headers...)
	if rec.Code != status || rec.Body.String() != answer {
		c.t.Errorf("%s %s %s = %d %s, want %d %s", method, url, body, rec.Code, rec.Body, status, answer)
	}
}

// wantError is call for a test that expects an error. It returns the details.
func (c *client) wantError(status int, code, method, url, body string, headers ...string) map[string]any {
	c.t.Helper()
	rec := c.call(method, url, body, headers...)
	var answer errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != status || string(answer.Error.Code) != code {
		c.t.Errorf("%s %s %s = %d %s, want %d with the code %s", method, url, body, rec.Code, rec.Body, status, code)
	}
	return answer.Error.Details
}

// contract is an OpenAPI document.
type contract struct {
	doc map[string]any

	mu       sync.Mutex // for the rest, because a Compiler is not safe for concurrent use
	compiler *jsonschema.Compiler
	answered map[string]bool // the operations that gave a successful answer
}

const documentURL = "file:///openapi.yaml"

// newContract reads a document from one or more files. Later files add paths and
// components.
func newContract(files ...[]byte) (*contract, error) {
	doc := map[string]any{}
	for _, content := range files {
		var part map[string]any
		if err := yaml.Unmarshal(content, &part); err != nil {
			return nil, err
		}
		merge(doc, part)
	}
	// JSON has the types that the validator expects.
	content, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	c := &contract{doc: value.(map[string]any), compiler: jsonschema.NewCompiler(), answered: map[string]bool{}}
	if err := validateDocument(c.doc); err != nil {
		return nil, err
	}
	refuseUnknownFields(c.doc)
	c.compiler.AssertFormat()
	c.compiler.RegisterFormat(&jsonschema.Format{Name: "date-time", Validate: utcTime})
	return c, c.compiler.AddResource(documentURL, c.doc)
}

func merge(into, from map[string]any) {
	for key, value := range from {
		a, isMap := into[key].(map[string]any)
		b, areMaps := value.(map[string]any)
		if isMap && areMaps {
			merge(a, b)
		} else {
			into[key] = value
		}
	}
}

// validateDocument checks a document against the schema that the OpenAPI
// Initiative publishes at https://spec.openapis.org/oas/3.1/schema/2025-11-23
// (Apache-2.0).
func validateDocument(doc any) error {
	schema, err := openAPISchema()
	if err != nil {
		return err
	}
	return schema.Validate(doc)
}

var openAPISchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	content, err := os.ReadFile("testdata/openapi-3.1-schema.json")
	if err != nil {
		return nil, err
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("file:///schema.json", value); err != nil {
		return nil, err
	}
	return compiler.Compile("file:///schema.json")
})

// refuseUnknownFields makes every schema of an object complete. Clients must
// ignore fields that they do not know, but here one is a mistake.
func refuseUnknownFields(value any) {
	switch value := value.(type) {
	case map[string]any:
		if _, isObject := value["properties"].(map[string]any); isObject && value["additionalProperties"] == nil {
			value["additionalProperties"] = false
		}
		for _, child := range value {
			refuseUnknownFields(child)
		}
	case []any:
		for _, child := range value {
			refuseUnknownFields(child)
		}
	}
}

func utcTime(value any) error {
	if s, ok := value.(string); ok {
		if _, err := time.Parse(time.RFC3339, s); err != nil || !strings.HasSuffix(s, "Z") {
			return errors.New("is not a time in RFC 3339 and UTC")
		}
	}
	return nil
}

// node is a place in the document.
type node struct {
	value   any
	pointer string // the JSON pointer of the place
}

// at goes from a place to the one under keys and follows every $ref on the way. The
// value is nil if there is none.
func (c *contract) at(from node, keys ...string) node {
	for _, key := range append(keys, "") {
		for {
			m, _ := from.value.(map[string]any)
			ref, isRef := m["$ref"].(string)
			if !isRef {
				break
			}
			from = node{c.doc, "#"}
			for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
				from = from.child(part)
			}
		}
		if key != "" {
			from = from.child(key)
		}
	}
	return from
}

func (n node) child(key string) node {
	m, _ := n.value.(map[string]any)
	return node{m[key], n.pointer + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)}
}

// keys returns the names in an object in alphabetical order.
func (n node) keys() []string {
	m, _ := n.value.(map[string]any)
	return slices.Sorted(maps.Keys(m))
}

// operation returns the description of a route.
func (c *contract) operation(pattern string) node {
	method, path, _ := strings.Cut(pattern, " ")
	return c.at(node{c.doc, "#"}, "paths", path, strings.ToLower(method))
}

// scope returns what an operation requires: [{token: [queue]}] is access.Queue.
// Without any entry, the operation is open.
func (c *contract) scope(operation node) access.Scope {
	security := operation.child("security").value
	if security == nil {
		return access.None
	}
	var scopes [][]access.Scope
	content, _ := json.Marshal(security)
	var entries []map[string][]access.Scope
	if json.Unmarshal(content, &entries) == nil {
		for _, entry := range entries {
			scopes = append(scopes, entry["token"])
		}
	}
	if len(scopes) != 1 || len(scopes[0]) != 1 {
		return access.Scope("not one scope of token: " + string(content))
	}
	return scopes[0][0]
}

// parameters returns the parameters of a route as "path id" or "query limit".
func (c *contract) parameters(pattern string) []string {
	_, path, _ := strings.Cut(pattern, " ")
	var names []string
	for _, owner := range []node{c.at(node{c.doc, "#"}, "paths", path), c.operation(pattern)} {
		list, _ := c.at(owner, "parameters").value.([]any)
		for _, parameter := range list {
			p, _ := c.at(node{value: parameter}).value.(map[string]any)
			names = append(names, fmt.Sprint(p["in"], " ", p["name"]))
		}
	}
	return names
}

// operations returns all operations as patterns.
func (c *contract) operations() []string {
	var patterns []string
	paths := c.at(node{c.doc, "#"}, "paths")
	for _, path := range paths.keys() {
		for _, method := range c.at(paths, path).keys() {
			if method != "parameters" && method != "servers" && method != "summary" && method != "description" {
				patterns = append(patterns, strings.ToUpper(method)+" "+path)
			}
		}
	}
	return patterns
}

// check compares a request and its answer with the document.
func (c *contract) check(pattern string, r *http.Request, body string, rec *httptest.ResponseRecorder) error {
	success := rec.Code < 400
	answers := c.operation(pattern).child("responses")
	if pattern == "" {
		// Errors without an endpoint have the same form as all others.
		answers = node{map[string]any{"default": map[string]any{"$ref": "#/components/responses/Error"}}, "#"}
	}
	answer := c.at(answers, strconv.Itoa(rec.Code))
	if answer.value == nil && !success {
		answer = c.at(answers, "default")
	}
	if answer.value == nil {
		return fmt.Errorf("%s has no response %d", pattern, rec.Code)
	}
	if err := c.checkBody(answer, rec.Header().Get("Content-Type"), rec.Body.String()); err != nil {
		return err
	}
	if !success {
		return nil
	}

	// What the API accepts must be in the document too.
	if body != "" {
		request := c.at(c.operation(pattern), "requestBody")
		if err := c.checkBody(request, "application/json", body); err != nil {
			return fmt.Errorf("the request: %w", err)
		}
	}
	for name := range r.URL.Query() {
		if !slices.Contains(c.parameters(pattern), "query "+name) {
			return fmt.Errorf("%s has no parameter %s", pattern, name)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answered[pattern] = true
	return nil
}

// compile returns the schema at a place in the document.
func (c *contract) compile(pointer string) (*jsonschema.Schema, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.compiler.Compile(documentURL + pointer)
}

// checkBody compares a body with a response or a request in the document.
func (c *contract) checkBody(description node, contentType, body string) error {
	types := c.at(description, "content")
	if types.value == nil {
		if body != "" || contentType != "" {
			return fmt.Errorf("there is a body of the type %q, but %s has none", contentType, description.pointer)
		}
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return fmt.Errorf("Content-Type %q: %w", contentType, err)
	}
	media := c.at(types, mediaType)
	if media.value == nil {
		return fmt.Errorf("%s has no content of the type %s", description.pointer, mediaType)
	}
	if mediaType != "application/json" {
		return nil
	}
	schema, err := c.compile(media.child("schema").pointer)
	if err != nil {
		return err
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(body))
	if err != nil {
		return err
	}
	return schema.Validate(value)
}

func (c *contract) untested(a *API) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var untested []string
	for _, rt := range a.routes {
		if !c.answered[rt.on] {
			untested = append(untested, rt.on)
		}
	}
	return untested
}

var (
	wildcard  = regexp.MustCompile(`\{([^}]*)\}`)
	snakeCase = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
)

// problems returns every difference between the document and the routes, and
// every rule for all endpoints that the document breaks.
func (c *contract) problems(a *API) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	operations := c.operations()
	ids := map[string]string{}
	routes := map[string]bool{}
	for _, rt := range a.routes {
		routes[rt.on] = true
		if !slices.Contains(operations, rt.on) {
			report("%s is not in the OpenAPI document", rt.on)
			continue
		}
		method, path, _ := strings.Cut(rt.on, " ")
		parameters := c.parameters(rt.on)
		has := func(parameter string) bool { return slices.Contains(parameters, parameter) }

		var inPath []string
		for _, m := range wildcard.FindAllStringSubmatch(path, -1) {
			inPath = append(inPath, "path "+m[1])
		}
		documented := slices.DeleteFunc(slices.Clone(parameters), func(p string) bool { return !strings.HasPrefix(p, "path ") })
		slices.Sort(inPath)
		slices.Sort(documented)
		if !slices.Equal(inPath, documented) {
			report("%s has the path parameters %q in the document", rt.on, documented)
		}
		if has("header Idempotency-Key") != (method == http.MethodPost) {
			report("%s: every POST, and nothing else, has the parameter IdempotencyKey", rt.on)
		}
		if has("query dry_run") != (rt.dryRun != nil) {
			report("%s: a route with dryRun, and no other, has the parameter DryRun", rt.on)
		}
		// The months of photos come in pages only because one request does not count everything.
		// Each page can have every month, so a limit would mean nothing.
		if has("query limit") != has("query cursor") && rt.on != "GET /api/v1/collections/{id}/photos/months" {
			report("%s: a list in pages has both parameters, Limit and Cursor", rt.on)
		}

		operation := c.operation(rt.on)
		if documented := c.scope(operation); documented != rt.scope {
			report("%s needs the scope %q, but %q in the document", rt.on, rt.scope, documented)
		}
		if fallback, _ := c.at(operation, "responses").child("default").value.(map[string]any); fallback["$ref"] != "#/components/responses/Error" {
			report("%s: the default response is not Error", rt.on)
		}
		id, _ := operation.child("operationId").value.(string)
		if other, taken := ids[id]; id == "" || taken {
			report("%s: the operationId %q is missing or also that of %q", rt.on, id, other)
		}
		ids[id] = rt.on
	}
	for _, operation := range operations {
		if !routes[operation] {
			report("%s is in the OpenAPI document, but is not a route", operation)
		}
	}
	return append(problems, c.schemaProblems(node{c.doc, "#"})...)
}

// schemaProblems looks for references to nothing, schemas that are not valid and
// names that are not in snake_case.
func (c *contract) schemaProblems(n node) []string {
	var problems []string
	switch value := n.value.(type) {
	case map[string]any:
		if _, isRef := value["$ref"].(string); isRef && c.at(n).value == nil {
			return []string{fmt.Sprintf("%s refers to %s, which does not exist", n.pointer, value["$ref"])}
		}
		for _, key := range n.keys() {
			child := n.child(key)
			// { description: One, or two. } is two entries in YAML.
			if child.value == nil && strings.Contains(key, " ") {
				problems = append(problems, fmt.Sprintf("%s: %q is an entry of its own; put a text with a comma in quotes", n.pointer, key))
			}
			if key == "schema" || strings.HasSuffix(n.pointer, "/components/schemas") {
				if _, err := c.compile(child.pointer); err != nil {
					problems = append(problems, err.Error())
				}
			}
			if key == "properties" {
				for _, name := range child.keys() {
					if !snakeCase.MatchString(name) {
						problems = append(problems, fmt.Sprintf("%s: %s is not in snake_case", child.pointer, name))
					}
				}
			}
			problems = append(problems, c.schemaProblems(child)...)
		}
	case []any:
		for i, entry := range value {
			problems = append(problems, c.schemaProblems(node{entry, n.pointer + "/" + strconv.Itoa(i)})...)
		}
	}
	return problems
}
