package demo

import (
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func server() http.Handler {
	return accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), true))
}

func ask(h http.Handler, method, url string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, nil)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestJobs(t *testing.T) {
	rec := ask(server(), "GET", URL(fixture.Everyday, routes.Jobs()))
	body := rec.Body.String()
	for _, want := range []string{"PS5: 2 new items → Vol. 3", "job #57 · T008", copy.DemoData} {
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("status %d, and the page does not have %q", rec.Code, want)
		}
	}
	golden.Check(t, "jobs", templ.Raw(dropStream.ReplaceAllString(body, "")))
}

var (
	// local is any attribute with an address on this server.
	local = regexp.MustCompile(` ([\w:-]+)="(/[^"]*)"`)
	// plain is a form that works without a script.
	plain  = regexp.MustCompile(`method="post" action="([^"]+)"`)
	button = regexp.MustCompile(`hx-action="([^"]+)" hx-method="(\w+)" hx-target="#([\w-]+)"`)
)

var (
	// ofFiles is a page about files, and oneOf what differs between addresses of one kind:
	// the collection or the tape, and the values.
	ofFiles = regexp.MustCompile(`/(files|files/tape|restore)\?`)
	oneOf   = regexp.MustCompile(`=[^&]*|/[^/]+/files\?`)
)

// mostAlike is how many pages about files of one kind the next test opens. It opens the
// first page of every collection and every tape in any case.
const mostAlike = 4

// TestEveryLinkStaysInItsScenario opens every page that has a fixed address, and
// everything to which the pages lead. It also presses every button.
func TestEveryLinkStaysInItsScenario(t *testing.T) {
	h := server()
	for _, s := range fixture.Scenarios {
		seen, alike := map[string]bool{}, map[string]int{}
		var pages []string
		visit := func(url string) {
			if seen[url] {
				return
			}
			seen[url] = true
			// A collection has thousands of folders and files with a page each, and all of
			// these pages are alike. Some of each kind stand for the others.
			if ofFiles.MatchString(url) {
				kind := oneOf.ReplaceAllString(url, "=")
				if alike[kind]++; alike[kind] > mostAlike {
					return
				}
			}
			pages = append(pages, url)
		}
		web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: fixture.Open(s)}).Walk(func(pattern string, _ access.Scope, _ ...any) {
			if path, isPage := strings.CutPrefix(pattern, "GET "); isPage && !strings.Contains(path, "{") {
				visit(URL(s, path))
			}
		})
		visit(URL(s, routes.Overview()))
		visit(URL(s, routes.DevUI()))
		buttons := 0
		for len(pages) > 0 {
			url := pages[0]
			pages = pages[1:]
			if strings.HasPrefix(url, URL(s, routes.Events())) || strings.HasPrefix(url, URL(s, "/events")) {
				continue // it never ends
			}
			rec := ask(h, "GET", url)
			if rec.Code != http.StatusOK {
				t.Errorf("%s: status %d", url, rec.Code)
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
				continue
			}
			body := rec.Body.String()
			if strings.Contains(body, "<html") && strings.Count(body, copy.DemoData) != 1 {
				t.Errorf("%s does not say that this is demo data", url)
			}
			plainForms := map[string]bool{}
			for _, m := range plain.FindAllStringSubmatch(body, -1) {
				plainForms[m[1]] = true
			}
			for _, m := range local.FindAllStringSubmatch(body, -1) {
				address := html.UnescapeString(m[2])
				switch {
				case m[1] == "value": // a folder on the NAS, in a form
				case m[1] == "action" && plainForms[m[2]]:
					rec := ask(h, "POST", address)
					refused := rec.Code == http.StatusConflict && strings.Contains(rec.Body.String(), fixture.Refused().Error())
					file := strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment")
					if !strings.HasPrefix(address, URL(s, "/")) || !refused && !file {
						t.Errorf("%s: the form to %s answers %d, want a file or that nothing happens", url, address, rec.Code)
					}
				case m[1] == "hx-action" || m[1] == "hx-post" || m[1] == "hx-put" || m[1] == "hx-patch" || m[1] == "hx-delete":
					if !strings.HasPrefix(address, URL(s, "/")) {
						t.Errorf("%s: the action %s leads out of the scenario", url, address)
					}
				case strings.Contains(url, "cursor=") && strings.Contains(address, "cursor="):
					// The second page of a list stands for all that follow.
				case strings.HasPrefix(address, URL(s, "/")):
					visit(address)
				case !strings.HasPrefix(address, root):
					t.Errorf("%s: %s=%q leads out of demo mode. Add the attribute to link in rewrite.go", url, m[1], address)
				default:
					if got := ask(h, "GET", address).Code; got != http.StatusOK {
						t.Errorf("%s: the link %s to another scenario answers %d", url, address, got)
					}
				}
			}
			if strings.HasPrefix(url, URL(s, "/dev/")) {
				continue // the catalogue shows buttons that really do something, to itself
			}
			for _, m := range button.FindAllStringSubmatch(body, -1) {
				if m[2] == "get" {
					continue
				}
				buttons++
				if strings.Contains(m[1], routes.CollectionPreview()) || strings.HasSuffix(m[1], "/items") { // it only computes something
					if rec := ask(h, "POST", m[1], "HX-Request", "true"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="`+m[3]+`"`) {
						t.Errorf("%s: %s answers %d %s, want %s", url, m[1], rec.Code, rec.Body, m[3])
					}
					continue
				}
				rec := ask(h, strings.ToUpper(m[2]), html.UnescapeString(m[1]), "HX-Request", "true", "HX-Target", "section#"+m[3])
				if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), fixture.Refused().Error()) || !strings.Contains(rec.Body.String(), `hx-target="#`+m[3]) {
					t.Errorf("%s: %s %s answers %d %s, want that nothing happens, next to %s", url, m[2], m[1], rec.Code, rec.Body, m[3])
				}
			}
		}
		if buttons == 0 {
			t.Errorf("%s has no button", s)
		}
	}
}

