package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const shelvesURL = "/api/v1/shelves"

// addShelves creates shelves with the ids 1 to n.
func addShelves(c *client, n int) {
	c.t.Helper()
	for i := range n {
		if rec := c.call("POST", shelvesURL, fmt.Sprintf(`{"name":"Shelf %d"}`, i+1)); rec.Code != http.StatusCreated {
			c.t.Fatalf("cannot create a shelf: %s", rec.Body)
		}
	}
}

type shelfPage struct {
	Items      []Shelf `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (c *client) list(query string) shelfPage {
	c.t.Helper()
	rec := c.call("GET", shelvesURL+query, "")
	var page shelfPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK {
		c.t.Fatalf("GET %s%s = %d %s", shelvesURL, query, rec.Code, rec.Body)
	}
	return page
}

func TestBodies(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	tests := []struct {
		name, body, field, message string
	}{
		{"unknown field", `{"name":"A","colour":"red"}`, "colour", "colour is not a field of this request."},
		{"wrong type", `{"name":"A","places":"ten"}`, "places", "places has the wrong type (string)."},
		{"fraction", `{"name":"A","places":1.5}`, "places", "places has the wrong type (number 1.5)."},
		{"refused by the domain", `{}`, "name", "name must not be empty."},
		{"empty body", ``, "name", "name must not be empty."},
		{"not JSON", `name=A`, "", "The body must be a JSON object."},
		{"null", `null`, "", "The body must be a JSON object."},
		{"list", `[]`, "", "The body must be a JSON object."},
		{"cut short", `{"name":"A"`, "", "The body is not valid JSON."},
		{"syntax error", `{"name":}`, "", "The body is not valid JSON."},
		{"two objects", `{"name":"A"}{"name":"B"}`, "", "The body must be a single JSON object."},
		{"too large", `{"name":"` + strings.Repeat("A", maxBody) + `"}`, "", "The body of the request is larger than 1048576 bytes."},
	}
	for _, tt := range tests {
		rec := c.call("POST", shelvesURL, tt.body)
		var answer errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		field, _ := answer.Error.Details["field"].(string)
		if rec.Code != 400 || answer.Error.Code != fault.BadRequest || field != tt.field || answer.Error.Message != tt.message {
			t.Errorf("%s: %d %s, want 400 with the field %q and the message %q", tt.name, rec.Code, rec.Body, tt.field, tt.message)
		}
	}
	if found := c.list("").Items; len(found) != 0 {
		t.Errorf("a refused request created %v", found)
	}
}

func TestErrorEnvelope(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	rec := c.call("PATCH", shelvesURL+"/7", `{"version":1}`)
	id := rec.Header().Get(requestid.Header)
	want := `{"error":{"code":"not_found","message":"There is no shelf 7.","details":{},"request_id":"` + id + `"}}`
	if rec.Code != 404 || id == "" || rec.Body.String() != want {
		t.Errorf("got %d %s, want 404 %s", rec.Code, rec.Body, want)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if c.log.Len() != 0 {
		t.Errorf("a mistake of the client is in the log: %s", c.log)
	}
}

func TestInternalErrorsAreOnlyInTheLog(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		sort   func(context.Context) error
		status int
		code   string
		log    []string
	}{
		"unknown error": {func(context.Context) error { return fmt.Errorf("read /data/hidden: %w", sql.ErrNoRows) },
			500, "internal", []string{"level=ERROR", "/data/hidden"}},
		"panic": {func(context.Context) error { panic("read /data/hidden") },
			500, "internal", []string{"level=ERROR", "/data/hidden", "example_test.go"}},
		"cause of a known error": {func(context.Context) error { return fmt.Errorf("open /data/hidden: %w", tape.ErrBusy) },
			409, "drive_busy", []string{"level=WARN", "/data/hidden"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, sh := newExample(t)
			sh.sort = tt.sort
			rec := c.call("POST", shelvesURL+"/1/sort", "")
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), `"code":"`+tt.code+`"`) || strings.Contains(rec.Body.String(), "hidden") {
				t.Errorf("got %d %s, want %d %s without the error", rec.Code, rec.Body, tt.status, tt.code)
			}
			for _, part := range append(tt.log, "request_id="+rec.Header().Get(requestid.Header), "path=/api/v1/shelves/1/sort") {
				if !strings.Contains(c.log.String(), part) {
					t.Errorf("the log does not contain %q: %s", part, c.log)
				}
			}
		})
	}
}

func TestHandlerWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	c.api.register([]route{{on: "GET /api/v1/shelves", scope: access.Read, do: func(*http.Request) (*response, error) { return nil, nil }}})
	c.wantError(500, "internal", "GET", shelvesURL, "")
}

func TestNothingIsLoggedWhenTheClientIsGone(t *testing.T) {
	t.Parallel()
	c, sh := newExample(t)
	sh.sort = func(ctx context.Context) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	accesstest.As(c.caller, c.api).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", shelvesURL+"/1/sort", nil))
	if c.log.Len() != 0 {
		t.Errorf("logged %s", c.log)
	}
}

func TestRequestsWithoutAnEndpoint(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	c.wantError(404, "not_found", "GET", "/api/v1/no-such-thing", "")
	c.wantError(404, "not_found", "GET", "/api/v2/shelves", "")
	c.wantError(404, "not_found", "PATCH", shelvesURL+"/first", `{"version":1}`)
	c.wantError(405, "method_not_allowed", "PUT", shelvesURL, "")
	if got := c.call("PUT", shelvesURL, "").Header().Get("Allow"); got != "GET, HEAD, POST" {
		t.Errorf("Allow = %q, want GET, HEAD, POST", got)
	}
}

func TestPages(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	c.want(200, `{"items":[],"next_cursor":null}`, "GET", shelvesURL, "")

	addShelves(c, 5)
	var ids []int64
	query := "?limit=2"
	for range 3 {
		page := c.list(query)
		for _, sh := range page.Items {
			ids = append(ids, sh.ID)
		}
		if page.NextCursor == nil {
			query = ""
			break
		}
		query = "?limit=2&cursor=" + *page.NextCursor
	}
	if fmt.Sprint(ids) != "[1 2 3 4 5]" || query != "" {
		t.Errorf("three pages had %v, and the query for a fourth is %q", ids, query)
	}
	if page := c.list("?limit=5"); len(page.Items) != 5 || page.NextCursor != nil {
		t.Errorf("a page that is exactly full has %d entries and the cursor %v, want 5 and none", len(page.Items), page.NextCursor)
	}
	if page := c.list("?limit=1000"); len(page.Items) != 5 {
		t.Errorf("the largest limit returns %d entries, want 5", len(page.Items))
	}
	for query, field := range map[string]string{
		"?limit=0": "limit", "?limit=-1": "limit", "?limit=1001": "limit", "?limit=ten": "limit", "?limit=": "limit",
		"?cursor=abc": "cursor",
	} {
		if details := c.wantError(400, "bad_request", "GET", shelvesURL+query, ""); details["field"] != field {
			t.Errorf("%s: details = %v, want the field %s", query, details, field)
		}
	}
}

func TestStaleChange(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	addShelves(c, 1)
	url := shelvesURL + "/1"
	if rec := c.call("PATCH", url, `{"version":1,"places":12}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"name":"Shelf 1","places":12,"version":2`) {
		t.Errorf("the first change = %d %s, want only the places and the version changed", rec.Code, rec.Body)
	}
	if details := c.wantError(409, "conflict", "PATCH", url, `{"version":1,"places":14}`); details["version"] != 2.0 {
		t.Errorf("details = %v, want the current version", details)
	}
	if details := c.wantError(400, "bad_request", "PATCH", url, `{"places":14}`); details["field"] != "version" {
		t.Errorf("details = %v, want the field version", details)
	}
	if got := c.list("").Items[0]; got.Places != 12 || got.Version != 2 {
		t.Errorf("a refused change was stored: %+v", got)
	}
}

// With the check outside the transaction, several of them would win.
func TestSimultaneousChanges(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	addShelves(c, 1)
	const clients = 20
	codes := make(chan int)
	for i := range clients {
		go func() {
			codes <- c.call("PATCH", shelvesURL+"/1", fmt.Sprintf(`{"version":1,"places":%d}`, i+1)).Code
		}()
	}
	count := map[int]int{}
	for range clients {
		count[<-codes]++
	}
	if count[200] != 1 || count[409] != clients-1 {
		t.Errorf("status codes: %v, want one 200 and %d times 409", count, clients-1)
	}
	if got := c.list("").Items[0].Version; got != 2 {
		t.Errorf("version = %d, want 2", got)
	}
}

func TestIdempotencyKey(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	const key = "Idempotency-Key"
	first := c.call("POST", shelvesURL, `{"name":"A"}`, key, "k1")
	again := c.call("POST", shelvesURL, `{"name":"A"}`, key, "k1")
	if again.Code != 201 || again.Body.String() != first.Body.String() || again.Header().Get("Content-Type") != "application/json" {
		t.Errorf("the repeated request got %d %s, want %s", again.Code, again.Body, first.Body)
	}
	if first.Header().Get("Idempotency-Replayed") != "" || again.Header().Get("Idempotency-Replayed") != "true" {
		t.Error("only the repeated answer must have the header Idempotency-Replayed")
	}

	c.wantError(422, "idempotency_key_reused", "POST", shelvesURL, `{"name":"B"}`, key, "k1")
	c.wantError(422, "idempotency_key_reused", "POST", shelvesURL+"/1/sort", `{"name":"A"}`, key, "k1")
	c.wantError(400, "bad_request", "POST", shelvesURL, `{"name":"A"}`, key, "")
	c.wantError(400, "bad_request", "POST", shelvesURL, `{"name":"A"}`, key, strings.Repeat("k", 256))
	c.wantError(400, "bad_request", "POST", shelvesURL, `{"name":"A"}`, key, "k1", key, "k2")

	// A refused request frees its key.
	c.wantError(400, "bad_request", "POST", shelvesURL, `{"name":""}`, key, "k3")
	c.call("POST", shelvesURL, `{"name":"B"}`, key, "k3")
	// Without a key, every request counts.
	c.call("POST", shelvesURL, `{"name":"B"}`)
	if got := len(c.list("").Items); got != 3 {
		t.Errorf("there are %d shelves, want 3", got)
	}
}

func TestIdempotencyKeyAfterAnInternalError(t *testing.T) {
	t.Parallel()
	c, sh := newExample(t)
	runs := 0
	sh.sort = func(context.Context) error { runs++; return errors.New("disk full") }
	first := c.call("POST", shelvesURL+"/1/sort", "", "Idempotency-Key", "k")
	again := c.call("POST", shelvesURL+"/1/sort", "", "Idempotency-Key", "k")
	// The request id in the body is still the one in the log.
	if runs != 1 || first.Code != 500 || again.Body.String() != first.Body.String() {
		t.Errorf("after %d runs: %s, then %s; want one run and the same answer twice", runs, first.Body, again.Body)
	}
}

func TestSecretIsNotReplayed(t *testing.T) {
	t.Parallel()
	c, _ := newExample(t)
	c.want(201, `{"secret":"ts_secret"}`, "POST", shelvesURL+"/1/key", "", "Idempotency-Key", "k")
	c.wantError(409, "answer_unavailable", "POST", shelvesURL+"/1/key", "", "Idempotency-Key", "k")
}

func TestDryRun(t *testing.T) {
	t.Parallel()
	c, sh := newExample(t)
	sorted := 0
	sh.sort = func(context.Context) error { sorted++; return nil }
	url := shelvesURL + "/1/sort"
	key := []string{"Idempotency-Key", "k"}

	c.want(200, `{"moves":3}`, "POST", url+"?dry_run=true", "", key...)
	for _, query := range []string{"?dry_run=yes", "?dry_run=", "?dryrun=true", "?dry_run=true;", "?dry_run=true%2"} {
		c.wantError(400, "bad_request", "POST", url+query, "", key...)
	}
	if sorted != 0 {
		t.Errorf("the shelf was sorted %d times without a request for it", sorted)
	}
	// None of them used up the key.
	c.want(202, sampleJob, "POST", url, "", key...)
	c.want(202, sampleJob, "POST", url+"?dry_run=false", "")

	// An endpoint without a dry run must not carry out the request instead.
	addShelves(c, 1)
	c.wantError(400, "bad_request", "DELETE", shelvesURL+"/1?dry_run=true", "")
	if got := len(c.list("").Items); got != 1 || sorted != 2 {
		t.Errorf("there are %d shelves, sorted %d times, want 1 and 2", got, sorted)
	}
	c.want(204, "", "DELETE", shelvesURL+"/1", "")
}
