package browser

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The tests in this file and in stream_test.go check the conventions of "htmx" in
// AGENTS.md with the vendored htmx, mostly on the demo at the end of /dev/ui.

const (
	card      = "#dev-job"
	cardError = "#dev-job-error"
	queue     = "#dev-queue"
)

// The actions of the demo, as requests and as buttons.
var (
	step   = routes.DevUIAction("57", "step")
	pause  = routes.DevUIAction("57", "pause")
	resume = routes.DevUIAction("57", "resume")
	finish = routes.DevUIAction("57", "finish")
	fail   = routes.DevUIAction("57", "fail")
	failed = "/dev/ui/57/fail: status 409"
)

// button returns the selector of a button of the demo.
func button(url string) string { return fmt.Sprintf("[hx-action=%q]", url) }

// shows is a JavaScript expression that is true when an element contains a text.
func shows(selector, text string) string {
	return fmt.Sprintf("document.querySelector(%q)?.textContent.includes(%q) === true", selector, text)
}

// openDemo opens the demo and waits until its event stream is open and the
// section that loads later is there.
func openDemo(t *testing.T, server string) *page {
	t.Helper()
	p := open(t, server+routes.DevUI())
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	p.waitUntil("the lazy section is loaded", shows("#dev-lazy", "48,210 files"))
	// The first action empties the sample of an error above the demo. The demo would move
	// up, perhaps between finding a button and the click.
	p.run(`document.querySelector("#dev-sample-error").replaceChildren()`)
	return p
}

// act does what a button in another tab does.
func act(t *testing.T, server, url string) {
	t.Helper()
	answer, err := client.Post(server+url, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: status %d", url, answer.StatusCode)
	}
}

// swap gives htmx an answer in the same way as the event stream.
func (p *page) swap(html string) {
	p.t.Helper()
	p.run(fmt.Sprintf(`htmx.swap({text: %q, sourceElement: document.body, swap: "none"})`, html))
}

// press types into the element that has the focus. A long text, such as the path of a
// temporary folder, comes at once, as if it was pasted: each key takes several messages to the
// browser and back, and on a busy machine a hundred of them took longer than p.do waits.
func (p *page) press(keys string) {
	p.t.Helper()
	text := strings.TrimRightFunc(keys, unicode.IsControl)
	if len(text) > longText && !strings.ContainsFunc(text, unicode.IsControl) {
		p.do("insert "+fmt.Sprintf("%q", text), chromedp.Func(func(ctx context.Context, tab *chromedp.Target) error {
			_, err := cdp.Call(ctx, tab, input.InsertText, input.InsertTextParams{Text: text})
			return err
		}))
		keys = keys[len(text):]
	}
	if keys != "" {
		p.do("press "+fmt.Sprintf("%q", keys), chromedp.KeyEvent(keys))
	}
}

const longText = 30

// doubleClick sends what a mouse sends: two clicks, and the second one says that
// it is the second.
func (p *page) doubleClick(selector string) { p.t.Helper(); p.fastClicks(selector, 2) }

// fastClicks is doubleClick with more clicks.
func (p *page) fastClicks(selector string, n int) {
	p.t.Helper()
	x, y := p.center(selector)
	for count := range n {
		p.do("click "+selector, chromedp.MouseClickXY(x, y, chromedp.ClickCount(count+1)))
	}
}

// center returns the place of the center of an element, and scrolls only if it is
// not visible.
func (p *page) center(selector string) (x, y float64) {
	p.t.Helper()
	at := value[[]float64](p, fmt.Sprintf(`(() => {
		const element = document.querySelector(%q);
		element.scrollIntoView({block: "nearest"});
		const r = element.getBoundingClientRect();
		return [r.x + r.width / 2, r.y + r.height / 2];
	})()`, selector))
	return at[0], at[1]
}

