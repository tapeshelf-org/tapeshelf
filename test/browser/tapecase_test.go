package browser

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// Somebody scans the code on a case at the family house and presses the button. The
// phone is 375 px wide.
func TestATapeArrivesByPhone(t *testing.T) {
	t.Parallel()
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
	tapes := library.New(st, bus, current)
	_, err = catalog.New(st).AddCollection(t.Context(), catalog.Collection{Slug: "ps5", Name: "PS5", LabelName: "PS5", Kind: "archive", Copies: 1})
	must(err)
	must(tapes.Change(t.Context(), func(tx *library.Tx) error {
		_, err1 := tx.AddPlace(library.PlaceChanges{Name: new("Family house")})
		_, err2 := tx.Reserve(1, library.Target{Collection: "ps5", Copy: 1})
		begun, err3 := tx.Begin(1, tape.Tape{Generation: 5})
		_, err4 := tx.Formatted(1, tape.VolumeInfo{UUID: "u", Barcode: begun.Barcode}, tape.Usage{Capacity: 1500, Free: 100})
		next, err5 := tx.NextTrip()
		return errors.Join(err1, err2, err3, err4, err5, tx.Written("T001", tape.Usage{Capacity: 1500, Free: 100}), tx.Fill("T001"), func() error {
			_, err := tx.Pack(next.ID, 0, &[]string{"T001"})
			return err
		}())
	}))
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseLibrary(tapes)
	pages := record(behindGate(t, web.Routes(log, a, bus, nil)))

	p := openSized(t, serve(t, pages)+routes.Tape("T001"), 375, 667)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 375 {
		t.Errorf("the page is %d px wide", wide)
	}
	if small := value[string](p, `[...document.querySelectorAll(".tape-case button")].map(b => b.getBoundingClientRect())
		.filter(r => r.height < 44 || r.width < 300).map(r => r.width + "x" + r.height).join()`); small != "" {
		t.Errorf("there are buttons that a thumb misses: %s", small)
	}
	if y := value[float64](p, `document.querySelector(".btn--primary").getBoundingClientRect().bottom`); y > 667 {
		t.Errorf("the button ends at %.0f px, below the screen", y)
	}
	if got := value[string](p, `document.querySelector(".btn--primary").textContent.trim()`); got != "It is here now: Family house" {
		t.Errorf("the button says %q", got)
	}
	if one, err := tapes.Tape(t.Context(), "T001"); err != nil || one.Place != "home" || one.Trip != 1 {
		t.Errorf("before the click, the tape is %+v, %v", one, err)
	}
	p.click(".btn--primary")
	p.do("wait for the confirmation", chromedp.WaitVisible(chromedp.CSS(".box--ok")))
	if got := value[string](p, `document.querySelector(".box--ok").textContent`); !strings.Contains(got, "T001 is at Family house") {
		t.Errorf("the page says %q", got)
	}
	if one, err := tapes.Tape(t.Context(), "T001"); err != nil || one.Place != "family-house" || one.Trip != 0 {
		t.Errorf("after the click, the tape is %+v, %v", one, err)
	}
	p.run(`location.reload()`)
	p.do("wait for the page", chromedp.WaitVisible(chromedp.CSS(".tape-case")))
	if n := len(pages.all("POST " + routes.TapeArrive("T001"))); n != 1 {
		t.Errorf("the tape has arrived %d times", n)
	}
}
