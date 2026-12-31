// Package sse keeps open pages current. It has the fragments: the parts of pages
// that change while somebody looks at them. Each is registered once, with Add, and
// its Load then makes it for the page, for the answer of an action, for
// GET /frag/<name> and for the event stream.
//
// "Live fragments" in AGENTS.md shows how a page uses it.
package sse

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// loadTimeout is for a fragment in the stream, which several pages wait for.
const loadTimeout = 10 * time.Second

// ownTimeout is for a fragment of AddFor in the stream, for which only one page waits. To look
// for each of two million files of a tape can take more than ten seconds.
const ownTimeout = time.Minute

// failures has when the fragments of a stream could not be loaded, for those whose last update failed.
type failures map[string]time.Time

// failsAgain is how long after a failure another one says that it was not over at once. A page that is told
// to load itself again keeps its stream if it is in the background, and may be good again since.
const failsAgain = time.Minute

// first notes how an update of a fragment went, and says whether it is the first one that failed.
func (l failures) first(id string, failed bool, now time.Time) bool {
	last, again := l[id]
	if delete(l, id); failed {
		l[id] = now
	}
	return failed && (!again || now.Sub(last) > failsAgain)
}

// maxShown is far more than any page has. Arguments can be made up, and every event
// loads all fragments of a stream again.
const maxShown = 50

// Load returns a fragment as it is now. It is the same for everybody who may see it,
// so ctx has no caller. Only buttons that the caller may not use are left out, which
// ui.ActionBtn does by itself, and what only those may see who may change it, such as
// the addresses of settings.Shown. Each scope has a rendering of its own.
type Load func(ctx context.Context) (templ.Component, error)

// LoadFor is Load for a fragment that exists once for each argument.
type LoadFor func(ctx context.Context, arg string) (templ.Component, error)

type fragment struct {
	id      string
	scope   access.Scope
	load    Load
	loadFor LoadFor         // in place of load, for one that was registered with AddFor
	on      map[string]bool // names of events
	own     bool            // it belongs to one stream, because AddFor has registered it

	// The newest rendering for the stream, for each scope of callers. The lock is held
	// while one is made, so that the other pages wait for it and do not make their own.
	mu     sync.Mutex
	newest map[access.Scope]rendering
}

type rendering struct {
	html  string
	state uint64 // it has everything up to the event with this id
	// failed means that html is the message about an error which says nothing about the fragment, such as
	// one of the database.
	failed bool
}

// Live has the fragments of all pages. Add all of them before the first request;
// after that it is safe for concurrent use.
type Live struct {
	render    render.Renderer
	streams   *eventstream.Streams
	fragments map[string]*fragment
	still     bool
}

// App is what the fragments of all pages need.
type App interface {
	JobsUnderWay(ctx context.Context) (int64, error)
	Drives() []drives.Drive
	DriveAgents() remote.HubState
}

// New returns a Live with the only fragments that all pages have: the numbers next to
// Jobs and Drives in the sidebar.
func New(rd render.Renderer, a App, streams *eventstream.Streams) *Live {
	l := &Live{render: rd, streams: streams, fragments: map[string]*fragment{}}
	l.Add(layout.JobBadgeID, access.Read, jobBadge(a), events.JobUpdated{})
	l.Add(layout.DriveBadgeID, access.Read, driveBadge(a), events.DriveUpdated{})
	return l
}

// Still says that nothing ever changes, as in demo mode. The pages then have no event stream:
// it would bring nothing, and one open tab would keep the server busy for as long as it is open.
// Call it before the first request.
func (l *Live) Still() { l.still = true }

func jobBadge(a App) Load {
	return func(ctx context.Context) (templ.Component, error) {
		n, err := a.JobsUnderWay(ctx)
		if err != nil || n == 0 {
			return layout.JobBadge(""), err
		}
		return layout.JobBadge(format.Count(n)), nil
	}
}

// driveBadge counts from what the page Drives shows, with app.NeedYou.
func driveBadge(a App) Load {
	return func(context.Context) (templ.Component, error) {
		n := app.NeedYou(a.DriveAgents(), a.Drives())
		if n == 0 {
			return layout.DriveBadge("", ""), nil
		}
		return layout.DriveBadge(format.Count(n), copy.DrivesNeedYou(n == 1)), nil
	}
}