// TestPartial has the forms of <hx-partial>.
func TestPartial(t *testing.T) {
	t.Parallel()
	p := openDemo(t, serve(t, application(t)))
	for _, tt := range []struct {
		name, message string
		want          string
	}{
		{"outerHTML puts a new element in the place", `<hx-partial hx-target="#a" hx-swap="outerHTML"><p id="a">new</p></hx-partial>`,
			`<p id="a">new</p><table><tbody><tr id="b"><td>1</td></tr></tbody></table> other`},
		{"outerMorph changes the element", `<hx-partial hx-target="#a" hx-swap="outerMorph"><p id="a">new</p></hx-partial>`,
			`<p id="a">new</p><table><tbody><tr id="b"><td>1</td></tr></tbody></table> same`},
		{"without hx-swap, the fragment lands inside itself", `<hx-partial hx-target="#a"><p id="a">new</p></hx-partial>`,
			`<p id="a"><p id="a">new</p></p><table><tbody><tr id="b"><td>1</td></tr></tbody></table> same`},
		{"a row of a table", `<hx-partial hx-target="#b" hx-swap="outerMorph"><tr id="b"><td>2</td></tr></hx-partial>`,
			`<p id="a">old</p><table><tbody><tr id="b"><td>2</td></tr></tbody></table> same`},
		{"two, and one whose target is not on the page", `
			<hx-partial hx-target="#missing" hx-swap="outerMorph"><p id="missing">new</p></hx-partial>
			<hx-partial hx-target="#a" hx-swap="outerMorph"><p id="a">new</p></hx-partial>
			<hx-partial hx-target="#b" hx-swap="outerMorph"><tr id="b"><td>2</td></tr></hx-partial>`,
			`<p id="a">new</p><table><tbody><tr id="b"><td>2</td></tr></tbody></table> same`},
	} {
		p.run(`(() => {
			document.querySelector("#sample")?.remove();
			document.querySelector("main").insertAdjacentHTML("beforeend",
				'<div id="sample"><p id="a">old</p><table><tbody><tr id="b"><td>1</td></tr></tbody></table></div>');
			window.before = document.querySelector("#a");
		})()`)
		p.swap(tt.message)
		got := value[string](p, `document.querySelector("#sample").innerHTML + (document.querySelector("#a") === before ? " same" : " other")`)
		if got != tt.want {
			t.Errorf("%s: the page has\n%s, want\n%s", tt.name, got, tt.want)
		}
	}
}

// TestUpdateKeepsWhatTheUserDoes types, selects and scrolls in a fragment, and
// opens a <details>, while updates replace it.
func TestUpdateKeepsWhatTheUserDoes(t *testing.T) {
	t.Parallel()
	server := serve(t, application(t))
	p := openDemo(t, server)
	const input = `document.querySelector("#dev-job input")`
	p.run(`(() => {
		const style = new CSSStyleSheet();
		style.replaceSync("#dev-queue { height: 60px; overflow: auto }");
		document.adoptedStyleSheets.push(style);
		document.querySelector("#dev-queue").scrollTop = 30;
		document.querySelector("#shell-main").insertAdjacentHTML("beforeend", "<details id=d><summary>More</summary></details>");
		document.querySelector("#d").open = true;
		` + input + `.focus();
		` + input + `.value = "half a na";
		` + input + `.setSelectionRange(2, 4);
	})()`)
	const state = `[` + input + `.value, ` + input + `.selectionStart, ` + input + `.selectionEnd, document.activeElement === ` + input + `,
		document.querySelector("#dev-queue").scrollTop, document.querySelector("#d").open].join()`
	const want = "half a na,2,4,true,30,true"

	act(t, server, finish) // the name in the input changes, too
	p.waitUntil("the card has changed", shows(card, "#57 · Family archive Vol. 1"))
	p.waitUntil("the queue has changed", `!`+shows(queue, "Family archive"))
	p.swap(`<hx-partial hx-target="#d" hx-swap="outerMorph"><details id="d"><summary>Less</summary></details></hx-partial>`)
	if got := value[string](p, state); got != want {
		t.Errorf("after the update: %s, want %s", got, want)
	}

	// What was typed also stays when the input loses the focus, as long as the
	// server sends the same value as before.
	p.run(`document.activeElement.blur()`)
	act(t, server, step)
	p.waitUntil("step 1", shows(card, "step 1"))
	if got := value[string](p, input+".value"); got != "half a na" {
		t.Errorf("after the update without the focus: %q, want what was typed", got)
	}

	// The reason against outerHTML.
	p.run(input + `.focus()`)
	p.swap(`<hx-partial hx-target="#dev-rename" hx-swap="outerHTML"><form id="dev-rename"><input value="sent"></form></hx-partial>`)
	if got := value[string](p, input+`.value + " " + document.activeElement.tagName`); got != "sent BODY" {
		t.Errorf("after outerHTML: %q, so it keeps the text or the focus now", got)
	}
	p.swap(`<hx-partial hx-target="#dev-queue" hx-swap="outerHTML"><section id="dev-queue"><p>a</p><p>b</p><p>c</p><p>d</p></section></hx-partial>`)
	if got := value[float64](p, `document.querySelector("#dev-queue").scrollTop`); got != 0 {
		t.Errorf("after outerHTML: scrolled to %v, so it keeps the position now", got)
	}
}

