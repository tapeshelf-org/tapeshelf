package browser

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// tripsSite has the collection PS5 with its first three volumes, full, and the second
// copies T101 to T103, which belong to the family house.
type tripsSite struct {
	t     *testing.T
	pages http.Handler
	tapes *library.Library
}

func newTripsSite(t *testing.T) *tripsSite {
	t.Helper()
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(t.Context(), cfg, st)
	must(err)
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	must(err)
	tapes, collections := library.New(st, bus, current), collection.New(st, bus, storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus}))
	_, err = tapes.AddPlace(t.Context(), library.PlaceChanges{Name: new("Family house")})
	must(err)
	_, err = collections.Create(t.Context(), collection.Changes{Name: new("PS5"), Kind: new(collection.Archive), Copies: new(2), CopyPlaces: &[]string{"family-house"}}, nil)
	must(err)
	made := int64(0)
	for volume := range 3 {
		for n := 1; n <= 2; n++ {
			made++
			must(tapes.Change(t.Context(), func(tx *library.Tx) error {
				target := library.Target{Collection: "ps5", Copy: n}
				if n > 1 {
					target.Volume = volume + 1
				}
				_, err1 := tx.Reserve(made, target)
				begun, err2 := tx.Begin(made, tape.Tape{Generation: 5})
				written, err3 := tx.Formatted(made, tape.VolumeInfo{UUID: fmt.Sprint("u", made), Barcode: begun.Barcode}, tape.Usage{Capacity: 1500e9, Free: 1500e9})
				return errors.Join(err1, err2, err3, tx.Written(written.ID, tape.Usage{Capacity: 1500e9, Free: 100e9}), tx.Fill(written.ID))
			}))
		}
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseLibrary(tapes)
	a.UseCollections(collections)
	a.UseCatalog(catalog.New(st), nil)
	return &tripsSite{t, web.Routes(log, a, bus, nil), tapes}
}

