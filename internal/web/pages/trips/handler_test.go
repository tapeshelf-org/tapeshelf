package trips

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with actions that are written down.
type recorder struct {
	*fixture.App
	did    []string
	err    error // what the actions return
	broken error // what Exposure returns
}

func newRecorder(s fixture.Scenario) *recorder { return &recorder{App: fixture.Open(s)} }

func (a *recorder) Exposure(ctx context.Context) (library.Exposure, error) {
	if a.broken != nil {
		return library.Exposure{}, a.broken
	}
	return a.App.Exposure(ctx)
}

func (a *recorder) act(format string, args ...any) error {
	a.did = append(a.did, fmt.Sprintf(format, args...))
	return a.err
}

// given writes a field that may be missing.
func given[T any](field *T) string {
	if field == nil {
		return "-"
	}
	return fmt.Sprint(*field)
}

func (a *recorder) EditTrip(_ context.Context, id, version int64, set library.TripChanges) (library.Trip, error) {
	return library.Trip{}, a.act("edit %d v%d from %s to %s date %s tapes %s", id, version, given(set.From), given(set.To), given(set.Date), given(set.Tapes))
}
func (a *recorder) PackTrip(_ context.Context, id, version int64, tapes *[]string) (library.Trip, error) {
	return library.Trip{}, a.act("pack %d v%d %s", id, version, given(tapes))
}
func (a *recorder) ArriveTrip(_ context.Context, id int64, tapes *[]string) (library.Trip, error) {
	return library.Trip{}, a.act("arrive %d %s", id, given(tapes))
}
func (a *recorder) AddPlace(_ context.Context, set library.PlaceChanges) (library.Place, error) {
	return library.Place{}, a.act("add %s", *set.Name)
}
func (a *recorder) EditPlace(_ context.Context, id string, version int64, set library.PlaceChanges) (library.Place, error) {
	km := "-"
	if set.Distance != nil {
		km = given(*set.Distance)
	}
	return library.Place{}, a.act("edit %s v%d name %s km %s drive %s", id, version, given(set.Name), km, given(set.HasDrive))
}
func (a *recorder) DeletePlace(_ context.Context, id string) error { return a.act("delete %s", id) }

func (a *recorder) handler(t *testing.T) *Handler {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
}

// ask sends a form to one handler.
func ask(h http.HandlerFunc, pattern, path, form string) *httptest.ResponseRecorder {
	method, _, _ := strings.Cut(pattern, " ")
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, h)
	r := httptest.NewRequest(method, path, strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios[:2] { // Migration has the trips of Everyday
		rec := ask(newRecorder(s).handler(t).Page, "GET /trips", "/trips", "")
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		for _, id := range []string{nextID, exposureID, placesID, historyID} {
			if n := strings.Count(body, ` id="`+id+`"`); n != 1 {
				t.Errorf("%s: the page has the fragment %s %d times", s, id, n)
			}
		}
		golden.Check(t, "page-"+string(s), templ.Raw(dropStream.ReplaceAllString(body, "")))
	}
}

// A section that cannot be loaded does not take the others with it.
func TestPageWithoutItsData(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	a.broken = errors.New("disk I/O error")
	rec := ask(a.handler(t).Page, "GET /trips", "/trips", "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `<div id="trips-exposure" class="error" role="alert">`) || !strings.Contains(body, "T106") || strings.Contains(body, "I/O") {
		t.Errorf("status %d, want a message only for the exposure:\n%s", rec.Code, body)
	}
}