// TestFocusedButton checks that a button never turns into another one under the
// finger of the user.
func TestFocusedButton(t *testing.T) {
	t.Parallel()
	server := record(application(t))
	url := serve(t, server)
	p := openDemo(t, url)

	p.do("focus a button that stays", chromedp.Focus(chromedp.CSS(card+" "+button(step))))
	act(t, url, pause)
	p.waitUntil("the card says paused", shows(card, "Resume"))
	if !value[bool](p, fmt.Sprintf(`document.activeElement.matches(%q)`, button(step))) {
		t.Error("the button has lost the focus, although it is still there")
	}

	p.do("focus a button that disappears", chromedp.Focus(chromedp.CSS(button(resume))))
	act(t, url, resume)
	p.waitUntil("the card says running", shows(card, "Pause"))
	p.press(kb.Enter)
	if got := value[string](p, `document.activeElement.tagName`); got != "BODY" {
		t.Errorf("the focus is on %s, want none", got)
	}
	p.press(kb.Tab)
	if !value[bool](p, fmt.Sprintf(`document.activeElement.matches(%q)`, button(finish))) {
		t.Errorf("Tab continues at %s, want the button after the one that disappeared", value[string](p, `document.activeElement.outerHTML`))
	}
	if n := len(server.all("POST " + pause)); n != 1 {
		t.Errorf("the key press has paused the job")
	}
}

// TestError shows an error next to the fragment. It stays there, whatever the event
// stream does to the fragment, until the user does something else.
func TestError(t *testing.T) {
	t.Parallel()
	server := serve(t, application(t))
	p := openDemo(t, server)
	p.expect(failed)
	p.do("focus the button", chromedp.Focus(chromedp.CSS(button(fail))))
	p.press(kb.Enter)
	p.waitUntil("the message is there", shows(cardError, "Job 57 is not running."))
	if !value[bool](p, fmt.Sprintf(`document.activeElement.matches(%q)`, button(fail))) {
		t.Error("the button has lost the focus")
	}
	// It is in sight, although the page is longer than the window.
	if !value[bool](p, `(() => { const r = document.querySelector("`+cardError+`").getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight && r.height > 0 })()`) {
		t.Error("the message is outside the window")
	}
	act(t, server, step)
	p.waitUntil("the update is there", shows(card, "step 1"))
	if !value[bool](p, shows(cardError, "Job 57 is not running.")) {
		t.Error("the update has removed the message")
	}
	p.click(button(step))
	p.waitUntil("step 2", shows(card, "step 2"))
	p.waitUntil("the message is gone", `document.querySelector("`+cardError+`").getBoundingClientRect().height === 0`)
}

// TestErrorOfAForm types something that the server refuses. The text stays, also when
// the stream changes the rest of the page.
func TestErrorOfAForm(t *testing.T) {
	t.Parallel()
	server := serve(t, application(t))
	p := openDemo(t, server)
	const text = "a note with more than 20 letters"
	p.expect("/dev/ui/57/note: status 400")
	p.run(`document.querySelector("#dev-note input").focus()`)
	p.press(text)
	p.click("#dev-note button")
	p.waitUntil("the message is there", shows("#dev-note-error", "longer than 20 letters"))
	act(t, server, step)
	p.waitUntil("the update is there", shows(card, "step 1"))
	if got := value[string](p, `document.querySelector("#dev-note input").value`); got != text {
		t.Errorf("the input has %q, want what the user has typed", got)
	}
	p.run(`document.querySelector("#dev-note input").select()`)
	p.press("short" + kb.Enter)
	p.waitUntil("the note is saved", shows("#dev-note", "Saved."))
	if got := value[string](p, `document.querySelector("#dev-note-error").textContent`); got != "" {
		t.Errorf("after a success, the message is still %q", got)
	}
}

