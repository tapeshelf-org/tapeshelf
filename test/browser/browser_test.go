// Package browser tests what only a real browser can show. "Browser tests" in
// AGENTS.md says what belongs here and how to write a test.
package browser

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/test/browser/chromium"
)

// browsers are shared by all tests, each of which has its own tabs. There are two because
// the process that manages the tabs of a browser does nearly everything in one thread, and
// the tests keep more than one busy. A third one would only need more memory.
var browsers [2]*chromium.Browser

var opened atomic.Uint32

// browser returns one of them, in turns.
func browser() *chromium.Browser { return browsers[opened.Add(1)%uint32(len(browsers))] }

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) (code int) {
	var started sync.WaitGroup
	errs := make([]error, len(browsers))
	for i := range browsers {
		started.Go(func() { browsers[i], errs[i] = chromium.Start() })
	}
	started.Wait()
	defer func() {
		for _, b := range browsers {
			if b == nil {
				continue
			}
			if err := b.Close(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				code = 1
			}
		}
	}()
	if err := errors.Join(errs...); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

// serve starts a server for one test and returns its URL.
func serve(t *testing.T, h http.Handler) string {
	server := httptest.NewServer(watch(h))
	t.Cleanup(func() {
		// It waits for its requests, and after 5 seconds it names only their connections.
		late := time.AfterFunc(4*time.Second, func() { log.Printf("%s: the server cannot close. %s", t.Name(), openRequests()) })
		defer late.Stop()
		server.Close()
	})
	return server.URL
}

// answering has the requests that the servers of all tests are answering now, for the message of a
// test that waits too long.
var answering sync.Map // from *http.Request to answer

type answer struct {
	request string
	since   time.Time
}

func watch(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answering.Store(r, answer{r.Method + " http://" + r.Host + r.RequestURI, time.Now()})
		defer answering.Delete(r)
		h.ServeHTTP(w, r)
	})
}

// openRequests lists them. Those of other tests show whether only one test stands still.
func openRequests() string {
	var open []string
	for _, a := range answering.Range {
		a := a.(answer)
		open = append(open, fmt.Sprintf("%s (%s)", a.request, time.Since(a.since).Round(time.Millisecond)))
	}
	slices.Sort(open)
	return fmt.Sprintf("The servers of all tests are answering %d requests: %s", len(open), strings.Join(open, ", "))
}

// application is tapeshelf with the routes for developers, behind the same check
// of every request as in the program. Its catalog is empty, and it has no drive.
// /dev/drive does not work: it needs a simulator from simulator.Open.
//
// The pages have the strictest content security policy that a proxy could add: no
// inline scripts or styles and no eval. What a policy blocks is an error in the
// console, so it fails the test.
func application(t *testing.T) http.Handler {
	pages, _ := newRoutes(t, nil)
	return behindGate(t, pages)
}

// newRoutes returns the pages of application for tests with another gate, and the
// queue, which runs jobs on the drives of source after jobs.Start.
func newRoutes(t *testing.T, source job.Drives) (pages http.Handler, jobs *job.Engine) {
	t.Helper()
	s := newShelf(t, source)
	return s.pages, s.jobs
}

// shelf is application with what a test needs to fill the catalog.
type shelf struct {
	pages http.Handler
	app   *app.App
	jobs  *job.Engine
	store *store.Store
	tapes *library.Library
}

func newShelf(t *testing.T, source job.Drives) *shelf {
	t.Helper()
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: source, Explain: app.Explain})
	a := app.New(log, st, registry, jobs, app.Versions{})
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a.UseSettings(current)
	tapes := library.New(st, bus, current)
	a.UseLibrary(tapes)
	a.UseCatalog(catalog.New(st), nil)
	a.UseCollections(collection.New(st, bus, storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})))
	a.UseLabels(printing.New(st, bus, tapes, current))
	a.UseSetup(setuptest.Done(t, st, bus))
	return &shelf{web.Routes(log, a, bus, &simulator.Simulator{}), a, jobs, st, tapes}
}

func behindGate(t *testing.T, routes http.Handler) http.Handler {
	h := newGate(t).Middleware(routes)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'")
		h.ServeHTTP(w, r)
	})
}

// newGate returns the gate of an instance without sign-in. It refuses requests
// from other websites.
func newGate(t *testing.T) *access.Gate {
	t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return access.NewGate(func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) }, nil, "")
}

// patience is how long a test waits for something outside the page. It takes milliseconds; the
// rest is for a machine that is busy with other things. Without a limit, one thing that never
// comes would stop all the tests, and nobody would learn what it was.
const patience = 30 * time.Second

