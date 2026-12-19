package browser

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

const (
	stream       = "GET /dev/ui/events"
	noConnection = `!document.querySelector("#shell-connection").hidden`
)

// expectNoServer says that the page will notice that the server is gone.
func (p *page) expectNoServer() {
	p.expect("/dev/ui/events: net::ERR_")
	p.expect("htmx:sse:error: Failed to fetch")
}

// TestStream follows a job in two tabs. One message changes two fragments, and
// begins with one that is not on the page.
func TestStream(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p, other := openDemo(t, url), openDemo(t, url)
	p.run(`window.card = document.querySelector("#devui-job")`)

	p.click(button(step))
	p.waitUntil("the answer is there", shows(card, "step 1"))
	other.waitUntil("the update is there", shows(card, "step 1"))

	p.run(`window.messages = 0; document.addEventListener("htmx:sse:after:message", () => messages++)`)
	act(t, url, finish)
	p.waitUntil("the message is there", `messages === 1`)
	if !value[bool](p, shows(card, "Family archive Vol. 1")+" && !"+shows(queue, "Family archive Vol. 1")) {
		t.Error("one message did not change both fragments")
	}
	if !value[bool](p, `window.card === document.querySelector("#devui-job")`) {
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
		document.querySelector("#devui-job input").focus();
		document.querySelector("#devui-job input").value = "half a na";
	})()`)

	s.Stop()
	p.waitUntil("the page says that the server is gone", noConnection)
	p.waitUntil("it has tried three times", `attempts.length >= 4`)
	second := record(application(t))
	s.Start(second)
	p.waitUntil("the page is current", shows(card, "step 0"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	p.waitUntil("the lazy section is loaded", shows("#devui-lazy", "48,210 files"))
	act(t, s.URL, step)
	p.waitUntil("updates arrive again", shows(card, "step 1"))

	if got, want := value[string](p, `window.loaded + " " + document.querySelector("#devui-job input").value + " " + (document.activeElement.name)`), "once half a na name"; got != want {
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

// TestLostConnection cuts the connection. The server still knows what the page has
// missed.
func TestLostConnection(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	s := serveRestartable(t, app)
	p := openDemo(t, s.URL)
	p.expect("/dev/ui/events: net::ERR_")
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
	p.expect("/dev/ui/events: status 503")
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
	if n := len(app.all("GET " + routes.DevUIFragment("devui-lazy"))); n != 1 {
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
	<-app.all(stream)[0].Context().Done() // the browser has closed it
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
	lazy := "GET " + routes.DevUIFragment("devui-lazy")
	// start opens the catalogue on a server that answers the lazy section with
	// broken until repair is called.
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
			app.ServeHTTP(w, r)
		}))
		return open(t, url+routes.DevUI()), func() { repaired.Store(true) }, requests
	}
	t.Run("no answer", func(t *testing.T) {
		t.Parallel()
		p, repair, _ := start(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
		p.expect("devui-lazy: net::ERR_")
		p.expect("htmx:error: Failed to fetch")
		p.waitUntil("the page says that the server is gone", noConnection)
		repair()
		p.waitUntil("the section is loaded", shows("#devui-lazy", "48,210 files"))
		p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
	})
	t.Run("an error", func(t *testing.T) {
		t.Parallel()
		p, _, requests := start(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `<div id="devui-lazy" class="error" role="alert">It is broken.</div>`)
		})
		p.expect("devui-lazy: status 500")
		p.waitUntil("the message is there", shows("#devui-lazy", "It is broken."))
		if n := requests.Load(); n != 1 || value[bool](p, `document.querySelector("#devui-lazy").hasAttribute("hx-trigger")`) {
			t.Errorf("there were %d requests, or there will be another one", n)
		}
	})
}

// TestRefused loses the sign-in while the page is open. The page must not ask all
// the time, and goes on after the user has signed in again.
func TestRefused(t *testing.T) {
	t.Parallel()
	routed := web.Routes(slog.New(slog.DiscardHandler), nil, &simulator.Simulator{})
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
	p.expect("/dev/ui/events: ")
	p.expect("htmx:sse:error")
	p.waitUntil("it has tried twice", `attempts === 3`)
	if !value[bool](p, noConnection) {
		t.Error("the page does not say that it is out of date")
	}

	p.expect("/dev/ui/57/pause: status 403")
	p.click(button(pause))
	p.waitUntil("the refusal is in the place of the card", `document.querySelector("#devui-job").role === "alert"`)

	signedOut.Store(false)
	act(t, s.URL, step)
	p.waitUntil("the page is current", shows(card, "step 1"))
	p.waitUntil("the notice is gone", `!(`+noConnection+`)`)
}