// TestAnswerAndUpdate has the answer of an action and the event about the same
// change in both orders.
func TestAnswerAndUpdate(t *testing.T) {
	t.Parallel()
	answered := func(p *page) {
		p.run(`document.addEventListener("htmx:finally:request", () => window.answered = true)`)
	}
	t.Run("the update is first", func(t *testing.T) {
		t.Parallel()
		h := hold(application(t), "POST "+pause)
		p := openDemo(t, serve(t, h))
		answered(p)
		p.click(button(pause))
		p.waitUntil("the update is there", shows(card, "Resume"))
		close(h.release)
		p.waitUntil("the answer is there", `window.answered`)
		if n := value[int](p, `document.querySelectorAll("#dev-job").length`); n != 1 || !value[bool](p, shows(card, "Resume")) {
			t.Errorf("there are %d cards, or the card does not say that the job is paused", n)
		}
	})
	// The answer says that the job is paused. Somebody has resumed it since.
	t.Run("the answer is older than the update", func(t *testing.T) {
		t.Parallel()
		h := hold(application(t), "POST "+pause)
		url := serve(t, h)
		p := openDemo(t, url)
		answered(p)
		p.click(button(pause))
		h.wait(t)
		p.waitUntil("the card says paused", shows(card, "Resume"))
		act(t, url, resume)
		p.waitUntil("the card says running", shows(card, "Pause"))
		close(h.release)
		p.waitUntil("the answer is there", `window.answered`)
		if !value[bool](p, shows(card, "Pause")) {
			t.Error("the answer has replaced a newer state of the card")
		}
	})
	t.Run("the answer is first", func(t *testing.T) {
		t.Parallel()
		app := application(t)
		url := serve(t, app)
		p := openDemo(t, url)
		// The stream waits while the message is handled.
		p.run(`document.addEventListener("htmx:sse:before:message", (e) =>
			e.detail.waitUntil(new Promise((done) => { window.update = done })), {once: true})`)
		p.click(button(pause))
		p.waitUntil("the answer is there", shows(card, "Resume"))
		p.waitUntil("the update waits", `window.update`)
		p.run(`document.addEventListener("htmx:sse:after:message", () => window.updated = true); update()`)
		p.waitUntil("the update is there", `window.updated`)
		if !value[bool](p, shows(card, "Resume")) {
			t.Error("the card does not say that the job is paused")
		}
	})
	// The message still says that the job is paused, but the user has resumed it.
	t.Run("the update is older than the answer", func(t *testing.T) {
		t.Parallel()
		p := openDemo(t, serve(t, application(t)))
		p.run(`document.addEventListener("htmx:sse:before:message", (e) =>
			e.detail.waitUntil(new Promise((done) => { window.update = done })), {once: true})`)
		p.click(button(pause))
		p.waitUntil("the card says paused", shows(card, "Resume"))
		p.waitUntil("the update waits", `window.update`)
		p.click(button(resume))
		p.waitUntil("the card says running", shows(card, "Pause"))
		p.run(`document.addEventListener("htmx:sse:after:message", () => window.after ??= ` + shows(card, "Pause") + `); update()`)
		p.waitUntil("the update is there", `window.after !== undefined`)
		if !value[bool](p, `window.after`) {
			t.Error("the update has replaced a newer state of the card")
		}
	})
	t.Run("an error after an update", func(t *testing.T) {
		t.Parallel()
		h := hold(application(t), "POST "+fail)
		url := serve(t, h)
		p := openDemo(t, url)
		p.expect(failed)
		p.click(button(fail))
		h.wait(t)
		act(t, url, step)
		p.waitUntil("the update is there", shows(card, "step 1"))
		close(h.release)
		p.waitUntil("the message is there", shows(cardError, "Job 57 is not running."))
		if !value[bool](p, shows(card, "step 1")) {
			t.Error("the error has replaced the card")
		}
	})
	// The other reason against outerHTML: htmx drops an answer whose target is
	// not in the page any more, and with it the error.
	t.Run("an error after an update with outerHTML", func(t *testing.T) {
		t.Parallel()
		h := hold(application(t), "POST "+fail)
		p := openDemo(t, serve(t, h))
		answered(p)
		p.expect(failed)
		p.click(button(fail))
		h.wait(t)
		p.swap(`<hx-partial hx-target="#dev-job" hx-swap="outerHTML"><section id="dev-job">new</section></hx-partial>`)
		close(h.release)
		p.waitUntil("the answer is there", `window.answered`)
		if got := value[string](p, `document.querySelector("#dev-job").textContent + document.querySelector("#dev-job-error").textContent`); got != "new" {
			t.Errorf("the card and the message say %q, so outerHTML does not lose errors any more", got)
		}
	})
}