var validID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)+$`)

// Add registers a fragment. id is the id of its outermost element and begins with
// the area, as in "jobs-queue". scope is what a caller needs to see it. The pages
// that show it get it again after an event of one of the given types; their fields
// do not matter. A fragment without events changes only through its actions, so it is
// the place for a form: nothing touches what the user types.
//
// It panics if the id is taken or has another form.
func (l *Live) Add(id string, scope access.Scope, load Load, on ...events.Event) {
	l.add(&fragment{id: id, scope: scope, load: load}, on)
}

// AddFor registers a fragment that exists once for each argument, such as the number of
// a tape. ID makes the name of one of them, which is what every other function here
// takes. The argument comes from the browser, so load must get along with anything, as
// with a number in a URL.
//
// Pages with the same argument do not share their rendering in the stream, because
// nobody knows how many arguments there are. So load must be quick, or rare: its page gets
// only heartbeats while it runs.
func (l *Live) AddFor(name string, scope access.Scope, load LoadFor, on ...events.Event) {
	l.add(&fragment{id: name, scope: scope, loadFor: load}, on)
}

// plain are the arguments that can be a part of an id as they are.
var plain = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// ID returns the id of the fragment that AddFor has registered as name, for one
// argument: "tapes-panel-T007". An argument with other characters than letters and digits
// is encoded, and the underscore in front of it says so. Without an argument, it is name.
func ID(name, arg string) string {
	switch {
	case arg == "":
		return name
	case plain.MatchString(arg):
		return name + "-" + arg
	}
	return name + "-_" + base64.RawURLEncoding.EncodeToString([]byte(arg))
}

// argument is the opposite of ID. It is false for what ID does not return, so that a
// fragment has one name only.
func argument(name, id string) (string, bool) {
	arg := strings.TrimPrefix(strings.TrimPrefix(id, name), "-")
	if encoded, ok := strings.CutPrefix(arg, "_"); ok {
		decoded, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil {
			return "", false
		}
		arg = string(decoded)
	}
	return arg, ID(name, arg) == id
}

func (l *Live) add(f *fragment, on []events.Event) {
	id := f.id
	if !validID.MatchString(id) {
		panic(fmt.Sprintf("sse: %q is not the name of a fragment, such as jobs-queue", id))
	}
	if l.fragments[id] != nil {
		panic(fmt.Sprintf("sse: there are two fragments with the name %q", id))
	}
	f.on, f.newest = map[string]bool{}, map[access.Scope]rendering{}
	for _, e := range on {
		f.on[e.Name()] = true
	}
	l.fragments[id] = f
}

// find returns the fragment with an id, or nil. If several names of AddFor are the
// beginning of the id, the longest one counts.
func (l *Live) find(id string) *fragment {
	if f := l.fragments[id]; f != nil && f.load != nil {
		return f
	}
	for name := id; name != ""; name = name[:max(strings.LastIndexByte(name, '-'), 0)] {
		f := l.fragments[name]
		if f == nil || f.loadFor == nil {
			continue
		}
		arg, ok := argument(name, id)
		if !ok {
			return nil
		}
		load := func(ctx context.Context) (templ.Component, error) { return f.loadFor(ctx, arg) }
		return &fragment{id: id, scope: f.scope, load: load, on: f.on, newest: map[access.Scope]rendering{}, own: true}
	}
	return nil
}

// mustFind is for a name in the code. A wrong one fails every test of the page.
func (l *Live) mustFind(id string) *fragment {
	f := l.find(id)
	if f == nil {
		panic(fmt.Sprintf("sse: no fragment has the name %q. Register it with Add", id))
	}
	return f
}

// Answer answers an action. err is what app has returned for it. Without an error,
// the answer is the fragment that the action has changed. With one, it is the
// message, which appears next to that fragment and stays until the next action.
//
// id is the fragment on the page that the action belongs to. Another page can have the
// same button with a fragment of its own as ui.Action.Target, and gets that one.
func (l *Live) Answer(w http.ResponseWriter, r *http.Request, id string, err error) {
	f := l.mustFind(id)
	if target := l.target(r); target != nil {
		f = target
	}
	if err != nil {
		l.render.FailAction(w, r, f.id, err)
		return
	}
	l.answer(w, r, f)
}

// AnswerStale is Answer for an action that was refused because somebody else has changed the
// same thing in the meantime. The answer has the fragment as it is now, and the message next
// to it, so nobody has to load the page again. It must not be used for a form with a button
// to save, because what was typed there would be gone.
func (l *Live) AnswerStale(w http.ResponseWriter, r *http.Request, id string, err error) {
	f := l.mustFind(id)
	if target := l.target(r); target != nil {
		f = target
	}
	w.Header().Set(stateHeader, strconv.FormatUint(l.streams.LastID(), 10))
	html, failed := f.make(r.Context())
	if failed != nil {
		w.Header().Del(stateHeader)
		l.render.FailAction(w, r, f.id, err)
		return
	}
	l.render.FailPage(w, r, err, func(message string) templ.Component {
		return templ.Join(templ.Raw(html), render.Partial(ui.ErrorID(f.id), ui.ActionError(f.id, message)))
	})
}

// OnAnotherPage says that a button on a page without the fragment id has sent the request,
// for an action that has more than one answer. Answer then has the right one for that page.
func (l *Live) OnAnotherPage(r *http.Request, id string) bool {
	target := l.target(r)
	return target != nil && target.id != id
}

// target returns the fragment that the answer to a request of htmx is going to replace,
// or nil. The header has the name of the element in front of it: "section#jobs-queue".
func (l *Live) target(r *http.Request) *fragment {
	if _, id, ok := strings.Cut(r.Header.Get("HX-Target"), "#"); ok {
		return l.find(id)
	}
	return nil
}

// ServeFragment answers GET /frag/{name}.
func (l *Live) ServeFragment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("name")
	f := l.find(id)
	if f == nil {
		l.render.FailLoad(w, r, id, fault.New(fault.NotFound, "There is no fragment %q.", id))
		return
	}
	l.answer(w, r, f)
}

// stateHeader has the id of an event. The fragment in the answer has everything up to
// it, so app.js can tell whether the answer or the stream is newer.
const stateHeader = "X-Tapeshelf-State"

func (l *Live) answer(w http.ResponseWriter, r *http.Request, f *fragment) {
	w.Header().Set(stateHeader, strconv.FormatUint(l.streams.LastID(), 10)) // before loading, as for a page
	html, err := f.make(r.Context())
	if err != nil {
		l.render.FailLoad(w, r, f.id, err)
		return
	}
	l.render.OK(w, r, templ.Raw(html))
}

// make loads and renders the fragment. Every use of a fragment comes through here.
func (f *fragment) make(ctx context.Context) (string, error) {
	if err := access.Check(ctx, f.scope); err != nil {
		return "", err
	}
	ctx = access.WithoutCaller(ctx)
	c, err := f.load(ctx)
	if err != nil {
		return "", err
	}
	var html bytes.Buffer
	if err := c.Render(ctx, &html); err != nil {
		return "", fmt.Errorf("render the fragment %s: %w", f.id, err)
	}
	// Otherwise no update would find it again.
	root, _, _ := bytes.Cut(html.Bytes(), []byte(">"))
	if !bytes.Contains(root, []byte(` id="`+f.id+`"`)) {
		return "", fmt.Errorf("the outermost element of the fragment %s does not have this id", f.id)
	}
	return html.String(), nil
}

// component is make for a place that shows the message when there is an error.
func (l *Live) component(r *http.Request, f *fragment) templ.Component {
	html, err := f.make(r.Context())
	if err != nil {
		return l.render.LoadFailed(r, f.id, err)
	}
	return templ.Raw(html)
}

// Page collects what a page needs to stay current.
type Page struct {
	live  *Live
	r     *http.Request
	after uint64
	shown []string // the fragments, for the stream
	done  bool
}

// Page starts the answer to a request for a page. Call it before anything is
// loaded: every change after it reaches the page through the stream.
func (l *Live) Page(r *http.Request) *Page {
	return &Page{live: l, r: r, after: l.streams.LastID()}
}

// Fragment returns a fragment for the template of the page, and keeps it current.
// If it cannot be loaded, the message takes its place and the rest of the page
// still works. The errors of its actions appear next to it.
func (p *Page) Fragment(id string) templ.Component {
	p.show(id)
	return templ.Join(p.live.component(p.r, p.live.mustFind(id)), ui.ActionError(id, ""))
}

// Inside keeps a fragment current that is a part of another one, such as the state of
// something in the middle of a form. The outer fragment renders it with the same Load, and
// its template has the ui.ActionError for it.
func (p *Page) Inside(id string) {
	p.live.mustFind(id)
	p.show(id)
}

// Lazy is for ui.LazySection, which loads a fragment after the page.
func (p *Page) Lazy(id string) ui.LazyProps {
	p.live.mustFind(id)
	p.show(id)
	return ui.LazyProps{ID: id, URL: routes.Fragment(id)}
}

func (p *Page) show(id string) {
	if p.done {
		panic(fmt.Sprintf("sse: the page has got its Shell before the fragment %q, so its stream would not have it. Call Shell last", id))
	}
	p.shown = append(p.shown, id)
}

// Shell returns the frame of the page with its event stream. Call it last, because
// the stream sends only the fragments that the page has got from p.
func (p *Page) Shell(title string, section layout.Section) layout.ShellVM {
	p.show(layout.JobBadgeID)
	p.show(layout.DriveBadgeID)
	badge := func(id string) templ.Component { return p.live.component(p.r, p.live.mustFind(id)) }
	p.done = true
	return layout.ShellVM{
		Title: title, Section: section, JobBadge: badge(layout.JobBadgeID), DriveBadge: badge(layout.DriveBadgeID),
		Stream: p.stream(),
	}
}

// Setup is Shell for a step of the setup, which has no menu.
func (p *Page) Setup(title string, step layout.SetupStep) layout.SetupVM {
	p.done = true
	return layout.SetupVM{Title: title, Step: step, Stream: p.stream()}
}

// stream is the event stream with the fragments of the page, or none if nothing changes.
func (p *Page) stream() layout.Stream {
	if p.live.still {
		return layout.Stream{}
	}
	return layout.Stream{URL: routes.Events(p.shown...), After: p.after}
}

// Recovery is Setup for the recovery of the catalog, which has the same frame and no steps.
func (p *Page) Recovery(title string) layout.SetupVM { return p.Setup(title, 0) }

// Fail answers with a page that says why there is no other one: nothing has the
// address, or app returned an error for something that the page cannot do without. Call
// it in place of Shell. The menu is there, but no stream, because nothing on this
// page changes.
func (p *Page) Fail(w http.ResponseWriter, section layout.Section, err error) {
	title, retry := copy.CannotShow, p.r.URL.RequestURI()
	if app.Explain(err).Code == fault.NotFound {
		title, retry = copy.NotFound, ""
	}
	shell := p.Shell(title, section)
	shell.Stream = layout.Stream{}
	p.live.render.FailPage(w, p.r, err, func(message string) templ.Component {
		return layout.ErrorPage(shell, message, retry)
	})
}

// Events answers GET /events, the stream of a page. Its query names the fragments
// on the page; nothing else is loaded or sent.
func (l *Live) Events(w http.ResponseWriter, r *http.Request) {
	var shown []*fragment
	for id := range strings.SplitSeq(r.URL.Query().Get("show"), ",") {
		if len(shown) == maxShown {
			break
		}
		// A page from before an upgrade may have fragments that are gone.
		f := l.find(id)
		if f == nil || access.Check(r.Context(), f.scope) != nil || slices.ContainsFunc(shown, func(s *fragment) bool { return s.id == f.id }) {
			continue
		}
		shown = append(shown, f)
	}
	failed := failures{}
	l.streams.Serve(w, r, func(waiting []events.Message) []eventstream.Message {
		var html strings.Builder
		for _, f := range shown {
			// Several events need one rendering, because it shows the state now. The page
			// gets it again for an event that it already had in there: app.js has dropped
			// the first one if an answer overtook it.
			newest := f.lastChange(waiting)
			if newest == 0 {
				continue
			}
			part := l.current(r, f, newest)
			// What the page has is better than a message about something that can be over at once. So the
			// page loads itself again, and shows the message only if that fails too.
			if failed.first(f.id, part.failed, time.Now()) {
				return []eventstream.Message{eventstream.StaleMessage}
			}
			// It writes to memory, and neither part of it can fail.
			render.Partial(f.id, templ.Raw(part.html)).Render(context.WithoutCancel(r.Context()), &html)
		}
		if html.Len() == 0 {
			return nil
		}
		// A file name may contain a carriage return, which would end a line.
		data := strings.ReplaceAll(html.String(), "\r", "&#13;")
		return []eventstream.Message{{ID: waiting[len(waiting)-1].ID, Data: data}}
	})
}

// lastChange returns the id of the last event that changes f, or 0.
func (f *fragment) lastChange(waiting []events.Message) uint64 {
	for _, m := range slices.Backward(waiting) {
		if f.on[m.Event.Name()] {
			return m.ID
		}
	}
	return 0
}

// current returns the fragment as it was after the event needed or later. Pages that wait
// for the same event share one rendering, unless their callers may do different things.
func (l *Live) current(r *http.Request, f *fragment, needed uint64) rendering {
	caller, _ := access.From(r.Context()) // Events has checked it
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.newest[caller.Scope].state < needed {
		// The others still need it when this page is closed.
		asked, limit := context.WithoutCancel(r.Context()), loadTimeout
		if f.own {
			asked, limit = r.Context(), ownTimeout
		}
		ctx, cancel := context.WithTimeout(asked, limit)
		defer cancel()
		state := l.streams.LastID() // before loading, as for a page
		html, err := f.make(ctx)
		if err != nil {
			var b strings.Builder
			// Without the limit: a load that has run into it is in the log, and only a page that is gone is not.
			l.render.LoadFailed(r.WithContext(asked), f.id, err).Render(context.WithoutCancel(ctx), &b)
			html = b.String()
		}
		f.newest[caller.Scope] = rendering{html, state, err != nil && app.Explain(err).Code == fault.Internal}
	}
	return f.newest[caller.Scope]
}
