package browser

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// "Nothing moves under the mouse" in AGENTS.md: these tests hold a button of the mouse down until
// something has arrived that changes the page.

// longestPress is how long app.js waits for the end of a press, in ms.
const longestPress = 2000

// holds prepares a page for a press that lasts as long as the test wants. On a busy machine, that
// can be longer than what app.js waits for, so only endOfLongPress ends that wait.
func (p *page) holds() {
	p.t.Helper()
	p.run(fmt.Sprintf(`(() => {
		const wait = window.setTimeout;
		window.setTimeout = (f, ms, ...rest) => {
			if (ms !== %d) return wait(f, ms, ...rest);
			window.endOfLongPress = f;
			return wait(() => {}, 1e8);
		};
		window.messages = 0; // of the stream, with a change
		document.addEventListener("htmx:sse:before:message", (e) => { if (!e.detail.message.event) messages++; });
	})()`, longestPress))
}

// mouseDown presses the button of the mouse on an element, and returns what releases it.
func (p *page) mouseDown(selector string) (up func()) {
	p.t.Helper()
	x, y := p.center(selector)
	mouse := func(what string, typ input.DispatchMouseEventType) {
		p.t.Helper()
		p.do(what, chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	}
	mouse("press the mouse on "+selector, chromedp.MousePressed)
	return func() { p.t.Helper(); mouse("release the mouse", chromedp.MouseReleased) }
}

// holdOn goes on with a press for as long as a person holds a button. What has arrived before is on
// the page by then, if nothing keeps it back.
func (p *page) holdOn() { p.t.Helper(); p.run(`new Promise((done) => setTimeout(done, 150))`) }

// arrived is an expression that is true when the browser has so many complete answers of an address.
func arrived(url string, n int) string {
	return fmt.Sprintf(`performance.getEntriesByName(new URL(%q, location).href).length >= %d`, url, n)
}

// TestAClickWhileThePlanMoves types the number of blank tapes and then clicks the arrow of a
// collection. The press takes the focus from the field, which saves itself, and the new text about
// the tapes moves the arrow before the button is up. The stream does the same when the number
// changes elsewhere.
func TestAClickWhileThePlanMoves(t *testing.T) {
	t.Parallel()
	const (
		order = `[...document.querySelectorAll("#setup-plan-order ol > li")].map(e => e.id.replace("setup-plan-", "")).join(" ")`
		up    = "#setup-plan-music [aria-label^='Move up']"
		place = `document.querySelector("#setup-plan-order").getBoundingClientRect().y`
		count = `document.querySelector("#setup-plan [name=count]")`
	)
	for name, silent := range map[string]bool{"with the answer": true, "with a message": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := newNAS(t)
			for _, name := range []string{"Films", "Music"} {
				n.put(name + "/a")
				if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, []collection.NewFolder{{Path: filepath.Join(n.root, name), IncludeSubfolders: true}}); err != nil {
					t.Fatal(err)
				}
			}
			pages := behindGate(t, web.Routes(n.log, n.app, n.bus, nil))
			p := open(t, serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if silent && r.URL.Path == "/events" {
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				pages.ServeHTTP(w, r)
			}))+routes.SetupPlan())
			p.waitUntil("the plan is there", order+` === "films music"`)
			p.holds()
			before := value[float64](p, place)

			var release func()
			if silent {
				p.run(count + `.select()`)
				p.press("5")
				release = p.mouseDown(up)
				p.waitUntil("the answer is in the browser", arrived(routes.BlankTapes(), 1))
			} else {
				release = p.mouseDown(up)
				if _, err := n.app.SetBlankTapes(t.Context(), 5); err != nil {
					t.Fatal(err)
				}
				p.waitUntil("the message is in the browser", `messages > 0`)
			}
			p.holdOn()
			if at := value[float64](p, place); at != before {
				t.Errorf("the plan goes from %v to %v under the mouse", before, at)
			}
			release()
			p.waitUntil("Music has moved", order+` === "music films"`)
			p.waitUntil("the number is there", count+`.value === "5"`)
			if at := value[float64](p, place); at == before {
				t.Error("the plan is where it was, so this test shows nothing")
			}
		})
	}
}

// TestThePageGoesOnAfterAPress has changes from elsewhere during a press on the demo. Whatever
// ends the press, the page then has all of them.
func TestThePageGoesOnAfterAPress(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		end  func(p *page, release func())
		want string // of the card afterwards, besides the two steps
	}{
		{"a click", func(_ *page, release func()) { release() }, "Resume"},
		{"a release without a click", func(p *page, _ func()) {
			p.run(`document.body.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, isPrimary: true, pointerType: "mouse" }))`)
		}, "Pause"},
		{"a press that never ends", func(p *page, _ func()) { p.run(`endOfLongPress()`) }, "Pause"},
		{"another window", func(p *page, _ func()) { p.run(`dispatchEvent(new Event("blur"))`) }, "Pause"},
		{"a press that the browser takes away", func(p *page, _ func()) {
			p.run(`document.body.dispatchEvent(new PointerEvent("pointercancel", { bubbles: true }))`)
		}, "Pause"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := record(application(t))
			url := serve(t, app)
			p := openDemo(t, url)
			p.holds()
			release := p.mouseDown(button(pause))
			act(t, url, step)
			p.waitUntil("a message is in the browser", `messages > 0`)
			act(t, url, step)
			p.holdOn()
			if !value[bool](p, shows(card, "step 0")) {
				t.Error("the card has changed during the press")
			}
			tt.end(p, release)
			p.waitUntil("the card has both steps", shows(card, "step 2")+" && "+shows(card, tt.want))
			if tt.want == "Resume" {
				if n := len(app.all("POST " + pause)); n != 1 {
					t.Errorf("the click has sent %d requests, want 1", n)
				}
			}
			// The page does not wait any more.
			act(t, url, step)
			p.waitUntil("the next message is there", shows(card, "step 3"))
		})
	}
}