// wantTrip compares the next trip on the server: "1 v2 home>family-house T101 T102".
func (s *tripsSite) wantTrip(want string) {
	s.t.Helper()
	trip, err := s.tapes.NextTrip(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	got := fmt.Sprintf("%d v%d %s>%s", trip.ID, trip.Version, trip.From, trip.To)
	for _, one := range trip.Tapes {
		got += " " + one.Tape
	}
	if got != want {
		s.t.Errorf("the next trip is %q, want %q", got, want)
	}
}

const ticked = `[...document.querySelectorAll("#trips-next .trip-tapes input:checked")].map(i => i.value).join(" ")`

func tick(tape string) string { return `#trips-next input[type="checkbox"][value="` + tape + `"]` }

// Two open tabs show the same list, whatever somebody has clicked in them before. So a
// change in one is never undone by the next one in the other.
func TestTwoTabsPlanTheSameTrip(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	url := serve(t, behindGate(t, s.pages)) + routes.Trips()
	a, b := open(t, url), open(t, url)
	wait := func(want string) {
		t.Helper()
		for _, p := range []*page{a, b} {
			p.waitUntil("both tabs have the ticks "+want, ticked+` === "`+want+`"`)
		}
	}
	wait("T101 T102 T103")

	// From here on, the browser ignores the attribute "checked" of T102 in b.
	b.click(tick("T102"))
	wait("T101 T103")
	b.click(tick("T102"))
	wait("T101 T102 T103")
	a.click(tick("T102"))
	wait("T101 T103")
	if value[bool](a, `document.activeElement !== document.querySelector('`+tick("T102")+`')`) {
		t.Error("the tick has lost the focus")
	}
	b.run(`document.querySelector('` + tick("T101") + `').focus()`)
	b.press(" ")
	wait("T103")
	s.wantTrip("1 v5 home>family-house T103")

	// The same for a choice, and with two places it turns the trip around.
	choose := func(p *page, id, place string) {
		p.run(`{ const s = document.querySelector("#trips-next-` + id + `-1 select"); s.value = "` + place + `"; s.dispatchEvent(new Event("change", { bubbles: true })) }`)
	}
	ends := func(p *page, want string) {
		t.Helper()
		p.waitUntil("the way is "+want, `[...document.querySelectorAll(".trip-route select")].map(s => s.value).join(">") === "`+want+`"`)
	}
	choose(a, "from", "family-house")
	ends(b, "family-house>home")
	choose(b, "to", "family-house")
	ends(a, "home>family-house")
	wait("T101 T102 T103")
	choose(a, "to", "home")
	ends(a, "family-house>home")
	ends(b, "family-house>home")
	wait("")
}

// A page that has missed an update does not overwrite anything.
func TestAStaleListIsRefused(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	p := open(t, serve(t, behindGate(t, s.pages))+routes.Trips())
	p.run(`document.addEventListener("htmx:finally:request", () => { window.answered = true })`)
	p.click(tick("T102"))
	// The event can come before the answer. Until the answer is there, the next change waits, and
	// then goes with the new version.
	p.waitUntil("the trip is saved", `window.answered && document.querySelector('#trips-next-tapes-1 [name="version"]').value === "2"`)
	p.expect("/trips/1: status 409")
	// At once, because the event of the first change may still come and bring the version.
	p.run(`document.querySelector('#trips-next-tapes-1 [name="version"]').value = "1"; document.querySelector('` + tick("T103") + `').click()`)
	p.waitUntil("a message says so", `document.querySelector("#trips-next-error").textContent.includes("changed in the meantime")`)
	s.wantTrip("1 v2 home>family-house T101 T103")
}

// Somebody ticks faster than the network is, and presses the button at once.
func TestQuickTicksAndPack(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	slow := hold(s.pages, "PATCH "+routes.Trip(1))
	seen := record(slow)
	p := open(t, serve(t, behindGate(t, seen))+routes.Trips())
	// The tick of T101 comes back before the server has heard that it was gone.
	p.run(`document.querySelector('` + tick("T101") + `').click();
		document.querySelector('` + tick("T101") + `').click();
		document.querySelector('` + tick("T103") + `').click();
		document.querySelector("#trips-next .trip-buttons .btn--primary").click()`)
	slow.wait(t)
	p.waitUntil("the stream has brought the first change", `document.querySelector('#trips-next-tapes-1 [name="version"]').value === "2"`)
	close(slow.release)
	p.waitUntil("the trip is packed", `document.querySelector("#trips-next-packed-1") !== null`)
	if n := len(seen.all("PATCH " + routes.Trip(1))); n != 3 {
		t.Errorf("there were %d changes, want one for each tick", n)
	}
	var packed []string
	trip, err := s.tapes.Trip(t.Context(), 1)
	for _, one := range trip.Tapes {
		packed = append(packed, one.Tape)
	}
	if err != nil || !slices.Equal(packed, []string{"T101", "T102"}) {
		t.Errorf("packed are %v, %v, want those that had a tick at the end", packed, err)
	}
}

// Somebody stands next to the box with a phone, packs the tapes, and confirms them in the
// family house.
func TestATripByPhone(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	p := openSized(t, serve(t, behindGate(t, s.pages))+routes.Trips(), 390, 844)
	large := func() {
		t.Helper()
		if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
			t.Errorf("the page is %d px wide", wide)
		}
		if small := value[string](p, `[...document.querySelectorAll("#trips-next button, #trips-next label, #trips-next select, #trips-next input:not([type=hidden], [type=checkbox]), #trips-next summary")]
			.map(b => [b, b.getBoundingClientRect()]).filter(([, r]) => r.height > 0 && r.height < 44).map(([b, r]) => b.outerHTML.slice(0, 60) + " " + r.height).join()`); small != "" {
			t.Errorf("a thumb misses %s", small)
		}
	}
	large()
	p.click("#trips-next .trip-buttons .btn--primary")
	p.waitUntil("the trip is packed", `document.querySelectorAll("#trips-next-packed-1 .btn--solid").length === 3`)
	large()
	p.run(`document.querySelector("#trips-next-1-arrival-T102 button").focus()`)
	p.press(kb.Enter)
	p.waitUntil("one has arrived", `document.querySelectorAll("#trips-next-packed-1 .trip-arrived").length === 1`)
	if one, err := s.tapes.Tape(t.Context(), "T102"); err != nil || one.Place != "family-house" {
		t.Errorf("T102 is %+v, %v", one, err)
	}

	// One has stayed at home after all.
	p.click("#trips-next-packed-1 summary")
	p.click(tick("T103"))
	p.waitUntil("it is not on the trip", `!document.querySelector("#trips-next-packed-1").textContent.includes("T103")`)
	if !value[bool](p, `document.querySelector("#trips-next-packed-1 details").open`) {
		t.Error("the list that somebody corrects was closed")
	}
	p.run(`{ const i = document.querySelector("#trips-next-add-1-number"); i.focus(); i.value = "t103" }`)
	p.click("#trips-next-add-1 button")
	p.waitUntil("it is there again, and the field is empty", `document.querySelector("#trips-next-1-arrival-T103") !== null && document.querySelector("#trips-next-add-1-number").value === ""`)

	asked := make(chan string, 1)
	p.tab.OnDialog(func(question string) bool { asked <- question; return true })
	p.click("#trips-next-packed-1 .btn--primary")
	p.waitUntil("the trip is in the history", `document.querySelector("#trips-history").textContent.includes("T101, T102, T103") && document.querySelector("#trips-next-packed-1") === null`)
	if question := receive(t, "the question", asked); !strings.Contains(question, "T101 and T103") {
		t.Errorf("the question was %q", question)
	}
	p.waitUntil("nothing is at risk", `document.querySelector("#trips-exposure").textContent.includes("Every volume has a copy in another place")`)
}

