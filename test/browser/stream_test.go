package browser

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const (
	stream       = "GET /events"
	noConnection = `!document.querySelector("#shell-connection").hidden`
)

// expectNoServer says that the page will notice that the server is gone.
func (p *page) expectNoServer() {
	p.expect("shell-drive-badge: net::ERR_")
	p.expect("htmx:sse:error: Failed to fetch")
}

// TestStream follows a job in two tabs. One message changes two fragments.
func TestStream(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p, other := openDemo(t, url), openDemo(t, url)
	p.run(`window.card = document.querySelector("#dev-job")`)

	p.click(button(step))
	p.waitUntil("the answer is there", shows(card, "step 1"))
	other.waitUntil("the update is there", shows(card, "step 1"))

	p.run(`window.messages = 0; document.addEventListener("htmx:sse:after:message", () => messages++)`)
	act(t, url, finish)
	p.waitUntil("the message is there", `messages === 1`)
	if !value[bool](p, shows(card, "Family archive Vol. 1")+" && !"+shows(queue, "Family archive Vol. 1")) {
		t.Error("one message did not change both fragments")
	}
	if !value[bool](p, `window.card === document.querySelector("#dev-job")`) {
		t.Error("the card is another element")
	}
	if n := len(app.all(stream)); n != 2 {
		t.Errorf("there were %d streams for two tabs", n)
	}
}

// TestRestart stops the server and starts a new one, which has another state and
// knows nothing about earlier events.
func TestRestart(t *testing.T) {
	t.Parallel()
	first := record(application(t))
	s := serveRestartable(t, first)
	p := openDemo(t, s.URL)
	p.expectNoServer()
	act(t, s.URL, step)
	p.waitUntil("step 1", shows(card, "step 1"))
	p.run(`(() => {
		window.loaded = "once";
		window.attempts = [];
		document.addEventListener("htmx:sse:before:connection", () => attempts.push(performance.now()));
		document.querySelector("#dev-job input").focus();
		document.querySelector("#dev-job input").value = "half a na";
	})()`)

	s.Stop()
	p.waitUntil("the page says that the server is gone", noConnection)
	p.waitUntil("it has tried three times", `attempts.length >= 4`)
	second := record(application(t))
	s.Start(second)
	p.waitUntil("the page is current", shows(card, "step 0"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	p.waitUntil("the lazy section is loaded", shows("#dev-lazy", "48,210 files"))
	act(t, s.URL, step)
	p.waitUntil("updates arrive again", shows(card, "step 1"))

	if got, want := value[string](p, `window.loaded + " " + document.querySelector("#dev-job input").value + " " + (document.activeElement.name)`), "once half a na name"; got != want {
		t.Errorf("the page has %q, want %q", got, want)
	}
	if n := len(second.all("GET /dev/ui")); n != 1 {
		t.Errorf("the page has loaded its content %d times, want once", n)
	}
	// 0.5, 1 and 2 seconds, each up to 30% shorter or longer.
	attempts := value[[]float64](p, `attempts`)
	for i, atLeast := range []float64{340, 690, 1390} {
		if waited := attempts[i+1] - attempts[i]; waited < atLeast {
			t.Errorf("attempt %d came after %.0f ms, want at least %.0f ms", i+2, waited, atLeast)
		}
	}
}

// After a restart, the page loads its content again. Something changes after the server has
// rendered it, and the stream is faster. The page must not show the older state again, not even
// for a moment.
func TestRestartWithAChange(t *testing.T) {
	t.Parallel()
	s := serveRestartable(t, application(t))
	p := openDemo(t, s.URL)
	p.expectNoServer()
	s.Stop()
	p.waitUntil("the page says that the server is gone", noConnection)
	next, arrived, received := application(t), make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.Start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dev/ui" {
			next.ServeHTTP(w, r)
			return
		}
		answer := httptest.NewRecorder()
		next.ServeHTTP(answer, r)
		once.Do(func() {
			close(arrived)
			select {
			case <-received:
			case <-r.Context().Done():
			}
		})
		maps.Copy(w.Header(), answer.Header())
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	}))
	receive(t, "the request for the page after the restart", arrived)
	p.run(`document.addEventListener("htmx:sse:after:message", () => window.changed = !!document.querySelector("#dev-job")?.textContent.includes("step 1"))`)
	act(t, s.URL, step)
	p.waitUntil("the stream has brought the change", `window.changed`)
	p.run(`new MutationObserver(() => {
		if (!document.querySelector("#dev-job")?.textContent.includes("step 1")) window.older = true;
	}).observe(document.body, {subtree: true, childList: true, characterData: true})`)
	close(received)
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	p.waitUntil("the content was loaded again", shows("#dev-lazy", "48,210 files"))
	p.waitUntil("the change is still there", shows(card, "step 1"))
	if value[bool](p, `window.older === true`) {
		t.Error("the page has shown the older state again")
	}
}

