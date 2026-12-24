package chromium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// limit is how long one step may take. Steps take milliseconds; the rest is for
// a machine that is busy with other things.
const limit = 20 * time.Second

// Tab is a page with cookies, storage and messages of its own. It is visible and
// has the focus, whatever other tabs do. Only one goroutine may use it at a time.
type Tab struct {
	ctx   context.Context
	close func()

	mu       sync.Mutex
	answer   func(question string) bool // for a dialog; nil if none is expected
	problems []problem
	requests map[network.RequestID]request  // the ones that have not ended
	sent     int                            // the last mark that Settle wrote
	arrived  int                            // the last mark that came back
	pages    int                            // how often another page came into the tab
	download *browser.EventDownloadProgress // the last news about a file that is saved
	changed  chan struct{}                  // closed when one of the last five changes
}

// problem is something that went wrong in a page.
type problem struct {
	text string
	url  string // for a request
}

type request struct {
	method, url string
	document    cdp.LoaderID // the page that it belongs to
	sent        time.Time
	answered    bool // the browser has the header of the answer, and maybe not all of its body
	stream      bool // an event stream that is open; it does not end by itself
}

func (r request) String() string { return r.method + " " + r.url }

// OpenTab opens an empty tab whose window has the given size in pixels.
func (b *Browser) OpenTab(width, height int) (*Tab, error) {
	t := &Tab{requests: map[network.RequestID]request{}, changed: make(chan struct{})}
	t.ctx, t.close = chromedp.NewContext(b.ctx, chromedp.WithNewBrowserContext(), chromedp.WithListener(t.handle))
	// The tab lives as long as the context of its first action, so that context
	// cannot have a deadline.
	timer := time.AfterFunc(limit, t.close)
	err := chromedp.Do(t.ctx,
		chromedp.EmulateViewport(int64(width), int64(height)),
		chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
			_, err := cdp.Call(ctx, target, emulation.SetFocusEmulationEnabled,
				emulation.SetFocusEmulationEnabledParams{Enabled: true})
			return err
		}))
	if !timer.Stop() {
		err = fmt.Errorf("it was not ready after %s", limit)
	}
	if err != nil {
		t.close()
		return nil, fmt.Errorf("open a tab: %w", err)
	}
	return t, nil
}

// Close closes the tab and deletes its cookies and its storage.
func (t *Tab) Close() { t.close() }

// Run does one step in the tab. The text says what the step does or waits for,
// as in "open the menu". The error contains it.
func Run[T any](t *Tab, what string, action chromedp.Action[T]) (T, error) {
	ctx, cancel := context.WithTimeout(t.ctx, limit)
	defer cancel()
	result, err := chromedp.Run(ctx, action)
	return result, t.explain(ctx, what, err)
}

func (t *Tab) explain(ctx context.Context, what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s: this did not happen within %s. %s", what, limit, t.standstill(2*time.Second))
	default:
		return fmt.Errorf("%s: %w", what, err)
	}
}

// standstill says what a tab is doing that did not get on in time: which requests are open, and
// whether the browser and the page still answer. If one of them does not, it is that which is slow
// or hangs, and not an answer of the server. pulse is how long each of them has.
// What a page has asked for that does not answer any more can be missing here.
func (t *Tab) standstill(pulse time.Duration) string {
	t.mu.Lock()
	var open []string
	for _, r := range t.requests {
		state := "without an answer"
		if r.stream {
			state = "an event stream"
		} else if r.answered {
			state = "with a part of its answer"
		}
		open = append(open, fmt.Sprintf("%s (%s, %s)", r, time.Since(r.sent).Round(time.Millisecond), state))
	}
	t.mu.Unlock()
	slices.Sort(open)
	requests := "none"
	if len(open) > 0 {
		requests = strings.Join(open, ", ")
	}

	ask := func(who string, question func(context.Context) (string, error)) string {
		ctx, cancel := context.WithTimeout(t.ctx, pulse)
		defer cancel()
		began := time.Now()
		answer, err := question(ctx)
		if err != nil {
			return fmt.Sprintf("%s does not answer: %v.", who, err)
		}
		return fmt.Sprintf("%s answers after %s: %s.", who, time.Since(began).Round(time.Millisecond), answer)
	}
	return fmt.Sprintf("Open requests: %s. %s %s", requests,
		ask("The browser", func(ctx context.Context) (string, error) {
			v, err := cdp.Call(ctx, chromedp.FromContext(ctx).Browser, browser.GetVersion, cdp.Empty{})
			if err != nil {
				return "", err
			}
			return v.Product, nil
		}),
		ask("The page", func(ctx context.Context) (string, error) {
			return chromedp.Run(ctx, chromedp.Evaluate[string](`location.href + " is " + document.readyState`))
		}))
}