func TestDoubleClick(t *testing.T) {
	t.Parallel()
	t.Run("fast server", func(t *testing.T) {
		t.Parallel()
		app := record(application(t))
		p := openDemo(t, serve(t, app))
		p.doubleClick(button(pause))
		p.waitUntil("the card says paused", shows(card, "Resume"))
		if n := len(app.all("POST " + resume)); n != 0 {
			t.Error("the second click has resumed the job")
		}
		// Keys do not have this problem: each press is meant. But the stream can be faster
		// than the answer, and until that is there, the button ignores the next key.
		p.run(`window.answers = 0; document.addEventListener("htmx:finally:request", (e) => {
			if (e.detail.ctx.request.action.endsWith("/step")) answers++;
		})`)
		p.do("focus the button", chromedp.Focus(chromedp.CSS(button(step))))
		p.press(kb.Enter)
		p.waitUntil("step 1 and the answer", shows(card, "step 1")+" && window.answers === 1")
		p.press(kb.Enter)
		p.waitUntil("step 2", shows(card, "step 2"))
	})
	// The answer is there before the second click, and another button has come under the mouse.
	t.Run("between the clicks", func(t *testing.T) {
		t.Parallel()
		app := record(application(t))
		p := openDemo(t, serve(t, app))
		x, y := p.center(button(pause))
		p.do("click once", chromedp.MouseClickXY(x, y))
		p.waitUntil("the card says paused", shows(card, "Resume"))
		p.do("click for the second time", chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
		p.click(button(step))
		p.waitUntil("step 1", shows(card, "step 1"))
		if n := len(app.all("POST " + resume)); n != 0 {
			t.Error("the second click has resumed the job")
		}
	})
	t.Run("slow server", func(t *testing.T) {
		t.Parallel()
		h := hold(application(t), "POST "+step)
		app := record(h)
		p := openDemo(t, serve(t, app))
		p.click(button(step))
		h.wait(t)
		p.waitUntil("the button shows that it works", fmt.Sprintf(`document.querySelector(%q).matches(".htmx-request") || %s`, button(step), shows(card, "step 1")))
		p.click(button(step))
		close(h.release)
		p.waitUntil("step 1", shows(card, "step 1"))
		p.click(button(pause))
		p.waitUntil("the card says paused", shows(card, "Resume"))
		if n := len(app.all("POST " + step)); n != 1 {
			t.Errorf("there were %d requests, want 1", n)
		}
	})
}

func TestConfirm(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p := openDemo(t, url)

	asked := make(chan string, 1)
	p.tab.OnDialog(func(question string) bool { asked <- question; return false })
	p.click(button(finish))
	if got, want := receive(t, "the question", asked), "Finish the job? The next one starts."; got != want {
		t.Errorf("the question is %q, want %q", got, want)
	}
	// The page stands still while the question is open. The update comes after the
	// answer, and the action is not lost.
	p.tab.OnDialog(func(string) bool { act(t, url, step); return true })
	p.click(button(finish))
	p.waitUntil("the next job has started", shows(card, "Family archive Vol. 1"))
	if n := len(app.all("POST " + finish)); n != 1 {
		t.Errorf("there were %d requests, want 1: none after No", n)
	}
}

func TestForm(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	p := openDemo(t, serve(t, app))
	rename := "POST " + routes.DevUIAction("57", "rename")
	const input = card + " input"

	p.run(fmt.Sprintf(`document.querySelector(%q).value = ""`, input))
	p.click("#dev-rename button")
	p.run(fmt.Sprintf(`document.querySelector(%q).focus()`, input))
	p.press("PS5 & PS4" + kb.Enter)
	p.waitUntil("the card has the new name", shows(card, "#57 · PS5 & PS4"))
	sent := app.all(rename)
	if len(sent) != 1 {
		t.Fatalf("there were %d requests, want 1: none while the required field is empty", len(sent))
	}
	// The gate refuses a request without this, unless it is not from a browser.
	if got := sent[0].Header.Get("Sec-Fetch-Site"); got != "same-origin" {
		t.Errorf("the request says that it comes from %q, want same-origin", got)
	}
}

// TestSortableList moves an entry with the keyboard, and then back with the mouse.
func TestSortableList(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	url := serve(t, app)
	p, other := openDemo(t, url), openDemo(t, url)
	p.holds() // so only the drag itself ends the wait for the end of the press
	// Without the copy that follows the mouse.
	const order = `[...document.querySelectorAll("#dev-queue li:not(.sortable-fallback)")].map(e => e.id.slice(-2)).join()`
	handle := func(id string) string { return queue + "-" + id + " .sortable-handle" }
	mouse := func(typ input.DispatchMouseEventType, x, y float64) {
		t.Helper()
		p.do("move the mouse", chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	}

	p.do("focus an arrow", chromedp.Focus(chromedp.CSS(queue+"-60 [aria-label^='Move up']")))
	for _, want := range []string{"58,60,59", "60,58,59"} {
		// The focus moves with the entry, so the next key press moves it further.
		p.press(kb.Enter)
		for _, tab := range []*page{p, other} {
			tab.waitUntil("the entry has moved", order+fmt.Sprintf(` === %q`, want))
		}
	}

	// At the top, the button does nothing, but a key press later can still come from it.
	p.press(kb.Enter)
	if !value[bool](p, `document.activeElement.matches("#dev-queue-60 [aria-label^='Move up'][aria-disabled=true]")`) {
		t.Errorf("the focus is on %s", value[string](p, `document.activeElement.outerHTML`))
	}
	if n := len(app.all("POST " + routes.DevUIAction("60", "move"))); n != 2 {
		t.Errorf("there were %d requests to move the entry, want 2", n)
	}

	_, down := p.center(handle("59"))
	x, y := p.center(handle("60"))
	mouse(chromedp.MousePressed, x, y)
	for i := range 10 {
		mouse(chromedp.MouseMoved, x, y+(down-y+10)*float64(i+1)/10)
		if i == 4 {
			// An update does not disturb the list, but reaches the rest of the page.
			act(t, url, finish)
			p.waitUntil("the card has changed", shows(card, "Copy of T006"))
		}
	}
	p.waitUntil("the list shows the new order", order+` === "58,59,60"`)
	mouse(chromedp.MouseReleased, x, down+10)
	for _, tab := range []*page{p, other} {
		tab.waitUntil("the list has the state of the server", order+` === "58,59"`)
	}
	if got := app.all("PUT " + routes.DevUIQueue()); len(got) != 1 || strings.Join(got[0].PostForm["item"], ",") != "58,59,60" {
		t.Errorf("the list has sent %d orders, or not the one that it showed", len(got))
	}
	p.click(button(routes.DevUIEntry("58")))
	p.waitUntil("the entry is gone", order+` === "59"`)
}

// TestEveryPressOfAnArrowCounts: the stream often shows the first step before the request has
// its answer, and somebody presses again. The button must not ignore that, as others do.
func TestEveryPressOfAnArrowCounts(t *testing.T) {
	t.Parallel()
	move := "POST " + routes.DevUIAction("60", "move")
	app := record(application(t))
	h := hold(app, move)
	p := openDemo(t, serve(t, h))
	const order = `[...document.querySelectorAll("#dev-queue li")].map(e => e.id.slice(-2)).join()`

	p.run(`window.ended = 0; document.addEventListener("htmx:finally:request", (e) => { if (e.target.matches("button")) window.ended++ })`)
	p.do("focus an arrow", chromedp.Focus(chromedp.CSS(queue+"-60 [aria-label^='Move up']")))
	p.press(kb.Enter)
	h.wait(t)
	p.waitUntil("the stream has shown the first step", order+` === "58,60,59"`)
	p.press(kb.Enter)
	p.press(kb.Enter) // one too many: the entry is at the top before its turn comes
	close(h.release)
	p.waitUntil("the entry has made both steps", order+` === "60,58,59" && window.ended === 3`)
	if n := len(app.all(move)); n != 2 {
		t.Errorf("there were %d requests, want 2", n)
	}
	if focus := value[string](p, `document.activeElement.ariaLabel + " " + document.activeElement.ariaDisabled`); !strings.HasPrefix(focus, "Move up") || !strings.HasSuffix(focus, " true") {
		t.Errorf("the focus is on %q", focus)
	}
}

// refuseOrder answers the new order of a list with an error.
func refuseOrder(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			r.Method, r.URL.Path = http.MethodPost, routes.DevUIAction("57", "fail")
		}
		h.ServeHTTP(w, r)
	})
}

