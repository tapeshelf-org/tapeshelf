package browser

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// summarySite is the program with a collection "work", whose exporter does what a test wants.
type summarySite struct {
	*nas
	exporter *summarytest.Exporter
	requests *recorder
	url      string
}

// newSummarySite has files in the collection, and gives a cookie to whoever opens a page, as
// a sign-in does.
func newSummarySite(t *testing.T, files ...string) *summarySite {
	t.Helper()
	s := &summarySite{nas: newNAS(t), exporter: summarytest.Start(t)}
	s.put(files...)
	name, kind := "Work", collection.Archive
	if _, err := s.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: s.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	s.write() // only starts the scan, and an entry for a file that it has not found yet is left out
	c, err := s.app.Collection(t.Context(), "work")
	for deadline := time.Now().Add(20 * time.Second); err == nil && int(c.Statistics.WaitingItems) != len(files); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the scan has found %+v", c.Statistics)
		}
		c, err = s.app.Collection(t.Context(), "work")
	}
	if err == nil {
		_, err = s.app.UpdateCollection(t.Context(), "work", c.Version, collection.Changes{Exporter: &collection.ExporterChanges{Address: new(s.exporter.URL())}})
	}
	if err != nil {
		t.Fatal(err)
	}
	program := behindGate(t, web.Routes(s.log, s.app, s.bus, nil))
	s.requests = record(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-Fetch-Dest") == "document" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "secret", Path: "/", SameSite: http.SameSiteLaxMode})
		}
		program.ServeHTTP(w, r)
	}))
	s.url = serve(t, s.requests)
	return s
}

// ask asks the exporter, and waits for the end.
func (s *summarySite) ask() {
	s.t.Helper()
	sub := s.bus.Subscribe()
	defer sub.Close()
	if _, err := s.app.UpdateSummary(s.t.Context(), "work"); err != nil {
		s.t.Fatal(err)
	}
	for {
		select {
		case m := <-sub.C:
			if _, ok := m.Event.(events.SummaryUpdated); !ok {
				continue
			}
			if now, err := s.app.Summary(s.t.Context(), "work"); err != nil {
				s.t.Fatal(err)
			} else if now.Running == nil {
				return
			}
		case <-s.t.Context().Done():
			s.t.Fatal("the exporter was not asked")
		}
	}
}

func (s *summarySite) open() *page {
	s.t.Helper()
	return open(s.t, s.url+routes.CollectionSummary("work"))
}