// Open loads a page and waits until it is complete: every request that it makes
// at the start has an answer, and the fonts are there.
func (t *Tab) Open(url string) error {
	if _, err := Run(t, "load "+url, chromedp.Navigate(url)); err != nil {
		return err
	}
	if err := t.Settle(); err != nil {
		return err
	}
	_, err := Run(t, "load the fonts of "+url,
		chromedp.Evaluate[chromedp.Void](`document.fonts.ready.then(() => {})`, chromedp.EvalAwaitPromise))
	return err
}

// Back does what the button of the browser does, and returns when the page before
// is there. The browser may have kept that page as it was, without loading it.
func (t *Tab) Back() error {
	ctx, cancel := context.WithTimeout(t.ctx, limit)
	defer cancel()
	t.mu.Lock()
	pages := t.pages
	t.mu.Unlock()
	err := chromedp.Do(ctx, chromedp.Evaluate[chromedp.Void](`setTimeout(() => history.back())`))
	if err == nil {
		err = t.wait(ctx, func() bool { return t.pages > pages })
	}
	return t.explain(ctx, "go back", err)
}

// Download calls start, which makes the page save a file, and returns the path of the file
// when it is complete. It is in the given folder, under a name that the browser chooses.
func (t *Tab) Download(folder string, start func()) (path string, err error) {
	events := true
	_, err = Run(t, "allow the page to save files", chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
			Behavior: browser.SetDownloadBehaviorBehaviorAllowAndName, DownloadPath: folder, EventsEnabled: &events,
			BrowserContextID: chromedp.FromContext(t.ctx).BrowserContextID,
		})
		return err
	}))
	if err != nil {
		return "", err
	}
	start()
	ctx, cancel := context.WithTimeout(t.ctx, limit)
	defer cancel()
	var last browser.EventDownloadProgress
	err = t.wait(ctx, func() bool {
		if t.download == nil || t.download.State == browser.DownloadProgressStateInProgress {
			return false
		}
		last, t.download = *t.download, nil
		return true
	})
	if err == nil && last.State != browser.DownloadProgressStateCompleted {
		err = errors.New("the browser gave up")
	}
	return filepath.Join(folder, last.GUID), t.explain(ctx, "save a file", err)
}

// Problems returns what went wrong in the tab so far: console errors, uncaught
// exceptions, requests that failed and answers with a status of 400 or more. Call
// Settle first, or the last ones may be missing.
func (t *Tab) Problems() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var texts []string
	for _, p := range t.problems {
		texts = append(texts, p.text)
	}
	return texts
}

// OnDialog sets what answers a dialog such as confirm(): it gets the question and
// returns whether to accept. The page stands still until then. Without it, a
// dialog is a problem and is dismissed.
func (t *Tab) OnDialog(answer func(question string) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.answer = answer
}

func (t *Tab) answerDialog(question string, answer func(string) bool) {
	accept := answer != nil && answer(question)
	err := chromedp.Do(t.ctx, chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: accept})
		return err
	}))
	if err != nil && t.ctx.Err() == nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.report("", "the dialog %q could not be answered: %v", question, err)
	}
}

// Settle waits until the page has no running request and everything that it
// reported until now has arrived here. An event stream does not count as running
// once it is open.
func (t *Tab) Settle() error {
	ctx, cancel := context.WithTimeout(t.ctx, limit)
	defer cancel()
	for {
		// Messages arrive in the order in which the page wrote them, so when this
		// one is here, all earlier ones are.
		const reading = "read the messages of the page"
		t.mu.Lock()
		t.sent++
		mark := t.sent
		t.mu.Unlock()
		write := fmt.Sprintf("console.debug(%q)", markPrefix+strconv.Itoa(mark))
		if err := chromedp.Do(ctx, chromedp.Evaluate[chromedp.Void](write)); err != nil {
			return t.explain(ctx, reading, err)
		}
		if err := t.wait(ctx, func() bool { return t.arrived >= mark }); err != nil {
			return t.explain(ctx, reading, err)
		}

		if len(t.running()) == 0 {
			return nil
		}
		// An answer may make the page do more, so look again after it.
		if err := t.wait(ctx, func() bool { return len(t.runningLocked()) == 0 }); err != nil {
			return t.explain(ctx, "finish "+strings.Join(t.running(), ", "), err)
		}
	}
}