// client is for the requests that a test makes itself.
var client = &http.Client{Timeout: patience}

// receive returns the next value from a channel. The text says what comes there, as in "the
// request of the button"; it is in the message if nothing comes.
func receive[T any](t *testing.T, what string, from <-chan T) T {
	t.Helper()
	return receiveUntil(t, what, from, func(T) bool { return true })
}

// receiveUntil is receive for the first value that is the right one. The limit is for all of
// them together.
func receiveUntil[T any](t *testing.T, what string, from <-chan T, right func(T) bool) T {
	t.Helper()
	late := time.After(patience)
	for {
		select {
		case v := <-from:
			if right(v) {
				return v
			}
		case <-late:
			t.Fatalf("%s did not come within %s", what, patience)
		}
	}
}

// give gives a value to whoever reads the channel. The text says who that is.
func give[T any](t *testing.T, who string, to chan<- T, v T) {
	t.Helper()
	select {
	case to <- v:
	case <-time.After(patience):
		t.Fatalf("%s did not take the value within %s", who, patience)
	}
}

// waitForEnd waits until everything in a group has ended.
func waitForEnd(t *testing.T, what string, group *sync.WaitGroup) {
	t.Helper()
	all := make(chan struct{})
	go func() { defer close(all); group.Wait() }()
	receive(t, "the end of "+what, all)
}

// page is a tab with a page of tapeshelf. Its methods end the test when
// something does not happen in time.
type page struct {
	t        *testing.T
	tab      *chromium.Tab
	expected []string
	allowed  []string
}

// open loads a page in a tab of its own, 1440 px wide. At the end, the test fails
// if the page had a problem: a console error, an uncaught exception, or a request
// that failed or was answered with a status of 400 or more.
func open(t *testing.T, url string) *page {
	t.Helper()
	return openSized(t, url, 1440, 800)
}

// openSized is open in a window of another size, such as that of a phone.
func openSized(t *testing.T, url string, width, height int) *page {
	t.Helper()
	tab, err := browser().OpenTab(width, height)
	if err != nil {
		t.Fatal(err)
	}
	p := &page{t: t, tab: tab}
	t.Cleanup(func() {
		defer tab.Close()
		if t.Failed() {
			t.Log(openRequests())
		}
		// After a failure, the page may never settle.
		if !t.Failed() {
			if err := tab.Settle(); err != nil {
				t.Error(err)
			}
		}
		problems := slices.DeleteFunc(tab.Problems(), func(problem string) bool {
			return slices.ContainsFunc(p.allowed, func(text string) bool { return strings.Contains(problem, text) })
		})
		for _, text := range unexpected(problems, p.expected) {
			t.Error(text)
		}
	})
	if err := tab.Open(url); err != nil {
		t.Fatal(err)
	}
	return p
}

// expect says that the page will have a problem whose text contains the given
// one, such as "/jobs/57/pause: status 409". The test fails if it does not.
func (p *page) expect(text string) { p.expected = append(p.expected, text) }

// allow is expect for a problem that only some versions of the browser report.
func (p *page) allow(text string) { p.allowed = append(p.allowed, text) }

// unexpected compares the problems of a page with the expected ones. It returns
// a message for each difference.
func unexpected(problems, expected []string) []string {
	var messages []string
	for _, problem := range problems {
		if !slices.ContainsFunc(expected, func(text string) bool { return strings.Contains(problem, text) }) {
			messages = append(messages, "the page had a problem: "+problem)
		}
	}
	for _, text := range expected {
		if !slices.ContainsFunc(problems, func(problem string) bool { return strings.Contains(problem, text) }) {
			messages = append(messages, "the page should have had this problem, but did not: "+text)
		}
	}
	return messages
}

// do does something in the page, such as chromedp.Click. The text says what, as
// in "open the menu"; it is in the message if it fails.
func (p *page) do(what string, action chromedp.Action[chromedp.Void]) {
	p.t.Helper()
	if _, err := chromium.Run(p.tab, what, action); err != nil {
		p.t.Fatal(err)
	}
}

