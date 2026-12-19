package sse

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// site has two fragments besides the number next to Jobs: tapes-list, which shows
// the number of times that it was loaded, and tapes-secret for administrators.
type site struct {
	*testing.T
	*Live
	bus   *events.Bus
	log   strings.Builder
	url   string
	loads atomic.Int32
	err   error // what loading tapes-list returns, if not nil
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{T: t, bus: events.New()}
	log, st := slog.New(slog.NewTextHandler(&s.log, nil)), storetest.New(t)
	a := app.New(log, st, nil, job.New(job.Config{Log: log, Store: st, Bus: s.bus}), app.Versions{})
	s.Live = New(render.New(log), a, eventstream.New(s.bus, a.StillAllowed))
	s.Add("tapes-list", access.Read, s.list, events.TapeUpdated{}, events.QueueChanged{})
	s.Add("tapes-secret", access.Admin, func(context.Context) (templ.Component, error) {
		return templ.Raw(`<p id="tapes-secret">ts_1</p>`), nil
	}, events.TapeUpdated{})
	return s
}

func (s *site) list(ctx context.Context) (templ.Component, error) {
	if _, err := access.From(ctx); err == nil {
		s.Error("a fragment could depend on the caller, but all pages share it")
	}
	n := s.loads.Add(1)
	return templ.Raw(fmt.Sprintf(`<p id="tapes-list">loaded %d</p>`, n)), s.err
}

// stream opens the stream of a page that has loaded everything up to now.
func (s *site) stream(caller access.Caller, fragments ...string) *bufio.Reader {
	s.Helper()
	if s.url == "" {
		mux := http.NewServeMux()
		for _, c := range []access.Caller{accesstest.Owner, reader} {
			mux.Handle("/"+string(c.Scope)+"/", http.StripPrefix("/"+string(c.Scope), accesstest.As(c, withMay(s.Events))))
		}
		server := httptest.NewServer(mux)
		s.Cleanup(server.Close)
		s.url = server.URL
	}
	r, err := http.NewRequestWithContext(s.Context(), http.MethodGet, s.url+"/"+string(caller.Scope)+routes.Events(fragments...), nil)
	if err != nil {
		s.Fatal(err)
	}
	r.Header.Set("Last-Event-ID", fmt.Sprint(s.bus.LastID()))
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() { response.Body.Close() })
	lines := bufio.NewReader(response.Body)
	if first := s.next(lines); !strings.HasPrefix(first, "event: heartbeat\n") {
		s.Fatalf("the stream begins with %q", first)
	}
	return lines
}

// withMay does what web.Mux does. Only the owner may do something.
func withMay(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := access.From(r.Context())
		h(w, r.WithContext(ui.WithMay(r.Context(), func(string, string) bool { return caller == accesstest.Owner })))
	})
}

func (s *site) next(lines *bufio.Reader) string {
	s.Helper()
	var message string
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			s.Fatalf("the stream has ended after %q: %v", message, err)
		}
		if line == "\n" {
			return message
		}
		message += line
	}
}

func message(id uint64, partials ...string) string {
	return fmt.Sprintf("id: %d\ndata: %s\n", id, strings.Join(partials, ""))
}

func partialOf(id, html string) string {
	return fmt.Sprintf(`<hx-partial hx-target="#%s" hx-swap="outerMorph">%s</hx-partial>`, id, html)
}

var reader = access.Caller{Name: "cron", Via: access.ViaProxy, Scope: access.Read}

func ask(caller access.Caller, h http.HandlerFunc) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	accesstest.As(caller, h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	return rec
}

func (s *site) get(caller access.Caller, id string) *httptest.ResponseRecorder {
	return ask(caller, func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("name", id)
		s.ServeFragment(w, r)
	})
}

