// Package trips is the page Places & trips: which tapes to take to the other place, how
// much would be gone if one place burned down, and the places themselves.
//
// Somebody uses it with a phone in the hand, next to a box of tapes. So every change of
// the next trip is saved at once, and the numbers and the buttons are large.
package trips

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs. app.App has it, and fixture.App has it with the sample
// data.
type App interface {
	Places(ctx context.Context) ([]library.Place, error)
	NextTrip(ctx context.Context) (library.Trip, error)
	Trips(ctx context.Context) ([]library.Trip, error)
	Exposure(ctx context.Context) (library.Exposure, error)
	Tapes(ctx context.Context) ([]library.Tape, error)
	TapeCase(ctx context.Context, number string) (library.Case, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Drives() []drives.Drive
	TapesReady(ctx context.Context) (map[string]time.Duration, error)
	CopiesNotQueued(ctx context.Context) ([]app.CopyDue, error)
	SecondCopies(ctx context.Context, collection string) (app.SecondCopies, error)

	EditTrip(ctx context.Context, id, version int64, set library.TripChanges) (library.Trip, error)
	PackTrip(ctx context.Context, id, version int64, tapes *[]string) (library.Trip, error)
	ArriveTrip(ctx context.Context, id int64, tapes *[]string) (library.Trip, error)
	AddPlace(ctx context.Context, set library.PlaceChanges) (library.Place, error)
	EditPlace(ctx context.Context, id string, version int64, set library.PlaceChanges) (library.Place, error)
	DeletePlace(ctx context.Context, id string) error
}

// The fragments. They are the ids of their elements.
const (
	nextID     = "trips-next"
	exposureID = "trips-exposure"
	placesID   = "trips-places"
	historyID  = "trips-history"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the page. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	// A proposal changes with everything on which it depends.
	live.Add(nextID, access.Read, h.next,
		events.TripUpdated{}, events.TapeUpdated{}, events.PlacesChanged{}, events.CollectionUpdated{}, events.JobUpdated{}, events.QueueChanged{},
		events.BlankTapesChanged{}, events.DriveUpdated{})
	live.Add(exposureID, access.Read, h.exposure, events.TripUpdated{}, events.TapeUpdated{}, events.PlacesChanged{}, events.CollectionUpdated{},
		events.QueueChanged{}, events.BlankTapesChanged{})
	live.Add(placesID, access.Read, h.places, events.PlacesChanged{}, events.TapeUpdated{}, events.TripUpdated{})
	live.Add(historyID, access.Read, h.history, events.TripUpdated{}, events.PlacesChanged{})
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		Next:     live.Fragment(nextID),
		Exposure: live.Fragment(exposureID),
		Places:   live.Fragment(placesID),
		History:  live.Fragment(historyID),
		Shell:    live.Shell(copy.Trips, layout.Tapes),
	}))
}

// What the fragments load.

// unfinished are the jobs that still need their tapes.
var unfinished = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped, job.Queued, job.Scheduled}

// known is what the page says about tapes and places by their number and id.
type known struct {
	places      []library.Place
	tapes       map[string]library.Tape
	collections []collection.Collection
	missing     []missing
	drives      []drives.Drive
	jobs        []job.Job
	// ready says in how much time a job is done with a tape, and due why no job makes a copy.
	ready map[string]time.Duration
	due   []app.CopyDue
	now   time.Time
}

// known loads it. on are the tapes of the next trip.
func (h *Handler) known(ctx context.Context, on []library.TripTape) (known, error) {
	k := known{tapes: map[string]library.Tape{}, drives: h.app.Drives(), now: h.now()}
	var err error
	if k.places, err = h.app.Places(ctx); err != nil {
		return k, err
	}
	tapes, err := h.app.Tapes(ctx)
	if err != nil {
		return k, err
	}
	for _, t := range tapes {
		k.tapes[t.ID] = t
	}
	// A tape that a job is going to make has only its number yet. The number says what
	// will be on it.
	for _, one := range on {
		if _, exists := k.tapes[one.Tape]; exists {
			continue
		}
		c, err := h.app.TapeCase(ctx, one.Tape)
		if err != nil {
			return k, err
		}
		k.tapes[one.Tape] = c.Tape
	}
	k.collections, err = h.app.Collections(ctx)
	k.missing = missingCopies(k.collections, k.tapes)
	return k, err
}