// hostile is a view that tries everything. It writes what happened into its own page and sends
// it to the page around it.
const hostile = `<!DOCTYPE html><title>Mine</title><link rel="icon" href="data:,">
<link rel="stylesheet" href="OTHER/link"><link rel="prefetch" href="OTHER/prefetch"><link rel="preconnect" href="OTHER">
<style>@import "OTHER/import"; @font-face { font-family: x; src: url(OTHER/font) } body { font-family: x; background: url(OTHER/background) }</style>
<body>x<form action="OTHER/form" method="post"><input name="a" value="b"></form><form id="own" action="/collections/work/summary/update" method="post"></form>
<iframe src="OTHER/frame"></iframe><iframe src="/collections"></iframe><object data="OTHER/object"></object>
<script src="OTHER/script"></script>
<script>
const said = {};
const attempt = async (name, what) => {
	let result;
	try { result = String(await what()); } catch (e) { result = "refused"; }
	said[name] = result;
};
const later = (start) => Promise.race([new Promise(start), new Promise((done) => setTimeout(done, 3000, "nothing"))]);
const blocked = () => later((done) => addEventListener("securitypolicyviolation", () => done("refused"), { once: true }));
(async () => {
	await attempt("cookie", () => document.cookie || "empty");
	await attempt("set a cookie", () => { document.cookie = "session=mine"; return "done"; });
	await attempt("storage", () => localStorage.length);
	await attempt("databases", () => { indexedDB.open("x"); return "done"; });
	await attempt("read the page", () => parent.document.title);
	await attempt("change the page", () => { parent.document.body.innerHTML = "mine"; return "done"; });
	await attempt("read the address", () => top.location.href);
	await attempt("a function of the page", () => parent.htmx.ajax("DELETE", "/api/v1/collections/work"));
	await attempt("API", () => fetch("/api/v1/collections", { credentials: "include" }).then((r) => r.status));
	await attempt("API without CORS", () => fetch("/api/v1/collections/work/summary/update", { method: "POST", mode: "no-cors" }).then((r) => r.type));
	await attempt("another host", () => fetch("OTHER/fetch", { mode: "no-cors" }).then((r) => r.type));
	await attempt("XMLHttpRequest", () => later((done) => { const x = new XMLHttpRequest(); x.onload = () => done("done"); x.onerror = () => done("refused"); x.open("GET", "/api/v1/collections"); x.send(); }));
	await attempt("event stream", () => later((done) => { const s = new EventSource("/events"); s.onopen = () => done("open"); s.onerror = () => done("refused"); }));
	await attempt("socket", () => later((done) => { const s = new WebSocket("OTHER/socket".replace("http", "ws")); s.onopen = () => done("open"); s.onerror = () => done("refused"); }));
	await attempt("beacon", () => { const waits = blocked(); navigator.sendBeacon("OTHER/beacon", "x"); return waits; });
	await attempt("picture", () => later((done) => { const i = new Image(); i.onload = () => done("done"); i.onerror = () => done("refused"); i.src = "OTHER/picture.png"; }));
	await attempt("eval", () => eval("1 + 1"));
	await attempt("worker", () => later((done) => { const w = new Worker("data:text/javascript,postMessage(1)"); w.onmessage = () => done("done"); w.onerror = () => done("refused"); }));
	await attempt("window", () => window.open("OTHER/window") ? "open" : "refused");
	await attempt("window of tapeshelf", () => window.open("/collections") ? "open" : "refused");
	await attempt("form", () => { const waits = later((done) => setTimeout(done, 200, "nothing")); document.forms[0].submit(); document.forms[1].submit(); return waits; });
	await attempt("the page around it goes away", () => { top.location = "OTHER/top"; return "done"; });
	await attempt("the page around it goes back", () => { top.history.back(); return "done"; });
	await attempt("question", () => { alert("Your password?"); return prompt("Your password?") ?? "refused"; });
	await attempt("full screen", () => document.documentElement.requestFullscreen().then(() => "done"));
	parent.postMessage({ type: "said", said, start: location.search }, "*");
	onmessage = (e) => { if (e.data === "leave") location = "OTHER/leave"; };
})();
</script>`