// TestRefusedChangesAreTakenBack drags an entry and changes a form, which both show the
// change before the server has agreed.
func TestRefusedChangesAreTakenBack(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	p := openDemo(t, serve(t, refuseOrder(app)))
	p.expect(routes.DevUIQueue() + ": status 409")
	p.expect(routes.DevUIAction("57", "copies") + ": status 400")
	const order = `[...document.querySelectorAll("#dev-queue li:not(.sortable-fallback)")].map(e => e.id.slice(-2)).join()`
	x, y := p.center(queue + "-60 .sortable-handle")
	_, up := p.center(queue + "-58 .sortable-handle")
	mouse := func(typ input.DispatchMouseEventType, y float64) {
		t.Helper()
		p.do("move the mouse", chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	}
	mouse(chromedp.MousePressed, y)
	for i := range 10 {
		mouse(chromedp.MouseMoved, y+(up-y-10)*float64(i+1)/10)
	}
	p.waitUntil("the list shows the new order", order+` === "60,58,59"`)
	mouse(chromedp.MouseReleased, up-10)
	p.waitUntil("the list is as it was, with the reason", order+` === "58,59,60" && `+shows(queue+"-error", "not running"))

	const copies, later = "#dev-instant [name=copies]", "#dev-instant [name=later]"
	state := func(want string) string {
		return fmt.Sprintf(`document.querySelector(%q).value + " " + document.querySelector(%q).checked === %q`, copies, later, want)
	}
	p.click(later)
	p.waitUntil("the server has it", shows("#dev-instant", "Later.")+" && "+state("1 true"))
	typeOver := func(number string) {
		p.run(fmt.Sprintf(`document.querySelector(%q).select()`, copies))
		p.press(number + kb.Enter)
	}
	typeOver("7")
	p.waitUntil("the form has its old value, with the reason", shows("#dev-instant-error", "1 to 3")+" && "+state("1 true"))
	typeOver("2")
	p.waitUntil("the server has the number", shows("#dev-instant", "The server has 2.")+" && "+state("2 true"))
	p.click(later)
	p.waitUntil("the server has both", "!"+shows("#dev-instant", "Later.")+" && "+state("2 false"))
	if focus := value[string](p, `document.activeElement.name`); focus != "later" {
		t.Errorf("the focus is on %q", focus)
	}
	// Enter in a number is a change and not a submit too.
	if n := len(app.all("POST " + routes.DevUIAction("57", "copies"))); n != 4 {
		t.Errorf("there were %d requests for 4 changes", n)
	}
}

// echo answers requests to /echo with what it got, and to /nothing with 204.
func echo(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tapeshelf", "1") // without it, app.js takes this for a proxy
		if r.URL.Path == "/nothing" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/echo" {
			h.ServeHTTP(w, r)
			return
		}
		r.ParseForm()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "%s %s", r.Method, r.Form.Encode())
	})
}