func (h *Handler) next(ctx context.Context) (templ.Component, error) {
	next, err := h.app.NextTrip(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Trips(ctx)
	if err != nil {
		return nil, err
	}
	k, err := h.known(ctx, next.Tapes)
	if err != nil {
		return nil, err
	}
	page, err := h.app.Jobs(ctx, unfinished, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	k.jobs = page.Items
	if k.ready, err = h.app.TapesReady(ctx); err != nil {
		return nil, err
	}
	if k.due, err = h.app.CopiesNotQueued(ctx); err != nil {
		return nil, err
	}
	return Next(newNext(next, all, k)), nil
}

func (h *Handler) exposure(ctx context.Context) (templ.Component, error) {
	e, err := h.app.Exposure(ctx)
	if err != nil {
		return nil, err
	}
	next, err := h.app.NextTrip(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Trips(ctx)
	if err != nil {
		return nil, err
	}
	k, err := h.known(ctx, next.Tapes)
	if err != nil {
		return nil, err
	}
	vm := newExposure(e, next, all, k)
	if c, ok := oneCopy(k); ok && vm.Next == "" && vm.Size != "" {
		follows, err := h.app.SecondCopies(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		vm.KeepTwo = collections.NewKeepTwo(c, follows, k.places, exposureID)
	}
	return Exposure(vm), nil
}

func (h *Handler) places(ctx context.Context) (templ.Component, error) {
	places, err := h.app.Places(ctx)
	if err != nil {
		return nil, err
	}
	return Places(newPlaces(places)), nil
}

func (h *Handler) history(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Trips(ctx)
	if err != nil {
		return nil, err
	}
	places, err := h.app.Places(ctx)
	if err != nil {
		return nil, err
	}
	return History(newHistory(all, places, h.now())), nil
}

// The actions. Each has a twin in the API that calls the same method of app.

// EditTrip saves one field of a trip, or its list of tapes.
func (h *Handler) EditTrip(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.EditTrip(r.Context(), tripID(r), version(r), tripChanges(r))
	h.live.Answer(w, r, nextID, err)
}

// Pack sends only the tapes that have a tick and are ready. One that a job still makes
// stays behind, and the next trip has it again.
func (h *Handler) Pack(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.PackTrip(r.Context(), tripID(r), version(r), new(field(r, "tapes")))
	h.live.Answer(w, r, nextID, err)
}

// Arrive is for one tape, or without "tapes" for all.
func (h *Handler) Arrive(w http.ResponseWriter, r *http.Request) {
	var tapes *[]string
	if some := field(r, "tapes"); len(some) > 0 {
		tapes = &some
	}
	_, err := h.app.ArriveTrip(r.Context(), tripID(r), tapes)
	h.live.Answer(w, r, nextID, err)
}

func (h *Handler) AddPlace(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.AddPlace(r.Context(), library.PlaceChanges{Name: new(r.FormValue("name"))})
	h.live.Answer(w, r, placesID, err)
}

func (h *Handler) EditPlace(w http.ResponseWriter, r *http.Request) {
	set, err := placeChanges(r)
	if err == nil {
		_, err = h.app.EditPlace(r.Context(), r.PathValue("id"), version(r), set)
	}
	h.live.Answer(w, r, placesID, err)
}

func (h *Handler) DeletePlace(w http.ResponseWriter, r *http.Request) {
	err := h.app.DeletePlace(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, placesID, err)
}

// What the forms send.

// tripID returns the number in the path. Without one it is 0, which no trip has, so app
// says that the trip does not exist.
func tripID(r *http.Request) int64 { return integer(r.PathValue("id")) }

// version is what the page has shown. Without it, app refuses the change.
func version(r *http.Request) int64 { return integer(r.FormValue("version")) }

func integer(text string) int64 {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// field returns the values of a field without empty ones.
func field(r *http.Request, name string) []string {
	r.FormValue(name) // reads the form
	values := []string{}
	for _, v := range r.Form[name] {
		if v = strings.ToUpper(strings.TrimSpace(v)); v != "" {
			values = append(values, v)
		}
	}
	return values
}

// tripChanges returns what a form changes. Each has one field of the trip. The one with
// the tapes says so in "list", because without any tick it has no other field.
func tripChanges(r *http.Request) library.TripChanges {
	var set library.TripChanges
	for name, to := range map[string]**string{"from": &set.From, "to": &set.To, "date": &set.Date} {
		if value := r.FormValue(name); r.Form.Has(name) {
			*to = &value
		}
	}
	if r.Form.Has("list") {
		set.Tapes = new(append(field(r, "tapes"), field(r, "later")...))
	}
	return set
}

func placeChanges(r *http.Request) (set library.PlaceChanges, err error) {
	if r.FormValue("has_drive") == "true" {
		return library.PlaceChanges{HasDrive: new(true)}, nil
	}
	var km *int
	if text := strings.TrimSpace(r.FormValue("distance_km")); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			return set, fault.Invalid("distance_km", "must be a whole number of kilometres, or empty.")
		}
		km = &n
	}
	return library.PlaceChanges{Name: new(r.FormValue("name")), Distance: &km}, nil
}