// waitUntil waits until a JavaScript expression is true. It looks again before
// each frame. If another page loads meanwhile, it goes on there. But it does not
// know that another page is about to load, so the expression must be false on the
// old one.
//
// The scripts of a page run after its HTML is there, and what happens before that is lost, such as a
// change of a field. So the expression counts only when they have run.
func (p *page) waitUntil(what, expression string) {
	p.t.Helper()
	// chromedp.Poll needs eval, which the policy of the pages forbids.
	look := chromedp.Evaluate[chromedp.Void](`new Promise((done, failed) => {
		const look = () => {
			try {
				if (performance.getEntriesByType("navigation")[0].domContentLoadedEventEnd > 0 && (`+expression+`)) return done();
			} catch (e) {
				if (document.readyState !== "loading") return failed(e);
			}
			requestAnimationFrame(look);
		};
		look();
	})`, chromedp.EvalAwaitPromise)
	_, err := chromium.Run(p.tab, "wait until "+what, look)
	for range 3 {
		if err == nil || !leftPage(err) {
			break
		}
		_, err = chromium.Run(p.tab, "wait until "+what, look)
	}
	if err != nil {
		p.t.Fatal(err)
	}
}

// leftPage says whether the browser gave up a script because its page was replaced.
func leftPage(err error) bool {
	return slices.ContainsFunc([]string{"Inspected target navigated", "Execution context was destroyed", "Cannot find context"},
		func(text string) bool { return strings.Contains(err.Error(), text) })
}

// run runs JavaScript in the page, to prepare something.
func (p *page) run(script string) {
	p.t.Helper()
	p.do("run "+script, chromedp.Evaluate[chromedp.Void](script, chromedp.EvalAwaitPromise))
}

// click clicks the first element that a CSS selector finds. The mouse goes to where the element is
// at first, so click waits until it has been in one place for a few frames: when the notice about
// the connection goes, for example, everything below it moves.
//
// The page can still move between the look at the place and the press, as when a message of the
// stream takes the box about a scan away. A person sees that and moves the mouse too, so click looks
// again. Without that, the press would hit something else, and what is typed next would go nowhere.
func (p *page) click(selector string) {
	p.t.Helper()
	for range 10 {
		p.waitUntil(selector+" is in one place", fmt.Sprintf(`(() => {
			const element = document.querySelector(%q);
			const { x, y, width, height } = element?.checkVisibility({ visibilityProperty: true }) && element.getClientRects()[0] || {};
			const place = [%[1]q, x, y, width, height].join();
			window.inPlace = window.inPlace?.place === place ? { place, frames: window.inPlace.frames + 1 } : { place, frames: 0 };
			if (x === undefined || window.inPlace.frames < 3) return false;
			delete window.inPlace;
			return true;
		})()`, selector))
		x, y := p.aim(selector)
		if p.clickAt(selector, x, y) {
			return
		}
	}
	p.t.Fatalf("click %s: the page has moved each time before the press", selector)
}

// aim returns the place for a click on an element: the center of its first box, because a link can
// go on in the next line. It scrolls only if the element is not visible.
func (p *page) aim(selector string) (x, y float64) {
	p.t.Helper()
	at := value[[]float64](p, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		element.scrollIntoViewIfNeeded();
		const r = element.getClientRects()[0];
		return [r.x + r.width / 2, r.y + r.height / 2];
	})()`, selector))
	return at[0], at[1]
}

// clickAt clicks at a place that aim has returned. If the element is not there any more when the
// button goes down, the page gets nothing of the click, and clickAt returns false.
func (p *page) clickAt(selector string, x, y float64) bool {
	p.t.Helper()
	p.run(fmt.Sprintf(`(() => {
		const parts = ["pointerdown", "mousedown", "pointerup", "mouseup", "click"];
		let missed;
		const look = (e) => {
			if (missed === undefined) {
				const r = document.querySelector(%q)?.getBoundingClientRect();
				missed = !r || e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
			}
			if (!missed) return;
			e.preventDefault();
			e.stopImmediatePropagation();
		};
		for (const part of parts) addEventListener(part, look, true);
		window.clickMissed = () => {
			for (const part of parts) removeEventListener(part, look, true);
			delete window.clickMissed;
			return missed === true;
		};
	})()`, selector))
	p.do("click "+selector, chromedp.MouseClickXY(x, y))
	missed, err := chromium.Run(p.tab, "see what the click on "+selector+" has hit", chromedp.Evaluate[bool](`window.clickMissed?.() ?? false`))
	if err != nil && !leftPage(err) { // a click that opens another page has hit
		p.t.Fatal(err)
	}
	return !missed
}

// value returns the value of a JavaScript expression. It waits for a promise.
func value[T any](p *page, expression string) T {
	p.t.Helper()
	v, err := chromium.Run(p.tab, "evaluate "+expression, chromedp.Evaluate[T](expression, chromedp.EvalAwaitPromise))
	if err != nil {
		p.t.Fatal(err)
	}
	return v
}
