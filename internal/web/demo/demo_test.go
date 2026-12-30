package demo

import (
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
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

// The page with the photos and the settings of the catalog ask before previews are deleted, with
// the same dialog. The request that deletes them is nowhere else on either page.
func TestOneDialogDeletesPreviews(t *testing.T) {
	demo := server()
	opens := regexp.MustCompile(`<a id="dialog:[^"]*"[^>]* hx-get="([^"]*/collections/photos/previews/delete)" hx-target="#([^"]*)"`)
	reader := accesstest.As(access.Caller{Scope: access.Read}, New(slog.New(slog.DiscardHandler), true))
	dialogs := map[string]bool{}
	for _, page := range []string{routes.Photos("photos"), routes.SettingsCatalog()} {
		body := ask(demo, "GET", URL(fixture.Everyday, page)).Body.String()
		if strings.Contains(body, `hx-action="`+URL(fixture.Everyday, routes.CollectionPreviews("photos"))+`"`) {
			t.Errorf("%s deletes the previews without the dialog", page)
		}
		found := opens.FindAllStringSubmatch(body, -1)
		if len(found) != 1 || !strings.Contains(body, `<div id="`+found[0][2]+`" hx-morph-skip>`) {
			t.Fatalf("%s has %q for the dialog, or no place for it", page, found)
		}
		rec := ask(demo, "GET", found[0][1], "HX-Request", "true", "HX-Target", "div#"+found[0][2])
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "<dialog") || !strings.Contains(rec.Body.String(), copy.PhotosDeleteGo) {
			t.Errorf("%s: status %d: %s", page, rec.Code, rec.Body)
		}
		dialogs[rec.Body.String()] = true
		if opens.MatchString(ask(reader, "GET", URL(fixture.Everyday, page)).Body.String()) {
			t.Errorf("%s offers the dialog to somebody who may only read", page)
		}
	}
	if len(dialogs) != 1 {
		t.Errorf("there are %d dialogs for one task", len(dialogs))
	}
}

// notice is the box "Demo data" with the links to the other scenarios.
var notice = regexp.MustCompile(`(?s)<section class="demo".*?</section>`)

// The pictures of the site lack the notice of each page, and nothing else.
func TestForSite(t *testing.T) {
	demo, site := server(), accesstest.As(accesstest.Owner, NewForSite(slog.New(slog.DiscardHandler)))
	for _, screen := range AllScreens() {
		if screen.Page == "" {
			continue
		}
		page := func(h http.Handler) string {
			rec := ask(h, "GET", screen.URL())
			if rec.Code != http.StatusOK {
				t.Errorf("%s: status %d", screen.URL(), rec.Code)
			}
			return dropStream.ReplaceAllString(rec.Body.String(), "")
		}
		with, without := page(demo), page(site)
		if n := len(notice.FindAllString(with, -1)); n != 1 {
			t.Errorf("%s has the notice %d times in demo mode, want once", screen.URL(), n)
		}
		if without != notice.ReplaceAllString(with, "") {
			t.Errorf("%s differs for the site by more than the notice, or still has it", screen.URL())
		}
	}
}

// localAttributes returns the name and the value of every attribute with an address on this
// server. It finds what the regular expression ` ([\w:-]+)="(/[^"]*)"` would find, which is
// so slow under the race detector that it took most of the time of the next test.
func localAttributes(body string) (all [][2]string) {
	for {
		before, rest, found := strings.Cut(body, `="/`)
		value, after, closed := strings.Cut(rest, `"`)
		if !found || !closed {
			return all
		}
		if space := strings.LastIndexByte(before, ' '); space >= 0 && attributeName.MatchString(before[space+1:]) {
			all = append(all, [2]string{before[space+1:], "/" + value})
		}
		body = after
	}
}

