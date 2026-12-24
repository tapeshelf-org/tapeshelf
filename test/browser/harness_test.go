package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/test/browser/chromium"
)

// document serves a page with the given HTML at / and lets more answer
// everything else.
func document(html string, more http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			more(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		// Without an icon, the browser would ask for /favicon.ico.
		fmt.Fprint(w, `<!DOCTYPE html><html lang="en"><title>Test</title><link rel="icon" href="data:,">`, html)
	})
}

// TestProblemsAreNoticed has a page for everything that must fail a test, and for
// some things that must not.
func TestProblemsAreNoticed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, html string
		want       []string // a part of each problem, in any order
	}{
		{"console error", `<script>console.error("broken", 5, new Error("why"))</script>`, []string{"console error: broken 5 Error: why"}},
		{"failed assertion", `<script>console.assert(false, "broken")</script>`, []string{"console error: broken"}},
		{"exception", `<script>throw new Error("broken")</script>`, []string{"Error: broken"}},
		{"rejected promise", `<script>Promise.reject(new Error("broken"))</script>`, []string{"Error: broken"}},
		{"exception after the page has loaded", `<script>onload = () => setTimeout(() => { throw new Error("broken") })</script>`, []string{"Error: broken"}},
		{"missing file", `<img src="/missing">`, []string{"/missing: status 404"}},
		{"failed request of a script", `<script>fetch("/fail", {method: "POST"})</script>`, []string{"POST ", "/fail: status 500"}},
		{"lost connection", `<script>fetch("/hang-up").catch(() => {})</script>`, []string{"/hang-up: net::ERR_"}},
		{"something from the internet", `<img src="http://example.com/a.png">`, []string{"http://example.com/a.png: net::ERR_NAME_NOT_RESOLVED"}},
		{"dialog", `<script>onload = () => setTimeout(() => confirm("Sure?"))</script>`, []string{"unexpected dialog: Sure?"}},
		{"blocked by a policy", `<meta http-equiv="Content-Security-Policy" content="style-src 'none'"><style></style>`, []string{"Content Security Policy"}},

		{"other messages", `<script>console.log("a"); console.warn("b"); console.debug("c")</script>`, nil},
		{"request that the page cancels", `<script>
			const c = new AbortController();
			fetch("/slow", {signal: c.signal}).catch(() => {});
			c.abort();
		</script>`, nil},
		{"open event stream", `<script>new EventSource("/stream")</script>`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tab, err := browser().OpenTab(800, 600)
			if err != nil {
				t.Fatal(err)
			}
			url := serve(t, document(tt.html, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/fail":
					w.WriteHeader(http.StatusInternalServerError)
				case "/hang-up":
					panic(http.ErrAbortHandler)
				case "/stream":
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case "/slow":
					<-r.Context().Done()
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(tab.Close) // before the server, which waits for the stream

			if err := tab.Open(url); err != nil {
				t.Fatal(err)
			}
			// Timers with the same delay run in the order in which they were set.
			const timers = `new Promise(done => setTimeout(done))`
			if _, err := chromium.Run(tab, "let timers run", chromedp.Evaluate[chromedp.Void](timers, chromedp.EvalAwaitPromise)); err != nil {
				t.Fatal(err)
			}
			if err := tab.Settle(); err != nil {
				t.Fatal(err)
			}
			got := tab.Problems()
			for _, want := range tt.want {
				if !slices.ContainsFunc(got, func(text string) bool { return strings.Contains(text, want) }) {
					t.Errorf("no problem contains %q", want)
				}
			}
			if count := min(len(tt.want), 1); len(got) != count {
				t.Errorf("there are %d problems, want %d", len(got), count)
			}
			if t.Failed() {
				t.Logf("problems: %q", got)
			}
		})
	}
}

// TestLeavingAPage follows a link while a request still runs. Nobody waits for
// that request any more.
func TestLeavingAPage(t *testing.T) {
	t.Parallel()
	const second = `<title>Second</title><link rel="icon" href="data:,"><p id="second">Second page</p>`
	p := open(t, serve(t, document(`<a href="/second" onclick="fetch('/slow')">next</a>`,
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow" {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, second)
		})))
	p.do("follow the link", chromedp.Click(chromedp.CSS("a")))
	p.do("wait for the second page", chromedp.WaitVisible(chromedp.CSS("#second")))
}