// TestLostConnection cuts the connection. The server still knows what the page has
// missed.
func TestLostConnection(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	s := serveRestartable(t, app)
	p := openDemo(t, s.URL)
	p.expect("shell-drive-badge: net::ERR_")
	p.expect("htmx:sse:error")
	act(t, s.URL, step)
	p.waitUntil("step 1", shows(card, "step 1"))

	// The stream waits for at least 350 ms before it connects again.
	s.Cut()
	act(t, s.URL, step)
	act(t, s.URL, finish)
	p.waitUntil("the page has both changes", shows(card, "Family archive Vol. 1")+" && !"+shows(queue, "Family archive Vol. 1"))
	if n := len(app.all("GET /dev/ui")); n != 1 {
		t.Errorf("the page was loaded %d times, want once: the server can send what is missing", n)
	}
	streams := app.all(stream)
	if len(streams) != 2 {
		t.Fatalf("there were %d streams, want 2", len(streams))
	}
	before, after := streams[0].Header.Get("Last-Event-ID"), streams[1].Header.Get("Last-Event-ID")
	if before == "" || after <= before {
		t.Errorf("the streams continued after %q and then after %q", before, after)
	}
}

// TestSlowScript has a server that sends app.js late. htmx must not start before it, or
// the page misses that the stream has begun.
func TestSlowScript(t *testing.T) {
	t.Parallel()
	app := application(t)
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/app.js") {
			time.Sleep(100 * time.Millisecond)
		}
		app.ServeHTTP(w, r)
	}))
	p := openDemo(t, url)
	act(t, url, step)
	p.waitUntil("the update is there", shows(card, "step 1"))
}