func (t *Tab) running() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.runningLocked()
}

func (t *Tab) runningLocked() []string {
	var running []string
	for _, r := range t.requests {
		if !r.stream {
			running = append(running, r.String())
		}
	}
	return running
}

// wait returns when done does. It holds the lock while it calls done.
func (t *Tab) wait(ctx context.Context, done func() bool) error {
	for {
		t.mu.Lock()
		ok, changed := done(), t.changed
		t.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// markPrefix starts the messages that Settle writes to the console.
const markPrefix = "tapeshelf-mark-"

// handle receives every event of the tab, one after the other.
func (t *Tab) handle(event any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch e := event.(type) {
	case *runtime.EventConsoleAPICalled:
		text := consoleText(e.Args)
		if mark, ok := strings.CutPrefix(text, markPrefix); ok {
			t.arrived, _ = strconv.Atoi(mark)
			t.notify()
		} else if e.Type == runtime.ConsoleAPICalledTypeError || e.Type == runtime.ConsoleAPICalledTypeAssert {
			t.report("", "console error: %s", text)
		}
	case *runtime.EventExceptionThrown:
		text := e.ExceptionDetails.Text
		if thrown := e.ExceptionDetails.Exception; thrown != nil {
			text += " " + consoleText([]*runtime.RemoteObject{thrown})
		}
		t.report("", "exception: %s", text)
	case *log.EventEntryAdded:
		// The browser itself writes to the console, too. Most of it is about
		// requests that are in the list already.
		known := e.Entry.Source == log.EntrySourceNetwork &&
			slices.ContainsFunc(t.problems, func(p problem) bool { return p.url == e.Entry.URL })
		if e.Entry.Level == log.EntryLevelError && !known {
			t.report(e.Entry.URL, "browser error: %s %s", e.Entry.Text, e.Entry.URL)
		}

	case *page.EventJavascriptDialogOpening:
		if t.answer == nil {
			t.report("", "unexpected dialog: %s", e.Message)
		}
		// The listener must return before the browser takes the next command.
		go t.answerDialog(e.Message, t.answer)

	case *browser.EventDownloadProgress:
		t.download = e
		t.notify()

	case *network.EventRequestWillBeSent:
		t.requests[e.RequestID] = request{method: e.Request.Method, url: e.Request.URL, document: e.LoaderID, sent: time.Now()}
	case *page.EventFrameNavigated:
		// Another page has replaced the old one, whose requests do not always get
		// an end.
		if e.Frame.ParentID == "" {
			t.pages++
			maps.DeleteFunc(t.requests, func(_ network.RequestID, r request) bool { return r.document != e.Frame.LoaderID })
			t.notify()
		}
	case *network.EventResponseReceived:
		r, known := t.requests[e.RequestID]
		if e.Response.Status >= 400 {
			t.report(r.url, "%s: status %d", r, e.Response.Status)
		}
		if known { // and not of a page that is gone
			r.answered, r.stream = true, e.Response.MimeType == "text/event-stream"
			t.requests[e.RequestID] = r
			t.notify()
		}
	case *network.EventLoadingFinished:
		delete(t.requests, e.RequestID)
		t.notify()
	case *network.EventLoadingFailed:
		// Pages and navigations cancel requests on purpose.
		if r := t.requests[e.RequestID]; !e.Canceled {
			t.report(r.url, "%s: %s", r, e.ErrorText)
		}
		delete(t.requests, e.RequestID)
		t.notify()
	}
}

// consoleText is what the console shows for the arguments of a call.
func consoleText(args []*runtime.RemoteObject) string {
	var parts []string
	for _, arg := range args {
		part := arg.Description // of an object, with the stack of an error
		if part == "" && json.Unmarshal(arg.Value, &part) != nil {
			part = string(arg.Value)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

func (t *Tab) report(url, format string, args ...any) {
	t.problems = append(t.problems, problem{text: fmt.Sprintf(format, args...), url: url})
}

func (t *Tab) notify() {
	close(t.changed)
	t.changed = make(chan struct{})
}