func TestOtherAddresses(t *testing.T) {
	h := server()
	for _, tt := range []struct {
		method, url string
		status      int
		location    string
		body        string
	}{
		{"GET", "/", 302, "/demo/everyday/", ""},
		{"GET", "/jobs/history?after=a%2Bb", 302, "/demo/everyday/jobs/history?after=a%2Bb", ""},
		{"GET", "/demo/holiday/jobs", 302, "/demo/everyday/demo/holiday/jobs", ""},
		{"GET", "/demo/migration/no-such-page", 404, "", copy.DemoData},
		{"POST", "/jobs/57/pause", 409, "", fixture.Refused().Error()},
		{"GET", "/healthz", 200, "", `{"ok":true}`},
		{"GET", "/api/v1/tapes", 404, "", copy.DemoNoAPI},
		{"POST", "/api/v1/jobs/57/pause", 404, "", `"code":"not_found"`},
		{"GET", "/demo/everyday/dev/drive", 404, "", ""},
	} {
		rec := ask(h, tt.method, tt.url)
		if rec.Code != tt.status || rec.Header().Get("Location") != tt.location || !strings.Contains(rec.Body.String(), tt.body) {
			t.Errorf("%s %s: %d to %q: %s", tt.method, tt.url, rec.Code, rec.Header().Get("Location"), rec.Body)
		}
	}
	if rec := ask(accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false)), "GET", URL(fixture.Everyday, routes.DevUI())); rec.Code != 404 {
		t.Errorf("without the catalogue, its page answers %d", rec.Code)
	}
}

// Nothing is there for somebody whom the gate has not let in.
func TestNobodyGetsInWithoutAccess(t *testing.T) {
	bare := New(slog.New(slog.DiscardHandler), true)
	for _, url := range []string{URL(fixture.Everyday, routes.Jobs()), URL(fixture.Migration, "/no-such-page"), "/api/v1/tapes"} {
		if rec := ask(bare, "GET", url); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" || strings.Contains(rec.Body.String(), "PS5") {
			t.Errorf("%s: %d %s", url, rec.Code, rec.Body)
		}
	}
}

func TestRewriter(t *testing.T) {
	for _, tt := range []struct{ kind, from, want string }{
		{"text/html; charset=utf-8", `<a class="x" href="/jobs">`, `<a class="x" href="/demo/everyday/jobs">`},
		{"text/html", `<a href="/demo/migration/jobs">`, `<a href="/demo/migration/jobs">`},
		{"text/html", `<a href="https://example.org/">, <a href="#x">, <main hx-action="">`, `<a href="https://example.org/">, <a href="#x">, <main hx-action="">`},
		{"text/event-stream", "data: <button hx-action=\"/a\" hx-method=\"post\">\ndata: <form hx-put=\"/b\">\n\n", "data: <button hx-action=\"/demo/everyday/a\" hx-method=\"post\">\ndata: <form hx-put=\"/demo/everyday/b\">\n\n"},
		{"application/json", `{"path":"/storage/a","url":"/previews/7?px=160"}`, `{"path":"/storage/a","url":"/demo/everyday/previews/7?px=160"}`},
		{"text/javascript", ` href="/jobs"`, ` href="/jobs"`},
	} {
		rec := httptest.NewRecorder()
		w := &rewriter{ResponseWriter: rec, prefix: "/demo/everyday"}
		w.Header().Set("Content-Type", tt.kind)
		w.Header().Set("Location", "/tapes")
		if n, err := w.Write([]byte(tt.from)); n != len(tt.from) || err != nil {
			t.Errorf("Write = %d, %v", n, err)
		}
		if got := rec.Body.String(); got != tt.want {
			t.Errorf("%s became %s, want %s", tt.from, got, tt.want)
		}
		if got := rec.Header().Get("Location"); got != "/demo/everyday/tapes" {
			t.Errorf("the redirect leads to %s", got)
		}
	}
}

func TestEveryScenarioHasAName(t *testing.T) {
	for _, s := range fixture.Scenarios {
		if copy.DemoScenario(string(s)) == string(s) {
			t.Errorf("copy.DemoScenario has no name for %s", s)
		}
	}
}