var (
	attributeName = regexp.MustCompile(`^[\w:-]+$`)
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
// everything to which the pages lead. It also presses every button. It begins with
// Overview and the setup, and every page of Screens must be among those that these
// lead to, unless the table says why no link leads there.
func TestEveryLinkStaysInItsScenario(t *testing.T) {
	t.Parallel()
	// The scenarios ask each other for the same pages.
	answers := &answers{h: server(), known: map[string]func() *httptest.ResponseRecorder{}}
	for _, s := range fixture.Scenarios {
		t.Run(string(s), func(t *testing.T) {
			t.Parallel()
			reached := walk(t, answers, s)
			for _, screen := range AllScreens() {
				if screen.Scenario != s {
					continue
				}
				switch linked := reached[pathOf(screen.URL())]; {
				case !linked && screen.Unlinked == "":
					t.Errorf("%s at %s: no link leads there from Overview or the setup", screen.Mockup(), screen.URL())
				case linked && screen.Unlinked != "":
					t.Errorf("%s at %s: a link leads there now, so Screens must not say why none does", screen.Mockup(), screen.URL())
				}
			}
		})
	}
}

// pathOf returns a URL without its query, which only chooses something on the page.
func pathOf(url string) string {
	path, _, _ := strings.Cut(url, "?")
	return path
}

// answers keeps every answer, because thousands of links and buttons lead to the same one,
// and the server remembers nothing that could change it.
type answers struct {
	h     http.Handler
	mu    sync.Mutex
	known map[string]func() *httptest.ResponseRecorder
}

func (a *answers) to(method, url string, headers ...string) *httptest.ResponseRecorder {
	request := strings.Join(append([]string{method, url}, headers...), "\n")
	a.mu.Lock()
	answer := a.known[request]
	if answer == nil {
		answer = sync.OnceValue(func() *httptest.ResponseRecorder { return ask(a.h, method, url, headers...) })
		a.known[request] = answer
	}
	a.mu.Unlock()
	return answer()
}

// walk opens the pages of one scenario in rounds: first Overview and the setup, then
// those to which they lead, and so on; then the same from every page with a fixed
// address. It returns the paths that the first part has reached. The pages of a round
// are opened at the same time, and what they lead to is looked at in their order, so
// every run visits the same pages.
func walk(t *testing.T, answers *answers, s fixture.Scenario) (reached map[string]bool) {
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
	buttons := 0
	crawl := func() {
		for len(pages) > 0 {
			round := pages
			pages = nil
			found := make([]content, len(round))
			turn := make(chan struct{}, runtime.GOMAXPROCS(0))
			var all sync.WaitGroup
			for i, url := range round {
				turn <- struct{}{}
				all.Go(func() {
					defer func() { <-turn }()
					found[i] = check(t, answers, s, url)
				})
			}
			all.Wait()
			for _, c := range found {
				buttons += c.buttons
				for _, address := range c.links {
					visit(address)
				}
			}
		}
	}
	// First what a user finds by following links, then every other page with a fixed
	// address, and what they lead to.
	visit(URL(s, routes.Overview()))
	visit(URL(s, routes.Setup()))
	crawl()
	reached = map[string]bool{}
	for url := range seen {
		reached[pathOf(url)] = true
	}
	web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: fixture.Open(s)}).Walk(func(pattern string, _ access.Scope, _ ...any) {
		if path, isPage := strings.CutPrefix(pattern, "GET "); isPage && !strings.Contains(path, "{") {
			visit(URL(s, path))
		}
	})
	visit(URL(s, routes.DevUI()))
	crawl()
	if buttons == 0 {
		t.Errorf("%s has no button", s)
	}
	return reached
}

// content is what the walk needs to know about a page.
type content struct {
	links   []string // to the same scenario
	buttons int
}

