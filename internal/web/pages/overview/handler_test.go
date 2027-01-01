package overview

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// sample is the sample data, which can fail.
type sample struct {
	*fixture.App
	bus    *events.Bus
	broken error         // what Overview returns
	loads  [][]job.State // of Jobs
	asked  int           // for Overview
}

func (a *sample) Overview(ctx context.Context) (app.Overview, error) {
	a.asked++
	if a.broken != nil {
		return app.Overview{}, a.broken
	}
	return a.App.Overview(ctx)
}

func (a *sample) Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error) {
	a.loads = append(a.loads, states)
	return a.App.Jobs(ctx, states, page)
}

func (a *sample) handler(t *testing.T) *Handler {
	t.Helper()
	if a.bus == nil {
		a.bus = events.New()
	}
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(a.bus, a.StillAllowed)), a, func() time.Time { return golden.Now })
}

func get(h http.HandlerFunc) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	return rec
}

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := &sample{App: fixture.Open(s)}
		rec := get(a.handler(t).Page)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		for _, id := range []string{statusID, decisionID, newDrivesID, tilesID, collectionsID, undecidedID, drivesID, nextID} {
			if n := strings.Count(rec.Body.String(), ` id="`+id+`"`); n != 1 {
				t.Errorf("%s: the page has the fragment %s %d times", s, id, n)
			}
		}
		if a.asked != 1 {
			t.Errorf("%s: the page has asked %d times for the same numbers", s, a.asked)
		}
		want := 0
		if s == fixture.FreshInstall || s == fixture.UsedTape {
			want = 1
		}
		if n := strings.Count(rec.Body.String(), firstDayID+`"`); min(n, 1) != want {
			t.Errorf("%s: the card of the first day is there %d times", s, n)
		}
		if strings.Count(rec.Body.String(), `role="status"`) != 1 {
			t.Errorf("%s: the page needs one status line", s)
		}
		golden.CheckPage(t, "page-"+string(s), rec.Body.String())
	}
}

// noEnd has a tape without an end of data.
type noEnd struct{ *fixture.App }

func (a noEnd) TapesWithoutEnd(ctx context.Context) ([]app.Problem, error) {
	_, p, err := a.NoEnd(ctx)
	return []app.Problem{p}, err
}

func TestATapeWithoutAnEnd(t *testing.T) {
	a := noEnd{fixture.Open(fixture.Everyday)}
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
	part, err := h.decisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "tape-without-an-end", part)
}

