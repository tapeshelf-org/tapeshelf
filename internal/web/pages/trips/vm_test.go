package trips

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func on(month time.Month, day, hour int) time.Time {
	return time.Date(2026, month, day, hour, 5, 0, 0, golden.Now.Location())
}

// sample is what the page knows in the sample data.
func sample(t *testing.T, s fixture.Scenario) (next library.Trip, all []library.Trip, k known) {
	t.Helper()
	h := newRecorder(s).handler(t)
	next, err := h.app.NextTrip(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if all, err = h.app.Trips(t.Context()); err != nil {
		t.Fatal(err)
	}
	if k, err = h.known(t.Context(), next.Tapes); err != nil {
		t.Fatal(err)
	}
	page, err := h.app.Jobs(t.Context(), job.NotEnded, paging.Request{})
	if err != nil {
		t.Fatal(err)
	}
	k.jobs = page.Items
	if k.ready, err = h.app.TapesReady(t.Context()); err != nil {
		t.Fatal(err)
	}
	if k.due, err = h.app.CopiesNotQueued(t.Context()); err != nil {
		t.Fatal(err)
	}
	return next, all, k
}

// everyKind has every kind of entry that the fragment Next can show.
func everyKind(t *testing.T) (library.Trip, []library.Trip, known) {
	next, all, k := sample(t, fixture.Everyday)
	k.places = append(k.places, library.Place{ID: "office", Name: "Office", Version: 3})
	next.ID, next.Version = 3, 7
	next.Date = on(time.December, 12, 0)
	next.Tapes = []library.TripTape{{Tape: "T006"}, {Tape: "T003", Ready: true}, {Tape: "T008"}, {Tape: "T099"}}
	next.Suggested = []string{"T004"}
	next.BringBack = []string{"T101", "T102"}
	packed := library.Trip{ID: 2, From: "home", To: "office", Date: on(time.December, 17, 0), State: library.TripPacked, Version: 4, Tapes: []library.TripTape{
		{Tape: "T001", Ready: true, ArrivedAt: new(on(time.December, 18, 17))}, {Tape: "T002", Ready: true}, {Tape: "T005", Ready: true},
	}}
	one := packed
	one.ID, one.Tapes = 4, []library.TripTape{{Tape: "T007", Ready: true}}
	return next, append([]library.Trip{packed, one}, all...), k
}

func TestNext(t *testing.T) {
	next, all, k := everyKind(t)
	golden.Check(t, "next-every-kind", Next(newNext(next, all, k)))

	// Somebody who may only look sees the same without any control.
	look := ui.WithMay(t.Context(), func(string, string) bool { return false })
	golden.Check(t, "next-read-only", templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		return Next(newNext(next, all, k)).Render(look, w)
	}))

	k.places = k.places[:1]
	golden.Check(t, "next-one-place", Next(newNext(library.Trip{ID: 1, From: "home", State: library.TripPlanned, Proposed: true, Version: 1}, nil, k)))
}

func TestPlanned(t *testing.T) {
	next, all, k := everyKind(t)
	vm := newNext(next, all, k)
	got := map[string]TapeVM{}
	var order []string
	for _, one := range vm.Planned.List.Tapes {
		got[one.Number] = one
		order = append(order, one.Number)
	}
	if want := "T003 T004 T006 T008 T099"; strings.Join(order, " ") != want {
		t.Errorf("the tapes are %v, want %s", order, want)
	}
	for number, want := range map[string]struct {
		field, note, details string
		on                   bool
	}{
		"T003": {"tapes", "", "", true},
		"T004": {"tapes", "It belongs there too, but it is not on the list.", "", false},
		"T006": {"later", "Job #60 needs it in the drive", "/jobs", true},
		"T008": {"later", "It is in the drive. Eject it first.", "", true},
		"T099": {"later", "It is not finished: something on it is missing or was not read back yet.", "", true},
	} {
		if one := got[number]; one.Field != want.field || one.Note != want.note || one.Details != want.details || one.On != want.on {
			t.Errorf("%s is %+v, want %+v", number, one, want)
		}
	}
	p := vm.Planned
	if p.Pack.Disabled || p.PackNote != "" || p.Date.Hint != "This day is over." || p.Date.Min != "2026-12-18" {
		t.Errorf("the trip is %+v", p)
	}
	if p.Turn.Name != "from" || p.Turn.Value != "family-house" || p.Turn.Form != p.From.ID {
		t.Errorf("the button for the way back is %+v", p.Turn)
	}
	if len(vm.OnTheWay) != 2 || vm.OnTheWay[0].All.URL == "" || vm.OnTheWay[1].All.URL != "" {
		t.Errorf("on the way are %+v, want one button for all if there are several tapes", vm.OnTheWay)
	}
	if all := vm.OnTheWay[0].All.Confirm; !strings.Contains(all, "T002 and T005 all at Office") {
		t.Errorf("the question is %q", all)
	}
	if list := vm.OnTheWay[0].List.Tapes; len(list) != 2 {
		t.Errorf("the list to correct has %+v, but a tape that has arrived stays on the trip", list)
	}

	next, all, k = sample(t, fixture.Everyday)
	p = newNext(next, all, k).Planned
	if one := p.List.Tapes[0]; one.Name != "PS5 Vol. 2 · copy 2" || one.Note != "Job #60 makes it, 3rd in the queue, ready about Dec 19" || one.Details != "/tapes/T006/copy" {
		t.Errorf("the tape that a job is going to make is %+v", one)
	}
	if !p.Pack.Disabled || p.PackNote == "" || !p.ArriveHint.Disabled {
		t.Error("a trip without a tape that is ready can be packed")
	}
	if len(p.Missing) != 1 || p.Missing[0].URL != "/tapes/T004/copy" {
		t.Errorf("the missing copies are %+v", p.Missing)
	}
	if got := p.Missing[0].Note; got != "Not made yet: no blank tape is left that isn't planned. Buy one by Dec 22 to take it too." {
		t.Errorf("PS4 Vol. 2: %q", got)
	}
}