// TestFirstConnectionFails has a server that refuses the first stream. htmx does
// not repeat that by itself.
func TestFirstConnectionFails(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	var streams atomic.Int32
	url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == stream && streams.Add(1) == 1 {
			http.Error(w, "<p>not yet</p>", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	p := open(t, url+routes.DevUI())
	p.expect("shell-drive-badge: status 503")
	if value[bool](p, shows("body", "not yet")) {
		t.Error("the error of the stream is on the page")
	}
	// Nobody tells the page about this one before the stream is open.
	act(t, url, step)
	p.waitUntil("the missed update is there", shows(card, "step 1"))
	if n := streams.Load(); n != 2 {
		t.Errorf("there were %d attempts, want 2", n)
	}
	// The lazy section tries in the same way, but stops after an answer.
	if n := len(app.all("GET " + routes.Fragment("dev-lazy"))); n != 1 {
		t.Errorf("the lazy section was loaded %d times, want once", n)
	}
}

// TestHiddenTab hides the tab: the page then closes its stream, and catches up
// when it is visible again.
func TestHiddenTab(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p := openDemo(t, url)
	hide := func(hidden bool) {
		p.run(fmt.Sprintf(`Object.defineProperty(document, "hidden", {configurable: true, value: %t});
			document.dispatchEvent(new Event("visibilitychange"))`, hidden))
	}
	hide(true)
	receive(t, "the end of the stream of a hidden page", app.all(stream)[0].Context().Done())
	act(t, url, step)
	hide(false)
	p.waitUntil("the missed update is there", shows(card, "step 1"))
	if n := len(app.all("GET /dev/ui")); n != 1 {
		t.Errorf("the page was loaded %d times, want once", n)
	}
}

// TestActionWithoutServer clicks a button while the server is gone.
func TestActionWithoutServer(t *testing.T) {
	t.Parallel()
	s := serveRestartable(t, application(t))
	p := openDemo(t, s.URL)
	p.expectNoServer()
	p.expect("/dev/ui/57/pause: net::ERR_")
	p.expect("htmx:error: Failed to fetch")
	s.Stop()
	p.click(button(pause))
	p.waitUntil("the page says that nothing happened", noConnection)
	p.waitUntil("the button is free again", fmt.Sprintf(`!document.querySelector(%q).matches(".htmx-request")`, button(pause)))
	p.waitUntil("the stream has failed, too", `document.body._htmx.sse.attempt > 1`)
	s.Start(application(t))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	if !value[bool](p, shows(card, "Pause")) {
		t.Error("the action was done later, when nobody expected it")
	}
	p.click(button(pause))
	p.waitUntil("the button works again", shows(card, "Resume"))
}

// TestBack returns to a live page with the button of the browser.
func TestBack(t *testing.T) {
	t.Parallel()
	url := serve(t, application(t))
	p := openDemo(t, url)
	act(t, url, step)
	p.waitUntil("step 1", shows(card, "step 1"))
	p.do("open another page", chromedp.Navigate(url+routes.Jobs()))
	act(t, url, step)
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the page is current", shows(card, "step 2"))
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	act(t, url, step)
	p.waitUntil("updates arrive", shows(card, "step 3"))
}

// TestLazySection loses the first answer for a section that loads later.
func TestLazySection(t *testing.T) {
	t.Parallel()
	lazy := "GET " + routes.Fragment("dev-lazy")
	// start opens the catalogue on a server that answers the lazy section with
	// broken until repair is called. The page tries every half second and not every
	// five, so that the test does not wait for ten. A golden test of ui has the five.
	start := func(t *testing.T, broken http.HandlerFunc) (p *page, repair func(), requests *atomic.Int32) {
		app := application(t)
		var repaired atomic.Bool
		requests = new(atomic.Int32)
		url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method+" "+r.URL.Path == lazy {
				requests.Add(1)
				if !repaired.Load() {
					broken(w, r)
					return
				}
			}
			if r.URL.Path == routes.DevUI() {
				page := httptest.NewRecorder()
				app.ServeHTTP(page, r)
				const trigger = `hx-trigger="load, every `
				if !strings.Contains(page.Body.String(), trigger+`5s"`) {
					t.Error("the section does not try every 5 seconds")
				}
				maps.Copy(w.Header(), page.Header())
				io.WriteString(w, strings.ReplaceAll(page.Body.String(), trigger+`5s"`, trigger+`500ms"`))
				return
			}
			app.ServeHTTP(w, r)
		}))
		return open(t, url+routes.DevUI()), func() { repaired.Store(true) }, requests
	}
	t.Run("no answer", func(t *testing.T) {
		t.Parallel()
		p, repair, _ := start(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
		p.expect("dev-lazy: net::ERR_")
		p.expect("htmx:error: Failed to fetch")
		p.waitUntil("the page says that the server is gone", noConnection)
		repair()
		p.waitUntil("the section is loaded", shows("#dev-lazy", "48,210 files"))
		p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	})
	t.Run("an error", func(t *testing.T) {
		t.Parallel()
		p, _, requests := start(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("X-Tapeshelf", "1")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `<div id="dev-lazy" class="error" role="alert">It is broken.</div>`)
		})
		p.expect("dev-lazy: status 500")
		p.waitUntil("the message is there", shows("#dev-lazy", "It is broken."))
		if n := requests.Load(); n != 1 || value[bool](p, `document.querySelector("#dev-lazy").hasAttribute("hx-trigger")`) {
			t.Errorf("there were %d requests, or there will be another one", n)
		}
	})
}

