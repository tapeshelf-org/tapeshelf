package browser

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The tests in this file force the orders of events around a ui.Dialog in which a key, a request or
// the new dialog could be lost.

// TestDialogBeforeTheLastOneIsGone has the answer with the next dialog while the last one is closed
// and still in the page. The browser sends the event "close", which removes it, only afterwards.
func TestDialogBeforeTheLastOneIsGone(t *testing.T) {
	t.Parallel()
	p := openDemo(t, serve(t, application(t)))
	openDialog(t, p)
	p.run(fmt.Sprintf(`(() => {
		window.order = [];
		const old = document.querySelector("#dev-dialog"), opener = document.querySelector(%q);
		old.addEventListener("close", () => order.push(old.isConnected ? "close" : "close of the old one"));
		document.addEventListener("htmx:before:swap", () => {
			old.querySelector("[data-close]").click();
			order.push(old.open ? "open" : "closed", "swap");
		}, {once: true});
		opener.click();
	})()`, opener))
	p.waitUntil("both have happened", `order.length === 3`)
	if got := value[string](p, `order.join()`); got != "closed,swap,close of the old one" {
		t.Fatalf("the order was %s", got)
	}
	p.waitUntil("the next dialog is open", `document.querySelector("#dev-dialog")?.matches(":modal") && `+focused(folder("/empty")))
	p.press(kb.Escape)
	p.waitUntil("it is gone, too", `!document.querySelector("#dev-dialog") && `+focused(opener))
	openDialog(t, p)
}

// late keeps back the answers to some requests for the dialog until somebody calls letGo.
type late struct {
	http.Handler
	asked, over chan struct{} // a request has come; one that the browser has given up is over
	wait        chan struct{}
}

func answerLate(h http.Handler, which func(*http.Request) bool) *late {
	l := &late{asked: make(chan struct{}, 10), over: make(chan struct{}, 10), wait: make(chan struct{})}
	l.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == routes.DevUIDialog() && which(r) {
			l.asked <- struct{}{}
			select {
			case <-l.wait:
			case <-r.Context().Done():
				l.over <- struct{}{}
				return
			}
		}
		h.ServeHTTP(w, r)
	})
	return l
}

func (l *late) letGo() { close(l.wait) }

// TestKeysWhileADialogIsLoading presses the button again, and Esc, before the answer is there. One
// dialog opens, and it can be closed and opened as always.
func TestKeysWhileADialogIsLoading(t *testing.T) {
	t.Parallel()
	slow := answerLate(application(t), func(*http.Request) bool { return true })
	p := openDemo(t, serve(t, slow))
	p.run(fmt.Sprintf(`document.querySelector(%q).focus()`, opener))
	p.press(kb.Enter)
	receive(t, "the first request", slow.asked)
	p.press(kb.Enter)
	p.press(kb.Escape)
	p.run(`htmx.process(document.querySelector("main"))`) // as after an update of the page below
	slow.letGo()
	for range 2 {
		p.waitUntil("the dialog is open", `document.querySelector("#dev-dialog")?.matches(":modal") && `+focused(folder("/empty")))
		p.press(kb.Escape)
		p.waitUntil("the dialog is gone", `!document.querySelector("#dev-dialog") && `+focused(opener))
		p.press(kb.Enter)
	}
	p.waitUntil("the dialog is open once more", `document.querySelector("#dev-dialog")?.matches(":modal")`)
}

// TestTwoDialogsAtOnce presses a second button while the dialog of the first one is still on its way.
// The late answer must not take the place of the dialog in which somebody chooses something.
func TestTwoDialogsAtOnce(t *testing.T) {
	t.Parallel()
	slow := answerLate(application(t), func(r *http.Request) bool { return r.URL.RawQuery != "second" })
	p := openDemo(t, serve(t, slow))
	p.run(fmt.Sprintf(`(() => {
		const first = document.querySelector(%q), second = first.cloneNode(true);
		second.id = "second";
		second.removeAttribute("data-htmx-powered");
		second.setAttribute("hx-get", first.getAttribute("hx-get") + "?second");
		first.after(second);
		htmx.process(second);
	})()`, opener))
	p.click(opener)
	receive(t, "the first request", slow.asked)
	p.click("#second")
	p.waitUntil("the second dialog is open", `document.querySelector("#dev-dialog")?.matches(":modal")`)
	p.click(folder("/games") + " .tree-label")
	p.waitUntil("the folder is chosen", shows("#dev-chosen", "Chosen: /games"))
	receive(t, "the end of the first request, whose answer would replace this dialog", slow.over)
	if !value[bool](p, `document.querySelector("#dev-dialog input:checked")?.value === "/games"`) {
		t.Error("the dialog has lost the choice")
	}
}
