package devcatalogue

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// The demo has the parts of a live screen: a card and a list that change through
// buttons and through the event stream, three forms, a section that is loaded later, and
// a dialog with a tree. Its state is in memory. The browser tests in test/browser use it to check
// the conventions for htmx in AGENTS.md.

// The fragments of the demo. They are the ids of their elements.
const (
	jobID     = "dev-job"
	queueID   = "dev-queue"
	lazyID    = "dev-lazy"
	noteID    = "dev-note"
	instantID = "dev-instant"
	chosenID  = "dev-chosen" // in the dialog
)

// placeID is where the dialog goes.
const placeID = "dev-place"

type demo struct {
	mu     sync.Mutex
	name   string
	steps  int
	paused bool
	queue  []demoEntry
	note   string
	copies string
	later  bool
}

type demoEntry struct{ id, name string }

func newDemo() *demo {
	return &demo{
		name:   "PS5 Vol. 3",
		copies: "1",
		queue:  []demoEntry{{"58", "Family archive Vol. 1"}, {"59", "Retro Games Vol. 2"}, {"60", "Copy of T006"}},
	}
}

// DemoVM is the state of the demo for the templates.
type DemoVM struct {
	Name   string
	Pct    int
	Step   string
	Paused bool
	Queue  []QueueVM
	Note   string
	Copies string
	Later  bool
}

type QueueVM struct {
	ID, Title   string
	First, Last bool
}

func (d *demo) vm() DemoVM {
	d.mu.Lock()
	defer d.mu.Unlock()
	vm := DemoVM{Name: d.name, Pct: min(d.steps*10, 100), Step: strconv.Itoa(d.steps), Paused: d.paused, Note: d.note, Copies: d.copies, Later: d.later}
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

// These say that a fragment of the demo has changed. Real fragments depend on the
// types of the package events.
type (
	jobChanged   struct{}
	jobFinished  struct{} // the queue changes too, because the next job starts
	queueChanged struct{}
)

func (jobChanged) Name() string   { return "dev.job" }
func (jobFinished) Name() string  { return "dev.finished" }
func (queueChanged) Name() string { return "dev.queue" }

// The fragments. Every use of them goes through these functions, which New
// registers.

func (h *Handler) job(context.Context) (templ.Component, error) { return demoJob(h.demo.vm()), nil }

func (h *Handler) queue(context.Context) (templ.Component, error) {
	return demoQueue(h.demo.vm()), nil
}

// The fragment with the form has no events, so nothing touches what the user types.
func (h *Handler) note(context.Context) (templ.Component, error) { return demoNote(h.demo.vm()), nil }

func (h *Handler) instant(context.Context) (templ.Component, error) {
	return demoInstant(h.demo.vm()), nil
}

func (h *Handler) lazy(context.Context) (templ.Component, error) { return demoLazy(), nil }

func (h *Handler) chosen(context.Context) (templ.Component, error) { return demoChosen(nil), nil }

// Dialog answers with a dialog that has a tree.
func (h *Handler) Dialog(w http.ResponseWriter, r *http.Request) {
	h.render.OK(w, r, demoDialog(demoFolders("", 0)))
}

// Folders answers with what is in a folder of the tree.
func (h *Handler) Folders(w http.ResponseWriter, r *http.Request) {
	from, _ := strconv.Atoi(r.FormValue("from"))
	h.render.OK(w, r, demoLevel(demoFolders(r.FormValue("in"), from)))
}

// Chosen says which folders are chosen.
func (h *Handler) Chosen(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	h.render.OK(w, r, demoChosen(r.Form["folder"]))
}

// LevelVM is what the demo has in a folder: folders with folders, three levels of them.
// The folder "empty" has none.
type LevelVM struct {
	In    string
	Items []ui.TreeItemProps
	More  *ui.TreeMoreProps
}

const (
	demoBatch = 3
	demoDepth = 3
)

func demoFolders(in string, from int) LevelVM {
	vm := LevelVM{In: in}
	names := []string{"empty", "games", "music", "photos", "videos"}
	if strings.HasSuffix(in, "/empty") {
		return vm
	}
	for i, name := range names[min(from, len(names)):] {
		path := in + "/" + name
		if i == demoBatch {
			vm.More = &ui.TreeMoreProps{ID: "dev-folder-more" + in, Label: "Show the rest", URL: routes.DevUIFolders(in, from+demoBatch)}
			break
		}
		item := ui.TreeItemProps{
			ID: "dev-folder" + path, Value: path, Label: name + "/", Note: "no collection", NoteFill: ui.FillRed, Aside: "38 GB",
			First: in == "" && from+i == 0,
		}
		if path == "/videos" {
			item.Apart, item.Why = true, "This folder belongs to another collection."
		}
		if strings.Count(path, "/") < demoDepth {
			item.URL, item.Loading = routes.DevUIFolders(path, 0), "Reading the folder…"
		}
		vm.Items = append(vm.Items, item)
	}
	return vm
}

// Page answers with the catalogue.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		Job:     live.Fragment(jobID),
		Queue:   live.Fragment(queueID),
		Lazy:    live.Lazy(lazyID),
		Note:    live.Fragment(noteID),
		Instant: live.Fragment(instantID),
		Shell:   live.Shell("Component catalogue", 0),
	}))
}