func TestActions(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	h := a.handler(t)
	const trip, pack, arrive, places, place = "PATCH /trips/{id}", "POST /trips/{id}/pack", "POST /trips/{id}/arrive", "POST /places", "PATCH /places/{id}"
	for _, tt := range []struct {
		handler             http.HandlerFunc
		pattern, path, form string
		did, answer         string
	}{
		{h.EditTrip, trip, "/trips/2", "version=3&from=office", "edit 2 v3 from office to - date - tapes -", nextID},
		{h.EditTrip, trip, "/trips/2", "version=3&to=office", "edit 2 v3 from - to office date - tapes -", nextID},
		{h.EditTrip, trip, "/trips/2", "version=3&date=2026-12-27", "edit 2 v3 from - to - date 2026-12-27 tapes -", nextID},
		{h.EditTrip, trip, "/trips/2", "version=3&date=", "edit 2 v3 from - to - date  tapes -", nextID},
		{h.EditTrip, trip, "/trips/2", "version=3&list=all&tapes=T101&later=T106&tapes=+t005+", "edit 2 v3 from - to - date - tapes [T101 T005 T106]", nextID},
		// Without any tick, the list is empty, which is not the same as no list.
		{h.EditTrip, trip, "/trips/2", "version=3&list=all", "edit 2 v3 from - to - date - tapes []", nextID},
		{h.EditTrip, trip, "/trips/next", "", "edit 0 v0 from - to - date - tapes -", nextID}, // no trip has this number
		{h.Pack, pack, "/trips/2/pack", "version=3&list=all&tapes=T101&tapes=T102&later=T106", "pack 2 v3 [T101 T102]", nextID},
		{h.Pack, pack, "/trips/2/pack", "version=3&list=all&later=T106", "pack 2 v3 []", nextID},
		{h.Arrive, arrive, "/trips/2/arrive", "tapes=T101", "arrive 2 [T101]", nextID},
		{h.Arrive, arrive, "/trips/2/arrive", "", "arrive 2 -", nextID},
		{h.AddPlace, places, "/places", "name=Office", "add Office", placesID},
		{h.EditPlace, place, "/places/office", "version=2&name=Work&distance_km=+7", "edit office v2 name Work km 7 drive -", placesID},
		{h.EditPlace, place, "/places/office", "version=2&name=Work&distance_km=", "edit office v2 name Work km - drive -", placesID},
		// The button is in the form with the name, which somebody may have begun to change.
		{h.EditPlace, place, "/places/office", "version=2&name=Wo&distance_km=7&has_drive=true", "edit office v2 name - km - drive true", placesID},
		{h.DeletePlace, "DELETE /places/{id}", "/places/office", "", "delete office", placesID},
	} {
		a.did, a.err = nil, nil
		rec := ask(tt.handler, tt.pattern, tt.path, tt.form)
		if rec.Code != http.StatusOK || !strings.Contains(strings.SplitAfter(rec.Body.String(), ">")[0], ` id="`+tt.answer+`"`) {
			t.Errorf("%s: %d %s, want the fragment %s", tt.did, rec.Code, rec.Body, tt.answer)
		}
		if !slices.Equal(a.did, []string{tt.did}) {
			t.Errorf("%s %s has done %q, want %q", tt.path, tt.form, a.did, tt.did)
		}

		a.err = fault.New(fault.Conflict, "This was changed in the meantime.")
		rec = ask(tt.handler, tt.pattern, tt.path, tt.form)
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<hx-partial hx-target="#`+tt.answer+`-error"`) || !strings.Contains(body, "changed in the meantime") {
			t.Errorf("%s: an error is %d %s, want a message next to %s", tt.did, rec.Code, body, tt.answer)
		}
	}
	a.did, a.err = nil, nil
	if rec := ask(h.EditPlace, place, "/places/office", "version=2&name=Work&distance_km=far"); rec.Code != http.StatusBadRequest || len(a.did) > 0 || !strings.Contains(rec.Body.String(), "whole number of kilometres") {
		t.Errorf("a distance that is no number: %d %s, done %q", rec.Code, rec.Body, a.did)
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	body.WriteString(ask(newRecorder(fixture.Everyday).handler(t).Page, "GET /trips", "/trips", "").Body.String())
	if err := Next(newNext(everyKind(t))).Render(t.Context(), &body); err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body.String(), -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}