func TestExpectedProblems(t *testing.T) {
	problems := []string{"POST http://127.0.0.1/jobs/57/pause: status 409", "console error: broken"}
	tests := []struct {
		expected []string
		messages int
	}{
		{nil, 2},
		{[]string{"/pause: status 409"}, 1},
		{[]string{"/pause: status 409", "broken"}, 0},
		{[]string{"/pause: status 409", "broken", "/cancel: status 409"}, 1},
	}
	for _, tt := range tests {
		if got := unexpected(problems, tt.expected); len(got) != tt.messages {
			t.Errorf("expected %q: messages %q, want %d", tt.expected, got, tt.messages)
		}
	}
}

// TestTabsShareNothing uses two tabs on the same server, as two tests do that
// run at the same time.
func TestTabsShareNothing(t *testing.T) {
	t.Parallel()
	url := serve(t, document(`<button onclick="
		document.cookie = 'a=1';
		localStorage.a = sessionStorage.a = 1;
		console.error('from the first tab');
		setTimeout(() => this.textContent = 'done');
	">go</button>`, http.NotFound))
	first, second := open(t, url), open(t, url)

	first.expect("from the first tab")
	first.do("click the button", chromedp.Click(chromedp.CSS("button")))
	first.waitUntil("the button says done", `document.querySelector("button").textContent === "done"`)

	const state = `[document.cookie, localStorage.a, sessionStorage.a, document.hasFocus(), document.visibilityState].join()`
	if got, want := value[string](first, state), "a=1,1,1,true,visible"; got != want {
		t.Errorf("the first tab has %s, want %s", got, want)
	}
	if got, want := value[string](second, state), ",,,true,visible"; got != want {
		t.Errorf("the second tab has %s, want %s", got, want)
	}
}

// TestWaitForTheScripts goes to a page whose script comes long after its HTML.
func TestWaitForTheScripts(t *testing.T) {
	t.Parallel()
	html := make(chan struct{})
	p := open(t, serve(t, document(`<a href="/late">late</a>`, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/late" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!DOCTYPE html><html lang="en"><title>Late</title><link rel="icon" href="data:,"><script src="/late.js" defer></script><button>go</button><img src="/seen">`)
			return
		}
		if r.URL.Path == "/seen" { // the browser has read the HTML
			w.WriteHeader(http.StatusNoContent)
			close(html)
			return
		}
		<-html
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, `document.addEventListener("DOMContentLoaded", () => { document.querySelector("button").onclick = (e) => { e.target.textContent = "done"; }; });`)
	})))
	p.click("a")
	p.waitUntil("the other page is there", `document.title === "Late" && document.querySelector("button") !== null`)
	p.run(`document.querySelector("button").click()`)
	if got := value[string](p, `document.querySelector("button").textContent`); got != "done" {
		t.Errorf("the button says %q, so nothing has heard the click", got)
	}
}

// TestTheServerDoesNotContainTheDriver looks at everything that is compiled into
// the program.
func TestTheServerDoesNotContainTheDriver(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("go", "list", "-deps", "../../cmd/tapeshelf")
	cmd.Env = append(os.Environ(), "GOOS=linux")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	packages := strings.Fields(string(out))
	if !slices.Contains(packages, "net/http") {
		t.Fatalf("go list printed no list of packages: %s", out)
	}
	for _, p := range packages {
		if strings.Contains(p, "chromedp") || strings.Contains(p, "tapeshelf/test/") {
			t.Errorf("cmd/tapeshelf imports %s", p)
		}
	}
}

// TestTheServersNameTheirRequests has the other side of a page that waits: what a server is
// answering, and nothing that has its answer.
func TestTheServersNameTheirRequests(t *testing.T) {
	t.Parallel()
	const request = "GET http://example.com/slow?a=1 ("
	watch(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		if got := openRequests(); !strings.Contains(got, request) {
			t.Errorf("%q is missing in: %s", request, got)
		}
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/slow?a=1", nil))
	if got := openRequests(); strings.Contains(got, request) {
		t.Errorf("%q has its answer, but is in: %s", request, got)
	}
}