// TestAttributes has attributes that behave differently from htmx 2.
func TestAttributes(t *testing.T) {
	t.Parallel()
	p := openDemo(t, serve(t, echo(application(t))))
	for _, tt := range []struct {
		name, html, out, in string // the text of #out and of the button afterwards
	}{
		{"nothing is inherited", `<div hx-target="#out"><button id="b" hx-post="/echo">go</button></div>`, "", "POST "},
		{"except with :inherited", `<div hx-target:inherited="#out"><button id="b" hx-post="/echo">go</button></div>`, "POST ", "go"},
		{"hx-method", `<button id="b" hx-action="/echo" hx-method="delete" hx-target="#out">go</button>`, "DELETE ", "go"},
		{"a button sends its value", `<button id="b" name="to" value="up" hx-post="/echo" hx-target="#out">go</button>`, "POST to=up", "go"},
		{"but not inside a form, which is sent instead", `<form><input name="a" value="1"><button type="button" id="b" name="to" value="up" hx-post="/echo" hx-target="#out">go</button></form>`, "POST a=1", "go"},
		{"hx-vals is sent in both cases", `<form><input name="a" value="1"><button type="button" id="b" hx-vals='{"to":"up"}' hx-post="/echo" hx-target="#out">go</button></form>`, "POST a=1&to=up", "go"},
		{"DELETE does not send the form", `<form><input name="a" value="1"><button type="button" id="b" hx-delete="/echo" hx-target="#out">go</button></form>`, "DELETE ", "go"},
		{"nor does GET", `<form><input name="a" value="1"><button type="button" id="b" hx-get="/echo" hx-target="#out">go</button></form>`, "GET ", "go"},
		{"204 changes nothing", `<button id="b" hx-post="/nothing">go</button>`, "", "go"},
		{"hx-ignore turns htmx off", `<div hx-ignore><button id="b" hx-post="/echo" hx-target="#out">go</button></div>`, "", "go"},
	} {
		p.run(fmt.Sprintf(`(() => {
			document.querySelector("#sample")?.remove();
			document.querySelector("main").insertAdjacentHTML("beforeend", '<div id="sample"><p id="out"></p>' + %q + "</div>");
			htmx.process(document.querySelector("#sample"));
		})()`, tt.html))
		p.click("#b")
		if err := p.tab.Settle(); err != nil {
			t.Fatal(err)
		}
		if tt.out+tt.in != "go" {
			p.waitUntil(tt.name+": an answer is there", `document.querySelector("#sample").textContent.match(/POST|DELETE|GET/)`)
		}
		got := value[[]string](p, `["#out", "#b"].map(s => document.querySelector(s).textContent)`)
		if want := []string{tt.out, tt.in}; !slices.Equal(got, want) {
			t.Errorf("%s: the target and the button say %q, want %q", tt.name, got, want)
		}
	}

	// hx-disable does not mean what it meant in htmx 2, and takes the focus away.
	p.run(`(() => {
		document.querySelector("#sample").innerHTML = '<p id="out"></p><button id="b" hx-post="/echo" hx-target="#out" hx-disable="this">go</button>';
		htmx.process(document.querySelector("#sample"));
		document.addEventListener("htmx:before:request", () => window.disabled = document.querySelector("#b").disabled);
	})()`)
	p.do("focus the button", chromedp.Focus(chromedp.CSS("#b")))
	p.press(kb.Enter)
	p.waitUntil("the answer is there", shows("#out", "POST"))
	if got := value[string](p, `window.disabled + " " + document.activeElement.tagName`); got != "true BODY" {
		t.Errorf("hx-disable: %s, want true BODY", got)
	}
}

// TestEval shows which attributes a content security policy without unsafe-eval
// forbids. The rule hx-attributes of tools/lint rejects them.
func TestEval(t *testing.T) {
	t.Parallel()
	for name, attributes := range map[string]string{
		"hx-on":          `hx-on:click="document.body.id = 'x'"`,
		"trigger filter": `hx-post="/echo" hx-trigger="click[detail==1]"`,
		"js:":            `hx-post="/echo" hx-vals="js:{a: 1}"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := openDemo(t, serve(t, echo(application(t))))
			p.expect("unsafe-eval")
			p.run(fmt.Sprintf(`(() => {
				document.querySelector("main").insertAdjacentHTML("beforeend", %q);
				htmx.process(document.querySelector("#b"));
				const note = () => window.noticed = true;
				document.addEventListener("securitypolicyviolation", note);
			})()`, `<button id="b" `+attributes+`>go</button>`))
			p.click("#b")
			p.waitUntil("the browser has blocked it", `window.noticed`)
		})
	}
}