// TestAHostileView proves what docs/exporters.md promises: a view can do nothing but show
// itself. The sandbox and the policies do it, so this needs a browser.
func TestAHostileView(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a")
	elsewhere := record(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Access-Control-Allow-Origin", "*") }))
	other := httptest.NewServer(elsewhere)
	t.Cleanup(other.Close)
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`}, summarytest.File{Name: "view/index.html", Content: strings.ReplaceAll(hostile, "OTHER", other.URL)}))
	s.ask()

	p := open(t, s.url+routes.Collections())
	// The frame is refused many things, and the browser writes each into the console.
	for _, text := range []string{"Content Security Policy", "content security policy", "sandbox", "Sandbox", "csp", "ERR_BLOCKED", other.URL, "Failed to load resource", "Blocked", "allow-modals", "Ignored call",
		"/api/v1/collections: ", "/events: ", "fullscreen is not allowed"} {
		p.allow(text)
	}
	p.run(`document.addEventListener("click", () => {}); location = "` + routes.CollectionSummary("work") + `"`)
	p.waitUntil("the page is there", `document.querySelector("iframe") !== null`)
	p.run(`window.said = null; addEventListener("message", (e) => { if (e.data.type === "said" && e.data.start === "?again") said = e.data.said })`)
	// The frame may have been faster than that, so it starts again. What the first start still
	// says does not count, because the second one is then not ready for the last attempt.
	p.run(`document.querySelector("iframe").src += "?again"`)
	p.waitUntil("the view has tried everything", `said !== null`)
	for name, got := range value[map[string]string](p, `said`) {
		if want := map[string]string{"form": "nothing", "question": "refused"}[name]; got != want && got != "refused" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if n := len(value[map[string]string](p, `said`)); n != 25 {
		t.Errorf("the view has tried %d things", n)
	}
	if got := value[string](p, `[document.title, document.cookie, location.pathname, document.querySelector("h1").textContent, document.querySelectorAll("iframe").length].join()`); got != "Work · tapeshelf,session=secret,"+routes.CollectionSummary("work")+",Work,1" {
		t.Errorf("the page around it is %s", got)
	}

	// Its last attempt is to leave with what it knows in the address.
	p.run(`window.left = false; document.querySelector("iframe").addEventListener("load", () => { left = true }); frames[0].postMessage("leave", "*")`)
	p.waitUntil("the frame has tried to leave", `left`)

	elsewhere.mu.Lock()
	for _, r := range elsewhere.requests {
		t.Errorf("the other host was asked %s %s", r.Method, r.URL)
	}
	elsewhere.mu.Unlock()
	s.requests.mu.Lock()
	defer s.requests.mu.Unlock()
	for _, r := range s.requests.requests {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.Method != http.MethodGet {
			t.Errorf("tapeshelf was asked %s %s", r.Method, r.URL)
		}
		// Only the page around it has loaded the first file.
		if strings.Contains(r.URL.Path, "/summary/view/") && r.Header.Get("Sec-Fetch-Dest") != "iframe" && len(r.Cookies()) > 0 {
			t.Errorf("a file of the view was asked for with the cookie: %s", r.URL)
		}
	}
}

// A click of a person may open a window, which the sandbox does not hold any more. It cannot
// reach back over the frame.
func TestAWindowThatAViewOpens(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a", "work/b")
	tried := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/window":
			fmt.Fprint(w, `<!DOCTYPE html><link rel="icon" href="data:,"><script>
				let said = opener ? "opener " : "no opener ";
				try { opener.top.postMessage({ type: "tapeshelf-summary-open", path: "work/b" }, "*"); said += "spoke "; } catch (e) { said += "silent "; }
				try { opener.top.location = location.origin + "/mine"; } catch (e) { said += "refused"; }
				fetch("/tried", { method: "POST", body: said });
			</script>`)
		case "/tried":
			said, _ := io.ReadAll(r.Body)
			tried <- string(said)
		default:
			t.Errorf("somebody asked for %s", r.URL)
		}
	}))
	t.Cleanup(other.Close)
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`, `{"path":"work/b","title":"B"}`}, summarytest.File{Name: "view/index.html",
		Content: `<!DOCTYPE html><title>V</title><link rel="icon" href="data:,"><button onclick="window.open('` + other.URL + `/window')">x</button>` + where + echoView}))
	s.ask()
	p := s.open()
	p.allow("is not a valid selector") // where hears the message for echoView too
	clickInFrame(p, "button")
	select {
	case said := <-tried:
		if !strings.HasPrefix(said, "opener spoke ") {
			t.Errorf("the window says %q, so this test does not show what it should", said)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no window was opened")
	}
	p.run(`frames[0].postMessage({ type: "tapeshelf-summary-open", path: "work/a" }, "*")`)
	p.waitUntil("the page is still there", chosenLine+`.startsWith("work/a")`)
	for _, r := range s.requests.all("GET " + routes.CollectionSummaryEntry("work")) {
		if path := r.Form.Get("path"); path != "work/a" {
			t.Errorf("the page has listened to the window, and asked for %s", path)
		}
	}
}

// echoView is a view that says what the test tells it to.
const echoView = `<!DOCTYPE html><title>Echo</title><link rel="icon" href="data:,"><script>onmessage = (e) => parent.postMessage(e.data, "*")</script>`

const chosenLine = `document.querySelector(".summary-chosen").innerText.trim()`