// TestRefused loses the sign-in while the page is open. The page must not ask all
// the time, and goes on after the user has signed in again.
func TestRefused(t *testing.T) {
	t.Parallel()
	routed, _ := newRoutes(t, nil)
	var signedOut atomic.Bool
	s := serveRestartable(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := accesstest.Owner
		if signedOut.Load() {
			caller = access.Caller{}
		}
		accesstest.As(caller, routed).ServeHTTP(w, r)
	}))
	p := openDemo(t, s.URL)
	p.run(`window.attempts = 0; document.addEventListener("htmx:sse:before:connection", () => attempts++)`)
	signedOut.Store(true)
	s.Cut()
	p.expect("shell-drive-badge: ")
	p.expect("htmx:sse:error")
	p.waitUntil("it has tried twice", `attempts === 3`)
	if !value[bool](p, noConnection) {
		t.Error("the page does not say that it is out of date")
	}

	p.expect("/dev/ui/57/pause: status 403")
	p.click(button(pause))
	p.waitUntil("the refusal is next to the card", `document.querySelector("#dev-job-error").textContent !== ""`)

	signedOut.Store(false)
	act(t, s.URL, step)
	p.waitUntil("the page is current", shows(card, "step 1"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
}

// TestJobBadge queues a job while a page is open. The number next to Jobs is the
// only part of that page that changes.
func TestJobBadge(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	drives := &jobtest.Drives{}
	drives.Set(drive)
	pages, jobs := newRoutes(t, drives)
	finish := make(chan struct{})
	jobs.Register("test", &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return job.End(), ctx.Err()
	}})
	if err := jobs.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jobs.Stop)

	app := record(behindGate(t, pages))
	url := serve(t, app)
	const badge = `document.querySelector("#shell-job-badge")`
	p := open(t, url+routes.Tapes())
	if value[bool](p, badge+".checkVisibility()") {
		t.Error("there is a number without a job")
	}
	if _, err := jobs.Queue(t.Context(), job.Spec{Kind: "test", Automatic: true}); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the number is there", badge+`.checkVisibility() && `+badge+`.textContent === "1"`)
	if other := open(t, url+routes.Files()); value[string](other, badge+".textContent") != "1" {
		t.Error("another page does not have the number from the start")
	}
	close(finish)
	p.waitUntil("the number is gone", "!"+badge+".checkVisibility()")
	if n, streams := len(app.all("GET "+routes.Tapes())), len(app.all(stream)); n != 1 || streams != 2 {
		t.Errorf("the page was loaded %d times and the two pages had %d streams, want 1 and 2", n, streams)
	}
}

// hurry makes pauses of about 10 seconds 20 times shorter, and writes all pauses
// down in window.pauses, but not the one of a press of the mouse.
func (p *page) hurry() {
	p.t.Helper()
	p.run(fmt.Sprintf(`(() => {
		const wait = window.setTimeout;
		window.pauses = [];
		window.setTimeout = (f, ms, ...rest) => {
			if (ms !== %d) pauses.push(ms);
			return wait(f, ms >= 5000 && ms <= 15000 ? ms / 20 : ms, ...rest);
		};
	})()`, longestPress))
}

