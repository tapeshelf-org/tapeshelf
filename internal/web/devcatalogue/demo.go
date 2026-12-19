package devcatalogue

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The demo has the parts of a live screen: a card and a list that change through
// buttons and through the event stream, a form, and a section that is loaded
// later. Its state is in memory. The browser tests in test/browser use it to check
// the conventions for htmx in AGENTS.md.

// The fragments of the demo. They are the ids of their elements.
const (
	cardID  = "devui-job"
	queueID = "devui-queue"
	lazyID  = "devui-lazy"
)

type demo struct {
	mu     sync.Mutex
	name   string
	steps  int
	paused bool
	queue  []demoEntry

	stopOnce sync.Once
	stopped  chan struct{} // closed when the server stops
}

type demoEntry struct{ id, name string }

func newDemo() *demo {
	return &demo{
		name:    "PS5 Vol. 3",
		queue:   []demoEntry{{"58", "Family archive Vol. 1"}, {"59", "Retro Games Vol. 2"}, {"60", "Copy of T006"}},
		stopped: make(chan struct{}),
	}
}

// DemoVM is the state of the demo for the templates.
type DemoVM struct {
	Name   string
	Pct    int
	Step   string
	Paused bool
	Queue  []QueueVM
}

type QueueVM struct {
	ID, Title   string
	First, Last bool
}

func (d *demo) vm() DemoVM {
	d.mu.Lock()
	defer d.mu.Unlock()
	vm := DemoVM{Name: d.name, Pct: min(d.steps*10, 100), Step: strconv.Itoa(d.steps), Paused: d.paused}
	for i, e := range d.queue {
		vm.Queue = append(vm.Queue, QueueVM{ID: e.id, Title: e.name, First: i == 0, Last: i == len(d.queue)-1})
	}
	return vm
}

// change runs f with the state and then publishes the event.
func (h *Handler) change(e events.Event, f func(d *demo)) {
	h.demo.mu.Lock()
	f(h.demo)
	h.demo.mu.Unlock()
	h.bus.Publish(e)
}

// Page answers with the catalogue.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	// The id comes first: an event after it may be shown twice, but none is lost.
	stream := layout.Stream{URL: routes.DevUIEvents(), After: h.bus.LastID()}
	h.render.OK(w, r, Page(PageVM{Stream: stream, Demo: h.demo.vm()}))
}

// Fragment answers with the part of the page that LazySection stands for.
func (h *Handler) Fragment(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("name") != lazyID {
		h.render.Problem(w, r, http.StatusNotFound, r.PathValue("name"), "There is no such fragment.")
		return
	}
	h.render.OK(w, r, demoLazy())
}

// Act does what a button says, and answers with the fragment that it changed.
func (h *Handler) Act(w http.ResponseWriter, r *http.Request) {
	const job = 57
	switch id, verb := r.PathValue("id"), r.PathValue("verb"); verb {
	case "step":
		h.change(events.JobProgress{Job: job}, func(d *demo) { d.steps++ })
	case "pause", "resume":
		h.change(events.JobUpdated{Job: job}, func(d *demo) { d.paused = verb == "pause" })
	case "rename":
		h.change(events.JobUpdated{Job: job}, func(d *demo) { d.name = r.FormValue("name") })
	case "finish": // both fragments change
		h.change(events.JobUpdated{Job: job}, func(d *demo) {
			if len(d.queue) > 0 {
				d.name, d.steps, d.queue = d.queue[0].name, 0, d.queue[1:]
			}
		})
	case "move":
		h.change(events.QueueChanged{}, func(d *demo) { d.move(id, r.FormValue("to")) })
		h.render.OK(w, r, demoQueue(h.demo.vm()))
		return
	case "refresh":
	default:
		h.render.Problem(w, r, http.StatusConflict, cardID, "Job 57 is not running.")
		return
	}
	h.render.OK(w, r, demoCard(h.demo.vm()))
}