// check opens a page, asks for what it leads to outside the scenario, and presses its
// buttons.
func check(t *testing.T, answers *answers, s fixture.Scenario, url string) (found content) {
	if strings.HasPrefix(url, URL(s, routes.Events())) || strings.HasPrefix(url, URL(s, "/events")) {
		return found // it never ends
	}
	rec := answers.to("GET", url)
	if strings.HasPrefix(url, URL(s, routes.CatalogBackupFile(""))) { // a download, which is refused
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), fixture.Refused().Error()) {
			t.Errorf("%s: status %d, want that nothing happens", url, rec.Code)
		}
		return found
	}
	if rec.Code == http.StatusMovedPermanently { // an old address
		to := rec.Header().Get("Location")
		if !strings.HasPrefix(to, URL(s, "/")) {
			t.Errorf("%s leads to %s, which is out of the scenario", url, to)
		}
		found.links = append(found.links, to)
		return found
	}
	if rec.Code != http.StatusOK {
		t.Errorf("%s: status %d", url, rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		return found
	}
	body := rec.Body.String()
	// The page around the frame with a summary says it.
	if !strings.Contains(url, "/summary/view/") && strings.Contains(body, "<html") && strings.Count(body, copy.DemoData) != 1 {
		t.Errorf("%s does not say that this is demo data", url)
	}
	plainForms := map[string]bool{}
	for _, m := range plain.FindAllStringSubmatch(body, -1) {
		plainForms[m[1]] = true
	}
	for _, m := range localAttributes(body) {
		name, address := m[0], html.UnescapeString(m[1])
		switch {
		case name == "value", name == "title", name == "data-value", name == "data-all", name == "data-drop": // a folder on the NAS, in a form, as a tooltip or in a ui.Tree
		case name == "action" && plainForms[m[1]]:
			rec := answers.to("POST", address)
			refused := rec.Code == http.StatusConflict && strings.Contains(rec.Body.String(), fixture.Refused().Error())
			file := strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment")
			if !strings.HasPrefix(address, URL(s, "/")) || !refused && !file {
				t.Errorf("%s: the form to %s answers %d, want a file or that nothing happens", url, address, rec.Code)
			}
		case name == "hx-action" || name == "hx-post" || name == "hx-put" || name == "hx-patch" || name == "hx-delete":
			if !strings.HasPrefix(address, URL(s, "/")) {
				t.Errorf("%s: the action %s leads out of the scenario", url, address)
			}
		case strings.Contains(url, "cursor=") && strings.Contains(address, "cursor="):
			// The second page of a list stands for all that follow.
		case strings.HasPrefix(address, URL(s, "/")):
			page, _, _ := strings.Cut(address, "#") // a browser does not send the place on the page
			found.links = append(found.links, page)
		case !strings.HasPrefix(address, root):
			t.Errorf("%s: %s=%q leads out of demo mode. Add the attribute to withURL in rewrite.go", url, name, address)
		default:
			if got := answers.to("GET", address).Code; got != http.StatusOK {
				t.Errorf("%s: the link %s to another scenario answers %d", url, address, got)
			}
		}
	}
	if strings.HasPrefix(url, URL(s, "/dev/")) {
		return found // the catalogue shows buttons that really do something, to itself
	}
	for _, m := range button.FindAllStringSubmatch(body, -1) {
		if m[2] == "get" {
			continue
		}
		found.buttons++
		if strings.Contains(m[1], routes.CollectionPreview()) || strings.HasSuffix(m[1], "/items") { // it only computes something
			if rec := answers.to("POST", m[1], "HX-Request", "true"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="`+m[3]+`"`) {
				t.Errorf("%s: %s answers %d %s, want %s", url, m[1], rec.Code, rec.Body, m[3])
			}
			continue
		}
		rec := answers.to(strings.ToUpper(m[2]), html.UnescapeString(m[1]), "HX-Request", "true", "HX-Target", "section#"+m[3])
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), fixture.Refused().Error()) || !strings.Contains(rec.Body.String(), `hx-target="#`+m[3]) {
			t.Errorf("%s: %s %s answers %d %s, want that nothing happens, next to %s", url, m[2], m[1], rec.Code, rec.Body, m[3])
		}
	}
	return found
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
	for _, page := range []string{routes.DevUI(), routes.DevScreens()} {
		if rec := ask(accesstest.As(accesstest.Owner, New(slog.New(slog.DiscardHandler), false)), "GET", URL(fixture.Everyday, page)); rec.Code != 404 {
			t.Errorf("without TAPESHELF_DEV=1, %s answers %d", page, rec.Code)
		}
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
		w.Header().Set("HX-Replace-Url", "/tapes?tape=T001")
		if n, err := w.Write([]byte(tt.from)); n != len(tt.from) || err != nil {
			t.Errorf("Write = %d, %v", n, err)
		}
		if got := rec.Body.String(); got != tt.want {
			t.Errorf("%s became %s, want %s", tt.from, got, tt.want)
		}
		if got := rec.Header().Get("Location"); got != "/demo/everyday/tapes" {
			t.Errorf("the redirect leads to %s", got)
		}
		if got := rec.Header().Get("HX-Replace-Url"); got != "/demo/everyday/tapes?tape=T001" {
			t.Errorf("the address becomes %s", got)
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