func text(t *testing.T, c templ.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestOneFunction uses a fragment in the four ways.
func TestOneFunction(t *testing.T) {
	s := newSite(t)
	const want = `<p id="tapes-list">loaded %d</p>`
	ask(reader, func(_ http.ResponseWriter, r *http.Request) {
		page := s.Page(r)
		if got := text(t, page.Fragment("tapes-list")); got != fmt.Sprintf(want, 1)+`<div id="tapes-list-error" class="error action-error" role="alert"></div>` {
			t.Errorf("the page has %s", got)
		}
		lazy := page.Lazy("tapes-secret")
		if lazy.ID != "tapes-secret" || lazy.URL != "/tapes/frag/tapes-secret" {
			t.Errorf("the section that loads later is %+v", lazy)
		}
		after := s.bus.LastID()
		s.bus.Publish(events.QueueChanged{}) // while the page is made
		shell := page.Shell("Tapes", layout.Tapes)
		if got, want := shell.Stream, (layout.Stream{URL: "/events?show=tapes-list,tapes-secret,shell-job-badge", After: after}); got != want {
			t.Errorf("the stream is %+v, want %+v", got, want)
		}
		if got := text(t, shell.JobBadge); !strings.Contains(got, `id="shell-job-badge"`) {
			t.Errorf("the badge is %s", got)
		}
	})
	answer := ask(reader, func(w http.ResponseWriter, r *http.Request) { s.Answer(w, r, "tapes-list", nil) })
	if answer.Code != 200 || answer.Body.String() != fmt.Sprintf(want, 2) {
		t.Errorf("an action answers with %d %s", answer.Code, answer.Body)
	}
	if got := s.get(reader, "tapes-list"); got.Code != 200 || got.Body.String() != fmt.Sprintf(want, 3) {
		t.Errorf("GET answers with %d %s", got.Code, got.Body)
	}
	stream := s.stream(reader, "tapes-list")
	s.bus.Publish(events.TapeUpdated{Tape: "T007"})
	if got, want := s.next(stream), message(s.bus.LastID(), partialOf("tapes-list", fmt.Sprintf(want, 4))); got != want {
		t.Errorf("the stream has\n%s, want\n%s", got, want)
	}
}

// TestCost counts how often a fragment is loaded.
func TestCost(t *testing.T) {
	s := newSite(t)
	var streams []*bufio.Reader
	for range 5 {
		streams = append(streams, s.stream(reader, "tapes-list", "shell-job-badge"))
	}
	other := s.stream(reader, "shell-job-badge", "a-page-from-before-an-upgrade")

	// Nothing here depends on the progress of a job.
	s.bus.Publish(events.JobProgress{Job: 57})
	s.bus.Publish(events.TapeUpdated{Tape: "T007"})
	for _, stream := range streams {
		if got, want := s.next(stream), message(s.bus.LastID(), partialOf("tapes-list", `<p id="tapes-list">loaded 1</p>`)); got != want {
			t.Errorf("the stream has\n%s, want\n%s", got, want)
		}
	}
	if n := s.loads.Load(); n != 1 {
		t.Errorf("five pages have loaded the fragment %d times, want once", n)
	}

	s.bus.Publish(events.JobUpdated{Job: 57})
	if got := s.next(other); !strings.HasPrefix(got, fmt.Sprintf("id: %d\n", s.bus.LastID())) || strings.Contains(got, "tapes-list") {
		t.Errorf("a page without the list gets %s", got)
	}
}

// TestSeveralEvents has events that wait for the same fragment.
func TestSeveralEvents(t *testing.T) {
	s := newSite(t)
	waiting, release := make(chan struct{}), make(chan struct{})
	s.Add("tapes-slow", access.Read, func(context.Context) (templ.Component, error) {
		n := s.loads.Add(1)
		if n == 1 {
			waiting <- struct{}{}
			<-release
		}
		return templ.Raw(fmt.Sprintf(`<p id="tapes-slow">loaded %d</p>`, n)), nil
	}, events.ScanDone{})
	stream := s.stream(reader, "tapes-slow")
	s.bus.Publish(events.ScanDone{})
	<-waiting
	for range 100 {
		s.bus.Publish(events.ScanDone{})
	}
	close(release)
	s.next(stream)
	if got, want := s.next(stream), message(s.bus.LastID(), partialOf("tapes-slow", `<p id="tapes-slow">loaded 2</p>`)); got != want {
		t.Errorf("after 100 events, the stream has\n%s, want one rendering:\n%s", got, want)
	}
}

// TestScope has a caller who may not see everything.
func TestScope(t *testing.T) {
	s := newSite(t)
	if got := s.get(reader, "tapes-secret"); got.Code != http.StatusForbidden || strings.Contains(got.Body.String(), "ts_1") {
		t.Errorf("GET answers with %d %s", got.Code, got.Body)
	}
	ask(reader, func(_ http.ResponseWriter, r *http.Request) {
		if got := text(t, s.Page(r).Fragment("tapes-secret")); strings.Contains(got, "ts_1") || !strings.HasPrefix(got, `<div id="tapes-secret" class="error"`) {
			t.Errorf("the page has %s, want the refusal", got)
		}
	})
	fromReader, fromOwner := s.stream(reader, "tapes-secret", "tapes-list"), s.stream(accesstest.Owner, "tapes-secret", "tapes-list")
	s.bus.Publish(events.TapeUpdated{Tape: "T007"})
	if got := s.next(fromOwner); !strings.Contains(got, "ts_1") {
		t.Errorf("the owner gets %s, want everything", got)
	}
	if got := s.next(fromReader); strings.Contains(got, "ts_1") || !strings.Contains(got, "loaded") {
		t.Errorf("the reader gets %s, want only the list", got)
	}
}

func TestErrors(t *testing.T) {
	s := newSite(t)
	stream := s.stream(reader, "tapes-list")
	s.err = errors.New("the disk is gone")
	s.bus.Publish(events.QueueChanged{})
	if got := s.next(stream); !strings.Contains(got, `<div id="tapes-list" class="error" role="alert">`) || strings.Contains(got, "disk") {
		t.Errorf("the stream has %s, want a general message in the place of the fragment", got)
	}
	if n := strings.Count(s.log.String(), "the disk is gone"); n != 1 {
		t.Errorf("the log has the reason %d times, want once:\n%s", n, s.log.String())
	}
	if got := s.get(reader, "tapes-list"); got.Code != http.StatusInternalServerError {
		t.Errorf("GET answers with %d %s", got.Code, got.Body)
	}
	s.err = fault.New(fault.Conflict, "The tape is in use.")
	ask(reader, func(_ http.ResponseWriter, r *http.Request) {
		if got := text(t, s.Page(r).Fragment("tapes-list")); !strings.Contains(got, "The tape is in use.") {
			t.Errorf("the page has %s, want the message", got)
		}
	})
	s.err = nil
	s.bus.Publish(events.QueueChanged{})
	if got := s.next(stream); !strings.Contains(got, "loaded") {
		t.Errorf("the next update is %s, want the fragment", got)
	}
	if got := s.get(reader, "tapes-nothing"); got.Code != http.StatusNotFound {
		t.Errorf("GET of an unknown fragment answers with %d", got.Code)
	}
	s.Add("tapes-nameless", access.Read, func(context.Context) (templ.Component, error) { return templ.Raw(`<p id="tapes">`), nil })
	if got := s.get(reader, "tapes-nameless"); got.Code != http.StatusInternalServerError {
		t.Errorf("a fragment whose element has another id answers with %d, want 500", got.Code)
	}
}

// TestAnswerWithAnError checks that an action that fails only adds a message. It does
// not even load the fragment.
func TestAnswerWithAnError(t *testing.T) {
	s := newSite(t)
	got := ask(reader, func(w http.ResponseWriter, r *http.Request) {
		s.Answer(w, r, "tapes-list", fault.New(fault.Conflict, "The tape is in use."))
	})
	want := partialOf("tapes-list-error", `<div id="tapes-list-error" class="error action-error" role="alert">The tape is in use.</div>`)
	if got.Code != http.StatusConflict || got.Body.String() != want {
		t.Errorf("got %d %s, want 409 %s", got.Code, got.Body, want)
	}
	if n := s.loads.Load(); n != 0 {
		t.Errorf("the fragment was loaded %d times", n)
	}
}

// TestPageFail has a page about something that does not exist, and one that cannot be
// loaded.
func TestPageFail(t *testing.T) {
	s := newSite(t)
	fail := func(err error) (int, string) {
		got := ask(reader, func(w http.ResponseWriter, r *http.Request) { s.Page(r).Fail(w, layout.Tapes, err) })
		return got.Code, got.Body.String()
	}
	for _, tt := range []struct {
		err    error
		status int
		want   []string
		retry  bool
	}{
		{fault.New(fault.NotFound, "There is no tape T099."), 404, []string{"<h1>Not found</h1>", "There is no tape T099."}, false},
		{errors.New("the disk is gone"), 500, []string{"<h1>This page cannot be shown</h1>", "Something went wrong."}, true},
	} {
		status, body := fail(tt.err)
		for _, part := range append(tt.want, `href="/tapes" aria-current="page"`, `id="shell-job-badge"`) {
			if !strings.Contains(body, part) {
				t.Errorf("%v: the page does not have %s:\n%s", tt.err, part, body)
			}
		}
		if status != tt.status || strings.Contains(body, "Try again") != tt.retry || strings.Contains(body, "hx-sse") || strings.Contains(body, "disk") {
			t.Errorf("%v: status %d, or a wrong page:\n%s", tt.err, status, body)
		}
	}
}

// TestButtonsDependOnTheScope has two pages whose callers may do different things.
// Each gets its own rendering from the stream.
func TestButtonsDependOnTheScope(t *testing.T) {
	s := newSite(t)
	s.Add("tapes-button", access.Read, func(context.Context) (templ.Component, error) {
		return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			_, err := fmt.Fprintf(w, `<p id="tapes-button">%t</p>`, ui.May(ctx, "POST", "/tapes"))
			return err
		}), nil
	}, events.TapeUpdated{})
	fromReader, fromOwner := s.stream(reader, "tapes-button"), s.stream(accesstest.Owner, "tapes-button")
	s.bus.Publish(events.TapeUpdated{Tape: "T007"})
	if got := s.next(fromOwner); !strings.Contains(got, ">true<") {
		t.Errorf("the owner gets %s", got)
	}
	if got := s.next(fromReader); !strings.Contains(got, ">false<") {
		t.Errorf("the reader gets %s", got)
	}
}

// TestMistakes has what a developer does wrong. Every one fails at the first use.
func TestMistakes(t *testing.T) {
	s := newSite(t)
	load := s.list
	ask(reader, func(_ http.ResponseWriter, r *http.Request) {
		for name, mistake := range map[string]func(){
			"two fragments with the name": func() { s.Add("tapes-list", access.Read, load) },
			"is not the name":             func() { s.Add("tapes", access.Read, load) },
			"no fragment has the name":    func() { s.Page(r).Fragment("tapes-lsit") },
			"Call Shell last": func() {
				page := s.Page(r)
				page.Shell("Tapes", layout.Tapes)
				page.Fragment("tapes-list")
			},
		} {
			func() {
				defer func() {
					if got := fmt.Sprint(recover()); !strings.Contains(got, name) {
						t.Errorf("the panic is %q, want one with %q", got, name)
					}
				}()
				mistake()
			}()
		}
	})
}