// TestLoginPage has a proxy whose sign-in has expired. It answers everything with
// its login page and status 200. Meanwhile tapeshelf starts again, so the page must
// load itself afterwards, and gets the login page for that, too.
func TestLoginPage(t *testing.T) {
	t.Parallel()
	first, second := record(application(t)), record(application(t))
	var signedIn func(r *http.Request) bool
	var behind http.Handler = first
	var mu sync.Mutex
	proxy := func(handler http.Handler, pass func(*http.Request) bool) {
		mu.Lock()
		defer mu.Unlock()
		behind, signedIn = handler, pass
	}
	everything := func(*http.Request) bool { return true }
	proxy(first, everything)
	s := serveRestartable(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pass, handler := signedIn(r), behind
		mu.Unlock()
		if !pass {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<!doctype html>\n<html><body>\n<h1>Sign in</h1>\n</body></html>")
			return
		}
		handler.ServeHTTP(w, r)
	}))
	p := openDemo(t, s.URL)
	p.expect("shell-drive-badge: net::ERR_")
	p.expect("htmx:sse:error")
	p.hurry()
	p.run(`document.querySelector("#dev-job input").value = "half a na"`)
	act(t, s.URL, step)
	p.waitUntil("step 1", shows(card, "step 1"))

	proxy(first, func(*http.Request) bool { return false })
	s.Cut()
	p.waitUntil("the page waits 10 seconds after it got the login page", `pauses.some(ms => ms >= 7000)`)
	if !value[bool](p, noConnection) {
		t.Error("the page does not say that it is out of date")
	}
	p.click(button(pause))
	p.waitUntil("the button is free again", fmt.Sprintf(`!document.querySelector(%q).matches(".htmx-request")`, button(pause)))
	if !value[bool](p, shows(card, "step 1")+" && "+noConnection+` && !document.body.textContent.includes("Sign in")`) {
		t.Error("the login page has changed the page")
	}

	proxy(second, func(r *http.Request) bool { return r.URL.Path != routes.DevUI() })
	p.run(`window.reloads = 0; document.addEventListener("htmx:finally:request", (e) => {
		if (e.detail.ctx.sourceElement.id === "shell-main") reloads++;
	})`)
	p.waitUntil("the page has tried to load itself twice", `reloads >= 2`)
	if !value[bool](p, shows(card, "step 1")+" && "+noConnection) {
		t.Error("the page is empty or does not say that it is out of date")
	}

	proxy(second, everything)
	p.waitUntil("the page is current", shows(card, "step 0"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	if got := value[string](p, `document.querySelector("#dev-job input").value`); got != "half a na" {
		t.Errorf("the field has %q, want what the user has typed", got)
	}
	// 0.5 seconds after the cut, then 10 each, up to 30% shorter or longer.
	if short := value[int](p, `pauses.filter(ms => ms >= 350 && ms < 7000).length`); short > 1 {
		t.Errorf("there were %d short pauses, want only the one after the cut: %v", short, value[[]float64](p, `pauses`))
	}
}

// TestSilentConnection has a connection that dies without being closed, as in a
// power cut: the browser does not notice anything.
func TestSilentConnection(t *testing.T) {
	t.Parallel()
	var dead atomic.Bool
	live := application(t)
	app := record(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == stream {
			w = &fadingWriter{w, &dead}
		}
		live.ServeHTTP(w, r)
	}))
	url := serve(t, app)
	p := openDemo(t, url)
	act(t, url, step)
	p.waitUntil("step 1", shows(card, "step 1"))
	p.hurry()
	p.run(`(() => {
		const now = Date.now;
		window.later = 0;
		Date.now = () => now() + later;
	})()`)

	dead.Store(true)
	act(t, url, step)
	if value[bool](p, noConnection) {
		t.Error("the page complains although the next heartbeat is not due")
	}
	p.run(`later += 61000`)
	p.waitUntil("the page says that it is out of date", noConnection)
	p.waitUntil("it has connected again", `document.body._htmx.sse.reader && document.body._htmx.sse.attempt === 0`)
	dead.Store(false)
	p.run(`later += 61000`)
	p.waitUntil("the missed update is there", shows(card, "step 2"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	if n := len(app.all("GET " + routes.DevUI())); n != 1 {
		t.Errorf("the page was loaded %d times, want once", n)
	}
	if n := len(app.all(stream)); n > 4 {
		t.Errorf("there were %d streams", n)
	}
}

// fadingWriter loses everything while its connection is dead.
type fadingWriter struct {
	http.ResponseWriter
	dead *atomic.Bool
}

func (w *fadingWriter) Write(b []byte) (int, error) {
	if w.dead.Load() {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (w *fadingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// TestWaitUntilGoesOn replaces the page while the test waits for something on the next
// one. Before waitUntil could do that, such tests failed now and then.
func TestWaitUntilGoesOn(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, application(t))+routes.Jobs())
	p.run(`setTimeout(() => { location.href = "` + routes.Settings() + `" }, 50)`)
	p.waitUntil("the other page is there", `location.pathname === "`+routes.Settings()+`" && document.querySelector("main h1").textContent !== ""`)
}