// Somebody plans a trip, packs it and confirms it, while the table of the tapes is open in
// another tab with one of them. Both follow.
func TestATripReachesTheTable(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	server := serve(t, behindGate(t, s.pages))
	table, p := open(t, server+routes.TapesWith(routes.TapesView{Tape: "T102"})), open(t, server+routes.Trips())
	where := func(want string) {
		t.Helper()
		table.waitUntil("the table says "+want, `document.querySelector("#tapes-list-row-T102").cells[4].textContent === "`+want+`" && document.querySelector(".tapes-one [role=status]").textContent.includes("`+want+`")`)
	}
	where("Home")
	table.click(".tapes-edit summary")
	table.run(`document.querySelector(".tapes-form [name=note]").value = "half written"`)

	p.click(tick("T101"))
	p.click(tick("T103"))
	p.waitUntil("only one tape goes", ticked+` === "T102" && document.querySelector('#trips-next-tapes-1 [name="version"]').value === "3"`)
	p.click("#trips-next .trip-buttons .btn--primary")
	where("on the way to Family house")
	p.waitUntil("the trip is packed", `document.querySelector("#trips-next-1-arrival-T102 button") !== null`)
	p.click("#trips-next-1-arrival-T102 button")
	where("Family house")
	table.waitUntil("the volume is safe", `document.querySelector(".tapes-one").textContent.includes("T002 at Home, T102 at Family house")`)
	if got := value[string](table, `document.querySelector(".tapes-form [name=note]").value`); got != "half written" {
		t.Errorf("the note that somebody types is %q", got)
	}
}

// What somebody types about a place stays there while tapes come and go, and gives way
// when the place itself changes.
func TestPlacesKeepWhatSomebodyTypes(t *testing.T) {
	t.Parallel()
	s := newTripsSite(t)
	p := open(t, serve(t, behindGate(t, s.pages))+routes.Trips())
	p.run(`document.querySelector("#trips-add-place input").value = "Office"`)
	p.click("#trips-add-place button")
	p.waitUntil("the new place is a choice, and the field is empty",
		`document.querySelector('#trips-next select option[value="office"]') !== null && document.querySelector("#trips-add-place input").value === "" && document.querySelector("#trips-places-office") !== null`)

	p.click("#trips-places-family-house summary")
	const name = `document.querySelector('#trips-places-family-house [name="name"]')`
	p.run(name + `.value = "Par"`)
	if _, err := s.tapes.Arrive(t.Context(), "T101", "family-house"); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the number of tapes changes", `document.querySelector("#trips-places-family-house summary").textContent.includes("1 tape")`)
	if got := value[string](p, name+`.value`); got != "Par" {
		t.Errorf("the field has %q", got)
	}
	if _, err := s.tapes.EditPlace(t.Context(), "family-house", 1, library.PlaceChanges{Name: new("Parents")}); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the field has the new name", name+`.value === "Parents"`)
	p.run(name + `.value = "Mum and Dad"`)
	p.click(`#trips-places-family-house button[type="submit"]`)
	p.waitUntil("the name is saved", `document.querySelector("#trips-places-family-house summary").textContent.includes("Mum and Dad") &&
		document.querySelector('#trips-next select[name="to"] option:checked').textContent === "Mum and Dad"`)
}