// What the page says about the time of jobs, and nothing if nobody knows it.
func TestWhenItIsReady(t *testing.T) {
	next, all, k := sample(t, fixture.Everyday)
	notes := func() string {
		p := newNext(next, all, k).Planned
		return p.List.Tapes[0].Note + " | " + p.Missing[0].Note
	}
	const job, missing, buy = "Job #60 makes it, 3rd in the queue", " | Not made yet: ", "no blank tape is left that isn't planned, so buy one more."
	next.Date = on(time.December, 19, 0).Add(-5 * time.Minute) // the copy is ready on that day, but the next one is not
	if got := notes(); got != job+", ready about Dec 19"+missing+buy {
		t.Errorf("a trip tomorrow: %s", got)
	}
	next.Date = on(time.December, 18, 0)
	if got := notes(); got != job+", ready about Dec 19, after this trip"+missing+buy {
		t.Errorf("a trip today: %s", got)
	}
	next.Date = on(time.December, 24, 0)
	ready := k.ready["T106"]
	k.ready["T106"] = 5 * 24 * time.Hour // the copies before it take until Dec 23
	if got := notes(); !strings.HasSuffix(got, missing+buy) {
		t.Errorf("a long queue: %s", got)
	}
	delete(k.ready, "T106")
	if got := notes(); got != job+missing+buy {
		t.Errorf("a job of unknown length: %s", got)
	}
	k.ready["T106"] = ready
	k.due[0].Reason, k.due[0].Job = collection.NotCancelled, 12
	if got := notes(); got != job+", ready about Dec 19"+missing+"job #12 was cancelled, so it doesn't come back by itself." {
		t.Errorf("a job that was cancelled: %s", got)
	}
	k.due[0].Reason, k.due[0].Takes = collection.NotBlank, 0
	delete(k.ready, "T106")
	if got := notes(); got != job+missing+buy {
		t.Errorf("nobody knows any time: %s", got)
	}
	k.due = nil
	if got := notes(); got != job+" | Not made yet, and no job makes it." {
		t.Errorf("nobody knows why: %s", got)
	}
}

// Only a collection that could keep a second copy somewhere else is asked to.
func TestWhoCouldKeepTwo(t *testing.T) {
	_, _, k := sample(t, fixture.Everyday)
	if c, ok := oneCopy(k); !ok || c.ID != "photos" {
		t.Errorf("the collection is %q", c.ID)
	}
	k.places = k.places[:1]
	if c, ok := oneCopy(k); ok {
		t.Errorf("with one place, it is %q", c.ID)
	}
}

func TestNextCheck(t *testing.T) {
	next, _, k := sample(t, fixture.Everyday)
	if got := nextCheck(next, k); got != "Nothing is due. T101 and T102 have to be read back by Oct 11, 2027, and tapeshelf proposes the trip before that." {
		t.Errorf("got %q", got)
	}
	one := k.tapes["T102"]
	one.NextCheckAt = new(on(time.December, 30, 23))
	k.tapes["T102"] = one
	if got := nextCheck(next, k); !strings.Contains(got, "T102 has to be read back by Dec 30,") {
		t.Errorf("got %q", got)
	}
	// Nothing is read back where no drive is.
	next.From, next.To = next.To, next.From
	if got := nextCheck(next, k); got != "Nothing is due." {
		t.Errorf("got %q", got)
	}
}