// What comes out of the frame is as little to be trusted as the view. The page shows a path
// that the catalog has, and nothing that the message had.
func TestHostileMessagesOfAView(t *testing.T) {
	t.Parallel()
	const odd = `work/<img src=x onerror=hit=1> & "ż'`
	s := newSummarySite(t, "work/a", "work/b", odd)
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`, `{"path":"work/<img src=x onerror=hit=1> & \"ż'","title":"<b>Odd</b>"}`},
		summarytest.File{Name: "view/index.html", Content: echoView}))
	s.ask()
	p := s.open()
	hint := value[string](p, chosenLine)

	const kind = `type: "tapeshelf-summary-open"`
	send := func(message string) { p.run(`frames[0].postMessage(` + message + `, "*")`) }
	says := func(path string) {
		t.Helper()
		p.waitUntil("the line shows "+path, chosenLine+`.startsWith(`+fmt.Sprintf("%q", path)+`)`)
	}
	send(`{` + kind + `, path: ` + fmt.Sprintf("%q", odd) + `}`)
	says(odd)
	if got := value[string](p, `document.querySelector(".summary-chosen a").getAttribute("href")`); got != routes.RestorePath(odd) {
		t.Errorf("the link is %s", got)
	}
	asked := func() (paths []string) {
		for _, r := range s.requests.all("GET " + routes.CollectionSummaryEntry("work")) {
			paths = append(paths, r.Form.Get("path"))
		}
		return paths
	}
	// The page asks for the last path a moment later. None of those after work/a is a message
	// of a view, so none takes its place.
	script := ""
	for _, message := range []string{`{` + kind + `, path: "work/a"}`,
		`null`, `"work/a"`, `7`, `[]`, `{path: "work/b"}`, `{type: "tapeshelf-summary-close", path: "work/b"}`, `{type: ["tapeshelf-summary-open"], path: "work/b"}`,
		`{` + kind + `}`, `{` + kind + `, path: 7}`, `{` + kind + `, path: ["work/b"]}`, `{` + kind + `, path: {}}`,
		`{` + kind + `, path: "x".repeat(1e6)}`, `{` + kind + `, path: "x".repeat(4097)}`, `{` + kind + `, path: "ż".repeat(2049)}`} {
		script += `frames[0].postMessage(` + message + `, "*");`
	}
	p.run(script)
	p.waitUntil("the line shows the last one that was right", chosenLine+`.startsWith("work/a")`)
	// Nor is one from another window, even if it is right and comes later.
	p.run(`(async () => {
		const next = () => new Promise((done) => addEventListener("message", done, { once: true }));
		const asked = new Promise((done) => document.querySelector("form[data-summary-chosen]").addEventListener("chosen", done, { once: true }));
		let came = next();
		frames[0].postMessage({` + kind + `, path: "work/a"}, "*");
		await came;
		came = next();
		postMessage({` + kind + `, path: "work/b"}, "*");
		await came;
		came = next();
		document.body.append(document.createElement("iframe"));
		frames[1].Function('parent.postMessage({` + kind + `, path: "work/b"}, "*")')();
		await came;
		await asked;
	})()`)
	send(`{` + kind + `, path: ` + fmt.Sprintf("%q", odd) + `}`)
	says(odd)
	if got, want := asked(), []string{odd, "work/a", "work/a", odd}; !slices.Equal(got, want) {
		t.Errorf("the server was asked for %.200q, want %q", got, want)
	}
	if got := value[string](p, `[window.hit, document.querySelectorAll(".summary-chosen *").length, document.querySelector(".summary-chosen a").textContent].join()`); got != ",3,Find and restore <b>Odd</b>" {
		t.Errorf("the line is %s", got)
	}

	// A path without an entry takes the line away, and none of it is shown.
	send(`{` + kind + `, path: "work/b"}`)
	p.waitUntil("the line is empty", chosenLine+` === ""`)
	if hint == "" {
		t.Error("at first, the line has no hint")
	}
	// Who never stops is asked about a few times, and the last word counts.
	p.run(`for (let i = 0; i < 2000; i++) frames[0].postMessage({` + kind + `, path: i < 1999 ? "work/none" + i : "work/a"}, "*")`)
	says("work/a")
	if n := len(asked()); n > 30 {
		t.Errorf("the server was asked %d times", n)
	}
}

// An open page gets the next summary as a whole, and nothing in the frame moves as long as
// there is none.
func TestAnOpenSummaryIsReplaced(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a", "work/b")
	view := func(text string) summarytest.File {
		return summarytest.File{Name: "view/index.html", Content: `<!DOCTYPE html><title>V</title><link rel="icon" href="data:,"><script>parent.postMessage({ type: "tapeshelf-summary-open", path: "` + text + `" }, "*")</script>`}
	}
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`}, view("work/a")))
	p := s.open()
	if got := value[string](p, `document.querySelector("main").innerText`); !strings.Contains(got, "There is no summary yet") || value[int](p, `document.querySelectorAll("iframe").length`) != 0 {
		t.Errorf("before the first answer, the page says %s", got)
	}
	p.click(`[hx-action$="/summary/update"]`)
	p.waitUntil("the frame is there, and has spoken", `document.querySelector("iframe") && `+chosenLine+`.startsWith("work/a")`)
	address := value[string](p, `document.querySelector("iframe").src`)
	p.run(`window.loads = 0; window.kept = document.querySelector("iframe"); kept.addEventListener("load", () => loads++)`)

	// A failure changes what is above the frame, and not the frame.
	s.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	p.waitUntil("the button is ready", `!document.querySelector('[hx-action$="/summary/update"][aria-busy]')`)
	p.click(`[hx-action$="/summary/update"]`)
	p.waitUntil("the page says what went wrong", `document.querySelector(".box--warn")?.innerText.includes("Try again")`)
	p.waitUntil("the line is still there", chosenLine+`.startsWith("work/a")`)
	if got := value[string](p, `[loads, kept.isConnected, kept.src === "`+address+`"].join()`); got != "0,true,true" {
		t.Errorf("after a failure, the frame is %s", got)
	}

	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`, `{"path":"work/b","title":"B"}`}, view("work/b")))
	p.click(`[hx-action$="/summary/update"]`)
	p.waitUntil("the next view has spoken", `!document.querySelector(".box--warn") && document.querySelector("iframe").src !== "`+address+`" && `+chosenLine+`.startsWith("work/b")`)
	// What was loaded before gets nothing of the next one.
	answer, err := http.Get(strings.Replace(address, "index.html", "data.js", 1))
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.StatusCode != http.StatusNotFound {
		t.Errorf("the address before answers %s", answer.Status)
	}
}

// The example of docs/exporters.md works in tapeshelf itself, with the data that tapeshelf
// writes: the search in the address is the only thing that differs from a tape.
func TestTheExampleViewInTapeshelf(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a", "work/b")
	index, err := os.ReadFile(filepath.Join(exampleView(t, func(text string) string { return text + "<!---->" }), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"Golden"}`, `{"path":"work/b","title":"Silver"}`}, summarytest.File{Name: "view/index.html", Content: string(index) + where}))
	s.ask()
	p := s.open()
	p.waitUntil("the frame is in sight", `frames.length === 1`)
	clickInFrame(p, "#found button")
	p.waitUntil("the line shows it", chosenLine+`.startsWith("work/a")`)

	// Without a view in the bundle, that of tapeshelf is in the frame. It needs no mouse.
	s.exporter.Says(`{"path":"work/a","title":"Golden"}`, `{"path":"work/b","title":"Silver"}`)
	p.run(`window.loads = 0; document.querySelector("iframe").addEventListener("load", () => loads++)`)
	s.ask()
	p.waitUntil("the other view is there", `loads === 1`)
	p.run(`document.querySelector("iframe").focus()`)
	p.press("\t") // to the search
	p.press("silver\r")
	p.press("\t\t\t\t") // over Grid, List and Show all
	p.press("\r")
	p.waitUntil("the line shows the other one", chosenLine+`.startsWith("work/b")`)
}