func (d *demo) move(id, to string) {
	i := slices.IndexFunc(d.queue, func(e demoEntry) bool { return e.id == id })
	j := i + 1
	if to == "up" {
		j = i - 1
	}
	if i >= 0 && j >= 0 && j < len(d.queue) {
		d.queue[i], d.queue[j] = d.queue[j], d.queue[i]
	}
}

// Remove takes an entry out of the queue.
func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	h.change(events.QueueChanged{}, func(d *demo) {
		d.queue = slices.DeleteFunc(d.queue, func(e demoEntry) bool { return e.id == r.PathValue("id") })
	})
	h.render.OK(w, r, demoQueue(h.demo.vm()))
}

// Order puts the queue into the order that the list sends.
func (h *Handler) Order(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.render.Problem(w, r, http.StatusBadRequest, queueID, "The order could not be read.")
		return
	}
	place := func(e demoEntry) int { return slices.Index(r.PostForm["item"], e.id) }
	h.change(events.QueueChanged{}, func(d *demo) {
		slices.SortStableFunc(d.queue, func(a, b demoEntry) int { return place(a) - place(b) })
	})
	h.render.OK(w, r, demoQueue(h.demo.vm()))
}

// Events is the event stream of the page. "The event stream" in AGENTS.md lists
// what such a stream must do; this one does it for the fragments of the demo.
func (h *Handler) Events(w http.ResponseWriter, r *http.Request) {
	// Without a header or with nonsense it is 0, which the bus does not know.
	after, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
	sub, complete := h.bus.SubscribeAfter(after)
	defer sub.Close()
	h.demo.stopOnce.Do(func() {
		// A stream never ends by itself, so the server would wait for it.
		if server, ok := r.Context().Value(http.ServerContextKey).(*http.Server); ok {
			server.RegisterOnShutdown(func() { close(h.demo.stopped) })
		}
	})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	first := fmt.Sprintf("id: %d\n\n", after)
	if !complete {
		// Without an id, so that the client asks with the old one again if it
		// fails to load the page.
		first = "event: stale\n\n"
	}
	// The comment is there to show that a heartbeat does not disturb the page.
	if !send(w, ": heartbeat\n\n"+first) {
		return
	}
	for {
		select {
		case m, ok := <-sub.C:
			if !ok {
				return // too slow; the browser connects again
			}
			html, err := partials(r.Context(), m.Event, h.demo.vm())
			if err != nil || !send(w, message(m.ID, html)) {
				return
			}
		case <-r.Context().Done():
			return
		case <-h.demo.stopped:
			return
		}
	}
}

func send(w http.ResponseWriter, text string) bool {
	if _, err := w.Write([]byte(text)); err != nil {
		return false
	}
	return http.NewResponseController(w).Flush() == nil
}

// message is an unnamed event. Each line of the HTML needs its own "data:". A
// carriage return, which a file name may contain, would end a line too.
func message(id uint64, html string) string {
	return fmt.Sprintf("id: %d\ndata: %s\n\n", id, lines.Replace(html))
}

var lines = strings.NewReplacer("\n", "\ndata: ", "\r", "&#13;")

// partials renders the fragments that an event changes. The first one is on
// another page, as most fragments are for a stream that all pages share.
func partials(ctx context.Context, e events.Event, vm DemoVM) (string, error) {
	changed := []templ.Component{partial("devui-on-another-page", templ.Raw(`<p id="devui-on-another-page"></p>`))}
	switch e.(type) {
	case events.JobProgress:
		changed = append(changed, partial(cardID, demoCard(vm)))
	case events.JobUpdated:
		changed = append(changed, partial(cardID, demoCard(vm)), partial(queueID, demoQueue(vm)))
	case events.QueueChanged:
		changed = append(changed, partial(queueID, demoQueue(vm)))
	}
	var html bytes.Buffer
	for _, c := range changed {
		if err := c.Render(ctx, &html); err != nil {
			return "", err
		}
	}
	return html.String(), nil
}