func TestMissingCopies(t *testing.T) {
	tapes := map[string]library.Tape{"T001": {ID: "T001", Place: "home"}, "T101": {ID: "T101", Place: "office"}}
	copies := func(state library.VolumeState, all ...library.Copy) []collection.Collection {
		return []collection.Collection{{CopyPlaces: []string{"office"}, Volumes: []library.Volume{{State: state, Copies: all}}}}
	}
	first := library.Copy{Number: 1, Tape: "T001", Place: "home", State: library.CopyWritten}
	away := library.Copy{Number: 2, Tape: "T101", Place: "office", State: library.CopyWritten}
	begun := away
	begun.Incomplete = true
	for name, tt := range map[string]struct {
		all  []collection.Collection
		want string
	}{
		"planned":          {copies(library.VolumeClosed, first, library.Copy{Number: 2, State: library.CopyPlanned}), "T001 2 office only"},
		"lost":             {copies(library.VolumeClosed, first, library.Copy{Number: 2, State: library.CopyLost}), "T001 2 office only"},
		"queued":           {copies(library.VolumeClosed, first, library.Copy{Number: 2, State: library.CopyQueued}), ""},
		"still grows":      {copies(library.VolumeOpen, first, library.Copy{Number: 2, State: library.CopyPlanned}), ""},
		"a third one":      {copies(library.VolumeClosed, first, away, library.Copy{Number: 3, State: library.CopyPlanned}), "T001 3 "},
		"copy 2 not done":  {copies(library.VolumeClosed, first, begun, library.Copy{Number: 3, State: library.CopyPlanned}), "T001 3 only"},
		"nothing to copy":  {copies(library.VolumeClosed, library.Copy{Number: 1, State: library.CopyLost}, library.Copy{Number: 2, State: library.CopyPlanned}), ""},
		"made from copy 2": {copies(library.VolumeClosed, library.Copy{Number: 1, State: library.CopyLost}, away, library.Copy{Number: 3, State: library.CopyPlanned}), "T101 3 only"},
	} {
		var got []string
		for _, m := range missingCopies(tt.all, tapes) {
			text := strings.Join([]string{m.original.ID, string(rune('0' + m.copy)), m.place}, " ")
			if m.only {
				text = strings.TrimSpace(text) + " only"
			}
			got = append(got, text)
		}
		if strings.Join(got, ", ") != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestExposure(t *testing.T) {
	next, all, k := sample(t, fixture.Everyday)
	amount := func(volumes int, bytes int64) library.Amount {
		return library.Amount{Volumes: volumes, Bytes: bytes * 1e9}
	}
	packed := []library.Trip{{State: library.TripPacked}}
	for name, tt := range map[string]struct {
		e    library.Exposure
		all  []library.Trip
		want ExposureVM
	}{
		"one-place": {library.Exposure{
			Amount: amount(7, 8891), Of: amount(9, 11801), Places: []library.PlaceExposure{{Place: "home", Amount: amount(7, 8891)}}, AfterNextTrip: amount(6, 7401),
		}, all, ExposureVM{Box: ui.BoxWarn, Title: "Every copy at Home", Size: "8.89 TB", After: "7.40 TB · when T106 goes to Family house"}},
		"two-places": {library.Exposure{
			Amount: amount(2, 3000), Of: amount(9, 11801),
			Places: []library.PlaceExposure{{Place: "home", Amount: amount(1, 1000)}, {Place: "family-house", Amount: amount(1, 2000)}},
		}, packed, ExposureVM{Box: ui.BoxWarn, Title: "Every copy in one place", Size: "3.00 TB", After: "nothing · when everything on the way has arrived"}},
		"some-files": {library.Exposure{
			Amount: amount(1, 5), Of: amount(9, 11801), Partly: 1, Places: []library.PlaceExposure{{Place: "home", Amount: amount(1, 5)}}, AfterNextTrip: amount(1, 5),
		}, all, ExposureVM{Box: ui.BoxWarn, Title: "Every copy at Home", Size: "5.0 GB"}},
		"some-files-in-two-places": {library.Exposure{
			Amount: amount(2, 1005), Of: amount(9, 11801), Partly: 1, AfterNextTrip: amount(2, 1005),
			Places: []library.PlaceExposure{{Place: "home", Amount: amount(1, 1000)}, {Place: "family-house", Amount: amount(1, 5)}},
		}, all, ExposureVM{Box: ui.BoxWarn, Title: "Every copy in one place", Size: "1.00 TB"}},
		"no-change": {library.Exposure{
			Amount: amount(1, 1000), Of: amount(9, 11801), Places: []library.PlaceExposure{{Place: "home", Amount: amount(1, 1000)}}, AfterNextTrip: amount(1, 1000),
		}, all, ExposureVM{Box: ui.BoxWarn, Title: "Every copy at Home", Size: "1.00 TB"}},
		"safe":  {library.Exposure{Of: amount(9, 11801)}, all, ExposureVM{Box: ui.BoxOk, Title: "Every volume has a copy in another place"}},
		"empty": {library.Exposure{Amount: amount(1, 0), Of: amount(1, 0)}, all, ExposureVM{Box: ui.BoxRaised, Title: "Nothing is on tape yet"}},
	} {
		vm := newExposure(tt.e, next, tt.all, k)
		if vm.Box != tt.want.Box || vm.Title != tt.want.Title || vm.Size != tt.want.Size || vm.After != tt.want.After {
			t.Errorf("%s: %+v, want %+v", name, vm, tt.want)
		}
		if warn := vm.Box == ui.BoxWarn; warn != (vm.Next == "Copy 2 of PS4 Vol. 2 covers 1.45 TB more for one blank tape") {
			t.Errorf("%s: the next step is %q", name, vm.Next)
		}
		golden.Check(t, "exposure-"+name, Exposure(vm))
	}
}

// The largest copy comes first, and one that belongs where the volume already is helps
// nobody.
func TestNextCopy(t *testing.T) {
	sized := func(id string, bytes int64) library.Tape {
		return library.Tape{ID: id, Name: id, Place: "home", Usage: tape.Usage{Capacity: bytes * 1e9}}
	}
	k := known{missing: []missing{
		{original: sized("T001", 300), copy: 2, place: "home", only: true}, {original: sized("T002", 200), copy: 3, place: "office"},
		{original: sized("T003", 50), copy: 2, place: "office", only: true}, {original: sized("T004", 100), copy: 2, place: "office", only: true},
	}}
	e := library.Exposure{Amount: library.Amount{Volumes: 1, Bytes: 1}, Of: library.Amount{Volumes: 1, Bytes: 1}, Places: []library.PlaceExposure{{Place: "home"}}}
	if vm := newExposure(e, library.Trip{}, nil, k); vm.NextTo != "/tapes/T004/copy" {
		t.Errorf("the next step is %q", vm.Next)
	}
}

func TestPlacesAndHistory(t *testing.T) {
	_, all, k := sample(t, fixture.Everyday)
	k.places = append(k.places, library.Place{ID: "office", Name: "Office", Version: 3})
	vm := newPlaces(k.places)
	golden.Check(t, "places", Places(vm))
	for i, want := range []string{"9 tapes · the drive is here", "2 tapes · 102 km", "0 tapes"} {
		if vm.Places[i].Facts != want {
			t.Errorf("%s has %q, want %q", vm.Places[i].Name, vm.Places[i].Facts, want)
		}
		if home := i == 0; (vm.Places[i].MoveDrive.URL == "") != home || (vm.Places[i].Delete.URL == "") != home {
			t.Errorf("%s has the wrong buttons", vm.Places[i].Name)
		}
	}
	look := ui.WithMay(t.Context(), func(string, string) bool { return false })
	golden.Check(t, "places-read-only", templ.ComponentFunc(func(_ context.Context, w io.Writer) error { return Places(vm).Render(look, w) }))

	// A place that was deleted since has only its id.
	history := newHistory(all, k.places[:1], golden.Now)
	if len(history.Rows) != 1 || history.Rows[0].Route != "Home → family-house" || history.Rows[0].Tapes != "T101, T102" {
		t.Errorf("the history is %+v", history)
	}
}

func TestSentence(t *testing.T) {
	for want, numbers := range map[string][]string{
		"": nil, "T001": {"T001"}, "T001 and T002": {"T001", "T002"}, "T001, T002 and T003": {"T001", "T002", "T003"}, "4 tapes": {"T001", "T002", "T003", "T004"},
	} {
		if got := sentence(numbers); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// A restore needs the tape that it reads and those after it, and is done with the ones before.
func TestTapesOfARestore(t *testing.T) {
	k := known{now: golden.Now, tapes: map[string]library.Tape{}, jobs: []job.Job{{ID: 7, Kind: "restore", State: job.Running, Tapes: []string{"T001", "T002", "T003"}, TapeIndex: 2, TapeCount: 3}}}
	for number, needed := range map[string]bool{"T001": false, "T002": true, "T003": true} {
		k.tapes[number] = library.Tape{ID: number, FormattedAt: golden.Now}
		note := newTape(library.Trip{}, number, k).Note
		if got := note == copy.TripJobNeeds("7"); got != needed {
			t.Errorf("%s: %q, needed %v", number, note, needed)
		}
	}
}