// TestAPressWithoutAServer has a stream that breaks during a press. The notice about the connection
// would move the page.
func TestAPressWithoutAServer(t *testing.T) {
	t.Parallel()
	s := serveRestartable(t, application(t))
	p := openDemo(t, s.URL)
	p.expectNoServer()
	p.holds()
	p.run(`window.broken = 0; document.addEventListener("htmx:sse:error", () => broken++)`)
	release := p.mouseDown(card)
	s.Stop()
	p.waitUntil("the page knows that the stream is broken", `broken > 0`)
	p.holdOn()
	if value[bool](p, noConnection) {
		t.Error("the notice has come during the press")
	}
	release()
	p.waitUntil("the notice is there", noConnection)
}

// TestAClickThatWaitsForItsButton: a button that is off until the answer about the last change is
// there counts the click if that answer has come during the press.
func TestAClickThatWaitsForItsButton(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	chosen := hold(app, "GET "+routes.DevUIChosen())
	p := openDemo(t, serve(t, chosen))
	openDialog(t, p)
	p.holds()
	add := "#dev-chosen " + button(routes.DevUIAction("57", "choose"))
	p.click(folder("/games") + " .tree-label")
	p.waitUntil("the button is off", `document.querySelector('`+add+`').ariaDisabled === "true"`)
	release := p.mouseDown(add)
	p.run(`window.answers = 0; new PerformanceObserver((all) => { answers += all.getEntries().filter((e) => e.name.includes("` + routes.DevUIChosen() + `")).length; }).observe({ type: "resource" })`)
	chosen.letOne(t)
	p.waitUntil("the answer is in the browser", `answers === 1`)
	p.holdOn()
	if value[bool](p, shows("#dev-chosen", "Chosen: /games")) {
		t.Error("the answer has changed the page during the press")
	}
	release()
	p.waitUntil("the dialog is gone", `!document.querySelector("#dev-dialog")`)
	if sent := app.all("POST " + routes.DevUIAction("57", "choose")); len(sent) != 1 || sent[0].PostForm.Get("folder") != "/games" {
		t.Errorf("the button has sent %d requests, or not for the folder that was chosen last", len(sent))
	}
}

// TestAClickThatMakesAnAnswerOld ticks another folder while the answer about the first one waits. The
// new question takes the place of the old one, whose answer is not shown any more.
func TestAClickThatMakesAnAnswerOld(t *testing.T) {
	t.Parallel()
	chosen := hold(application(t), "GET "+routes.DevUIChosen())
	p := openDemo(t, serve(t, chosen))
	openDialog(t, p)
	p.holds()
	p.run(`window.answers = 0; new PerformanceObserver((all) => { answers += all.getEntries().filter((e) => e.name.includes("` + routes.DevUIChosen() + `")).length; }).observe({ type: "resource" })`)
	p.click(folder("/games") + " .tree-label")
	chosen.wait(t)
	release := p.mouseDown(folder("/empty") + " .tree-label")
	chosen.letOne(t)
	p.waitUntil("the first answer is in the browser", `answers === 1`)
	release()
	chosen.wait(t)
	p.holdOn()
	if value[bool](p, shows("#dev-chosen", "/games")) {
		t.Error("the page shows an answer that knows nothing of the second folder")
	}
	chosen.letOne(t)
	p.waitUntil("the page knows both folders", shows("#dev-chosen", "/games")+" && "+shows("#dev-chosen", "/empty"))
}

// TestAFinger taps a button, and then scrolls the page. The click of a finger comes a little later
// than its end, and a finger that scrolls makes none.
func TestAFinger(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p := openDemo(t, url)
	p.do("have a touch screen", chromedp.EmulateViewport(1440, 800, chromedp.EmulateTouch))
	p.holds()

	// A real finger that is slow, as on a busy machine, would be a long press and no tap.
	finger := func(typ string) string {
		return fmt.Sprintf(`document.querySelector(%q).dispatchEvent(new PointerEvent(%q, { bubbles: true, isPrimary: true, pointerType: "touch" }));`, button(pause), typ)
	}
	p.run(finger("pointerdown"))
	act(t, url, step)
	p.waitUntil("the message is in the browser", `messages === 1`)
	p.run(finger("pointerup") + `new Promise((done) => setTimeout(() => {
		window.atTheClick = document.querySelector("#dev-job").textContent.includes("step 0");
		document.querySelector(` + "`" + button(pause) + "`" + `).click();
		done();
	}))`)
	p.waitUntil("the tap counts", shows(card, "step 1")+" && "+shows(card, "Resume"))
	if !value[bool](p, `atTheClick`) {
		t.Error("the card has changed between the finger and its click")
	}

	touch := func(typ input.DispatchTouchEventType, points ...*input.TouchPoint) {
		t.Helper()
		p.do("touch the screen", chromedp.Func(func(ctx context.Context, tab *chromedp.Target) error {
			_, err := cdp.Call(ctx, tab, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: typ, TouchPoints: append([]*input.TouchPoint{}, points...)})
			return err
		}))
	}
	x, y := p.center(card)
	touch(input.DispatchTouchEventTypeTouchStart, &input.TouchPoint{X: x, Y: y})
	for i := range 10 {
		touch(input.DispatchTouchEventTypeTouchMove, &input.TouchPoint{X: x, Y: y - float64(20*(i+1))})
	}
	act(t, url, step)
	p.waitUntil("the page changes while the finger scrolls", shows(card, "step 2"))
	touch(input.DispatchTouchEventTypeTouchEnd)
}
