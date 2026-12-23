package tapes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data, which can fail, with the action written down.
type recorder struct {
	*fixture.App
	bus    *events.Bus
	tapes  []library.Tape // in place of those of the sample data, if not nil
	broken error          // what Tapes returns
	did    []string
	err    error // what the action returns
}

func newRecorder(s fixture.Scenario) *recorder {
	return &recorder{App: fixture.Open(s), bus: events.New()}
}

func (a *recorder) Tapes(ctx context.Context) ([]library.Tape, error) {
	if a.tapes != nil || a.broken != nil {
		return a.tapes, a.broken
	}
	return a.App.Tapes(ctx)
}

func (a *recorder) EditTape(_ context.Context, id string, version int64, set library.Changes) (library.Tape, error) {
	did := fmt.Sprintf("%s@%d", id, version)
	if set.Place != nil {
		did += fmt.Sprintf(" place=%q", *set.Place)
	}
	if set.Note != nil {
		did += fmt.Sprintf(" note=%q", *set.Note)
	}
	a.did = append(a.did, did)
	return library.Tape{}, a.err
}

func (a *recorder) handler() *Handler {
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(a.bus, a.StillAllowed)), a, func() time.Time { return golden.Now })
}

func get(h *Handler, v routes.TapesView) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.Page)).ServeHTTP(rec, httptest.NewRequest("GET", routes.TapesWith(v), nil))
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for name, tt := range map[string]struct {
		scenario fixture.Scenario
		view     routes.TapesView
		forms    int // for the place and the note
	}{
		"page":               {fixture.Everyday, routes.TapesView{Tape: "T007"}, 1},
		"page-filter":        {fixture.Everyday, routes.TapesView{Text: "vol. 1", Place: "home"}, 0},
		"page-fresh-install": {fixture.FreshInstall, routes.TapesView{}, 0},
		"page-unknown":       {fixture.Migration, routes.TapesView{Tape: "T999"}, 0},
	} {
		rec := get(newRecorder(tt.scenario).handler(), tt.view)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		body := rec.Body.String()
		if n := strings.Count(body, `<form id="tapes-edit-`); n != tt.forms {
			t.Errorf("%s has %d forms for a tape, want %d", name, n, tt.forms)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(body, "")))
	}
}

func TestLinkToTheSummary(t *testing.T) {
	for tape, want := range map[string]bool{"T007": true, "T008": false, "T009": false} {
		body := get(newRecorder(fixture.Everyday).handler(), routes.TapesView{Tape: tape}).Body.String()
		if strings.Contains(body, `href="/collections/retro-games/summary?tape=`+tape+`"`) != want || strings.Contains(body, ">Summary<") != want {
			t.Errorf("%s has a link: %v", tape, !want)
		}
	}
}

func TestPageWithoutTapes(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	a.tapes = []library.Tape{}
	if body := get(a.handler(), routes.TapesView{}).Body.String(); !strings.Contains(body, "You have 3 blank tapes on the shelf.") || strings.Contains(body, `class="tapes-filter"`) {
		t.Errorf("the page without tapes is\n%s", body)
	}
	a.broken = errors.New("disk I/O error")
	rec := get(a.handler(), routes.TapesView{Tape: "T007"})
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Count(body, `class="error" role="alert"`) != 3 || !strings.Contains(body, `id="tapes-blank"`) || strings.Contains(body, "I/O") {
		t.Errorf("status %d, want a message for each of three fragments, and the blank tapes as usual:\n%s", rec.Code, body)
	}
}

func TestEditATape(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	h := a.handler()
	send := func(id string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PATCH", routes.Tape(id), strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(h.Edit)).ServeHTTP(rec, r)
		return rec
	}
	if rec := send("T007", url.Values{"version": {"3"}, "place": {"family-house"}, "note": {"one\r\ntwo"}}); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `<form id="tapes-edit-T007"`) {
		t.Errorf("saving answers %d %s", rec.Code, rec.Body)
	}
	send("T008", url.Values{"version": {"x"}, "note": {""}}) // without the place, which is the drive
	if want := []string{`T007@3 place="family-house" note="one\ntwo"`, `T008@0 note=""`}; !slices.Equal(a.did, want) {
		t.Errorf("app was told %q, want %q", a.did, want)
	}
	a.err = fault.New(fault.Conflict, "Somebody else has changed it.")
	if rec := send("T007", nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), `hx-target="#tapes-edit-T007-error"`) || !strings.Contains(rec.Body.String(), "Somebody else has changed it.") {
		t.Errorf("a conflict answers %d %s", rec.Code, rec.Body)
	}
}

