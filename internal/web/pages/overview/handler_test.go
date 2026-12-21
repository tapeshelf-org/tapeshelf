package overview

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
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

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := &sample{App: fixture.Open(s)}
		rec := get(a.handler(t).Page)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		for _, id := range []string{statusID, newDrivesID, tilesID, collectionsID, undecidedID, drivesID, nextID} {
			if n := strings.Count(rec.Body.String(), ` id="`+id+`"`); n != 1 {
				t.Errorf("%s: the page has the fragment %s %d times", s, id, n)
			}
		}
		if a.asked != 1 {
			t.Errorf("%s: the page has asked %d times for the same numbers", s, a.asked)
		}
		want := 0
		if s == fixture.FreshInstall {
			want = 1
		}
		if n := strings.Count(rec.Body.String(), firstDayID+`"`); min(n, 1) != want {
			t.Errorf("%s: the card of the first day is there %d times", s, n)
		}
		if strings.Count(rec.Body.String(), `role="status"`) != 1 {
			t.Errorf("%s: the page needs one status line", s)
		}
		golden.Check(t, "page-"+string(s), templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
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
		{events.JobUpdated{Job: 57}, []string{collectionsID, drivesID, firstDayID, nextID, tilesID}},
		{events.QueueChanged{}, []string{collectionsID, firstDayID, nextID, tilesID}},
		{events.DriveUpdated{Drive: "HU1"}, []string{collectionsID, drivesID, firstDayID, newDrivesID, nextID, tilesID}},
		{events.TapeUpdated{Tape: "T001"}, []string{collectionsID, drivesID, firstDayID, newDrivesID, nextID, statusID, tilesID}},
		{events.TripUpdated{}, []string{nextID, tilesID}},
		{events.BlankTapesChanged{}, []string{collectionsID, firstDayID, nextID, tilesID}},
		{events.SetupUpdated{}, []string{collectionsID, drivesID, firstDayID, nextID, statusID, tilesID}},
		{events.ScanDone{}, []string{collectionsID, firstDayID, nextID, statusID, tilesID, undecidedID}},
		{events.CollectionUpdated{}, []string{collectionsID, firstDayID, nextID, statusID, tilesID, undecidedID}},
		{events.PreviewsProgress{}, []string{collectionsID}},
	} {
		a := &sample{App: fixture.Open(fixture.Everyday)}
		h := a.handler(t)
		server := httptest.NewServer(accesstest.As(accesstest.Owner, http.HandlerFunc(h.live.Events)))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		r, err := http.NewRequestWithContext(ctx, "GET", server.URL+routes.Events(statusID, newDrivesID, firstDayID, tilesID, collectionsID, undecidedID, drivesID, nextID), nil)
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
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range fixture.Scenarios {
		body := get((&sample{App: fixture.Open(s)}).handler(t).Page).Body.String()
		for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
			for class := range strings.FieldsSeq(m[1]) {
				if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
					t.Errorf("app.css has no rule for .%s", class)
				}
			}
		}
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