// Act does what a button says, and answers with the fragment that it changed. A real
// page has a method for each button, which calls app and passes on its error.
func (h *Handler) Act(w http.ResponseWriter, r *http.Request) {
	switch id, verb := r.PathValue("id"), r.PathValue("verb"); verb {
	case "step":
		h.change(jobChanged{}, func(d *demo) { d.steps++ })
	case "pause", "resume":
		h.change(jobChanged{}, func(d *demo) { d.paused = verb == "pause" })
	case "rename":
		h.change(jobChanged{}, func(d *demo) { d.name = r.FormValue("name") })
	case "finish": // both fragments change
		h.change(jobFinished{}, func(d *demo) {
			if len(d.queue) > 0 {
				d.name, d.steps, d.queue = d.queue[0].name, 0, d.queue[1:]
			}
		})
	case "move":
		h.change(queueChanged{}, func(d *demo) { d.move(id, r.FormValue("to")) })
		h.live.Answer(w, r, queueID, nil)
		return
	case "note":
		h.live.Answer(w, r, noteID, h.saveNote(r.FormValue("note")))
		return
	case "copies":
		h.live.Answer(w, r, instantID, h.keep(r.FormValue("copies"), r.FormValue("later") != ""))
		return
	case "choose":
		h.live.Answer(w, r, chosenID, nil)
		return
	case "refuse":
		h.live.Answer(w, r, chosenID, fault.New(fault.Conflict, "This folder belongs to another collection."))
		return
	case "refresh":
	default:
		h.live.Answer(w, r, jobID, fault.New(fault.Conflict, "Job 57 is not running."))
		return
	}
	h.live.Answer(w, r, jobID, nil)
}

func (h *Handler) saveNote(note string) error {
	if len(note) > 20 {
		return fault.New(fault.BadRequest, "The note is longer than 20 letters.")
	}
	h.demo.mu.Lock()
	defer h.demo.mu.Unlock()
	h.demo.note = note
	return nil
}

func (h *Handler) keep(copies string, later bool) error {
	if n, err := strconv.Atoi(copies); err != nil || n < 1 || n > 3 {
		return fault.New(fault.BadRequest, "Keep 1 to 3 copies.")
	}
	h.demo.mu.Lock()
	defer h.demo.mu.Unlock()
	h.demo.copies, h.demo.later = copies, later
	return nil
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
	h.change(queueChanged{}, func(d *demo) {
		d.queue = slices.DeleteFunc(d.queue, func(e demoEntry) bool { return e.id == r.PathValue("id") })
	})
	h.live.Answer(w, r, queueID, nil)
}

// Order puts the queue into the order that the list sends.
func (h *Handler) Order(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.live.Answer(w, r, queueID, fault.New(fault.BadRequest, "The order could not be read."))
		return
	}
	place := func(e demoEntry) int { return slices.Index(r.PostForm["item"], e.id) }
	h.change(queueChanged{}, func(d *demo) {
		slices.SortStableFunc(d.queue, func(a, b demoEntry) int { return place(a) - place(b) })
	})
	h.live.Answer(w, r, queueID, nil)
}