// A job that asks about the tape in the drive is above everything else, and nothing on the page
// looks as if it wrote or as if a tape had to be inserted.
func TestTheFirstJobAsks(t *testing.T) {
	t.Parallel()
	page := func(s fixture.Scenario) string {
		return get((&sample{App: fixture.Open(s)}).handler(t).Page).Body.String()
	}
	body := page(fixture.UsedTape)
	for _, want := range []string{
		"Waiting for your decision", "The tape in the drive has data on it", "The tape is called “Old backups”. On it: 18,204 files, 812 GB.",
		"Job #1, “Projects &amp; docs: the first full copy”, waits for you. Nothing is written until you decide.",
		"The first tape waits for your decision", "Decide about the tape in the drive", "Decide about this tape", `href="/jobs/1/insert-tape"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, wrong := range []string{"Insert the tape", "Insert a blank tape to start", "Writing now", "is being written"} {
		if strings.Contains(body, wrong) {
			t.Errorf("the page says %q", wrong)
		}
	}
	if at := strings.Index(body, "The tape in the drive has data on it"); at > strings.Index(body, ` id="`+tilesID+`"`) {
		t.Error("the question is below the numbers")
	}
	if other := page(fixture.Everyday); strings.Contains(other, "The tape in the drive has data on it") || !strings.Contains(other, `id="overview-decision" class="stack" aria-label="Waiting for your decision" hidden`) {
		t.Error("without a question, the box is there")
	}
}

// After the first day, the list of what comes next says the same.
func TestTheNextThingIsADecision(t *testing.T) {
	t.Parallel()
	e := newTapeChange(app.TapeChange{Job: 5, Due: true, Asks: true, Blank: true, Tape: "T010", Name: "Films Vol. 2"}, true, 0, golden.Now)
	if e.Title != "Now: decide about the tape in the drive" || e.Text != "Films Vol. 2" || e.Link.Label != "Decide about this tape" || e.Link.Href != "/jobs/5/insert-tape" {
		t.Errorf("%+v", e)
	}
	if e := newTapeChange(app.TapeChange{Job: 5, Due: true, Blank: true, Tape: "T010"}, true, 0, golden.Now); e.Title != "Now: insert a blank tape" || e.Link.Label != "Insert the tape" {
		t.Errorf("without a question: %+v", e)
	}
}

// A section that cannot be loaded does not take the others with it.
func TestPageWithoutItsData(t *testing.T) {
	a := &sample{App: fixture.Open(fixture.Everyday), broken: errors.New("disk I/O error")}
	rec := get(a.handler(t).Page)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `<div id="overview-tiles" class="error" role="alert">`) || !strings.Contains(body, "Retro Games") || !strings.Contains(body, "Ultrium 3000") || strings.Contains(body, "I/O") {
		t.Errorf("status %d, want a message for the tiles and the collections as usual:\n%s", rec.Code, body)
	}
}

// The drives are loaded for every step forward of a job.
func TestTheDrivesLoadOnlyWhatIsUnderWay(t *testing.T) {
	a := &sample{App: fixture.Open(fixture.Everyday)}
	if _, err := a.handler(t).drives(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(a.loads) != 1 || slices.ContainsFunc(a.loads[0], func(s job.State) bool { return s == job.Queued || s == job.Scheduled || s.Finished() }) {
		t.Errorf("they have loaded %v", a.loads)
	}
}

// An event brings the fragments that it can change, and no others.
func TestEventsUpdateThePage(t *testing.T) {
	for _, tt := range []struct {
		event events.Event
		want  []string
	}{
		{events.JobProgress{Job: 57}, []string{collectionsID, drivesID, nextID}},
		{events.JobUpdated{Job: 57}, []string{collectionsID, decisionID, drivesID, firstDayID, nextID, tilesID}},
		{events.QueueChanged{}, []string{collectionsID, firstDayID, nextID, tilesID}},
		{events.DriveUpdated{Drive: "HU1"}, []string{collectionsID, decisionID, drivesID, firstDayID, newDrivesID, nextID, tilesID}},
		{events.TapeUpdated{Tape: "T001"}, []string{collectionsID, decisionID, drivesID, firstDayID, newDrivesID, nextID, statusID, tilesID}},
		{events.TripUpdated{}, []string{nextID, tilesID}},
		{events.BlankTapesChanged{}, []string{collectionsID, firstDayID, nextID, tilesID}},
		{events.SetupUpdated{}, []string{collectionsID, drivesID, firstDayID, nextID, statusID, tilesID}},
		{events.ScanDone{}, []string{collectionsID, firstDayID, nextID, statusID, tilesID, undecidedID}},
		{events.CollectionUpdated{}, []string{collectionsID, firstDayID, nextID, statusID, tilesID, undecidedID}},
		{events.PreviewsProgress{}, []string{collectionsID}},
		{events.ProblemOpened{}, []string{decisionID}},
		{events.ProblemResolved{}, []string{decisionID}},
	} {
		a := &sample{App: fixture.Open(fixture.Everyday)}
		h := a.handler(t)
		server := httptest.NewServer(accesstest.As(accesstest.Owner, http.HandlerFunc(h.live.Events)))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		r, err := http.NewRequestWithContext(ctx, "GET", server.URL+routes.Events(statusID, decisionID, newDrivesID, firstDayID, tilesID, collectionsID, undecidedID, drivesID, nextID), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Last-Event-ID", strconv.FormatUint(a.bus.LastID(), 10))
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		published := false
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			if lines.Text() == "event: heartbeat" && !published {
				a.bus.Publish(tt.event) // the stream is open
				published = true
			}
			for _, m := range target.FindAllStringSubmatch(lines.Text(), -1) {
				got = append(got, m[1])
			}
			if lines.Text() == "" && len(got) > 0 {
				break // one message has all of them
			}
		}
		response.Body.Close()
		cancel()
		server.Close()
		if slices.Sort(got); !slices.Equal(got, tt.want) {
			t.Errorf("%T updates %q, want %q", tt.event, got, tt.want)
		}
	}
}

var target = regexp.MustCompile(`<hx-partial hx-target="#([\w-]+)"`)

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	for _, s := range fixture.Scenarios {
		body := get((&sample{App: fixture.Open(s)}).handler(t).Page).Body.String()
		golden.WantStyles(t, body)
	}
}

// hiding can close the list of what is left to do.
type hiding struct {
	*fixture.App
	hidden bool
}

func (a *hiding) HideChecklist(context.Context) error { a.hidden = true; return nil }

func TestHideChecklist(t *testing.T) {
	a := &hiding{App: fixture.Open(fixture.FreshInstall)}
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return fixture.Now })
	r := httptest.NewRequest("POST", routes.HideChecklist(), nil)
	r.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.HideChecklist)).ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || !a.hidden || !strings.Contains(rec.Body.String(), `id="`+firstDayID+`"`) {
		t.Errorf("hiding the list answers %d %s", rec.Code, rec.Body)
	}
}