// An event brings the list and the details of this page, with its filter and its tape.
// Nothing touches the form. The number of blank tapes says what they are for, so it follows, too.
func TestEventsUpdateThePage(t *testing.T) {
	list, panel := listOf(routes.TapesView{Tape: "T007", Place: "home"}), sse.ID(panelID, "T007")
	for _, tt := range []struct {
		event events.Event
		want  []string
	}{
		{events.TapeUpdated{Tape: "T001"}, []string{blankID, list, panel, summaryID}},
		{events.CollectionUpdated{}, []string{blankID, list, panel, summaryID}},
		{events.TripUpdated{}, []string{list, panel}},
		{events.DriveUpdated{Drive: "HU1"}, []string{blankID, list, panel}},
		{events.QueueChanged{}, []string{blankID, list, panel}},
		{events.JobUpdated{Job: 57}, []string{blankID, list, panel}},
	} {
		a := newRecorder(fixture.Everyday)
		got := updates(t, a, tt.event, summaryID, blankID, list, panel, sse.ID(editID, "T007"))
		if targets := targetsOf(got); !slices.Equal(targets, tt.want) {
			t.Errorf("%T updates %q, want %q", tt.event, targets, tt.want)
		}
		if strings.Contains(got, ">T101<") || !strings.Contains(got, `id="tapes-list-row-T007" class="tapes-row" aria-current="true"`) || !strings.Contains(got, "9 of 11 tapes") {
			t.Errorf("%T brings a list without the filter or the tape of the page:\n%s", tt.event, got)
		}
	}
}

// updates returns the message with which the stream answers an event.
func updates(t *testing.T, a *recorder, event events.Event, shown ...string) string {
	t.Helper()
	server := httptest.NewServer(accesstest.As(accesstest.Owner, http.HandlerFunc(a.handler().live.Events)))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", server.URL+routes.Events(shown...), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Last-Event-ID", strconv.FormatUint(a.bus.LastID(), 10))
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	published, got := false, ""
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		if lines.Text() == "event: heartbeat" && !published {
			a.bus.Publish(event) // the stream is open
			published = true
		}
		if strings.Contains(lines.Text(), "<hx-partial") {
			got = lines.Text()
		}
		if got != "" && lines.Text() == "" {
			break
		}
		if got != "" {
			got += lines.Text()
		}
	}
	return got
}

var target = regexp.MustCompile(`<hx-partial hx-target="#([\w-]+)"`)

func targetsOf(message string) []string {
	var all []string
	for _, m := range target.FindAllStringSubmatch(message, -1) {
		if !slices.Contains(all, m[1]) {
			all = append(all, m[1])
		}
	}
	slices.Sort(all)
	return all
}

// The list keeps its name when somebody writes the same query in another way. A name
// with nonsense in it finds no tape and breaks nothing.
func TestMadeUpLists(t *testing.T) {
	h := newRecorder(fixture.Everyday).handler()
	for _, query := range []string{"place=home&tape=T007", "tape=T007&place=home", "%zz", "x", "state=<b>"} {
		c, err := h.list(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := c.Render(t.Context(), &b); err != nil || !strings.Contains(b.String(), ` id="`+sse.ID(listID, query)+`"`) {
			t.Errorf("%q: %v, %.200s", query, err, b.String())
		}
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	a := newRecorder(fixture.Everyday)
	body := get(a.handler(), routes.TapesView{Tape: "T004", Text: "vol"}).Body.String()
	a.tapes = many(t).tapes
	body += get(a.handler(), routes.TapesView{}).Body.String()
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}
