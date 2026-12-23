package browser

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// oldTapes is the sample data after somebody has moved T003 to T005.
type oldTapes struct {
	*fixture.App
	bus  *events.Bus
	mu   sync.Mutex
	lost int64 // files that only T003 has
	gone bool  // nobody needs T003
	// unlisted means that the catalog may lack files of it.
	unlisted bool
}

func (a *oldTapes) Tapes(ctx context.Context) ([]library.Tape, error) {
	all, err := a.App.Tapes(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range all {
		if all[i].ID != "T003" {
			continue
		}
		all[i].Condition, all[i].State, all[i].ReplacedBy, all[i].NextCheckAt = library.Replaced, library.State(library.Replaced), "T005", nil
		all[i].Unlisted = a.unlisted
		if a.gone {
			all[i].Condition, all[i].State = library.Retired, library.State(library.Retired)
		}
	}
	return all, err
}

func (a *oldTapes) MayGiveUp(ctx context.Context, id string) (library.GivingUp, error) {
	all, err := a.Tapes(ctx)
	for _, t := range all {
		if t.ID == id && t.Superseded() {
			return library.GivingUp{Tape: t, Newer: "T005"}, err
		} else if t.ID == id {
			return library.GivingUp{Tape: t, Refused: library.NotOld}, err
		}
	}
	return library.GivingUp{}, err
}

func (a *oldTapes) BeforeGivingUp(ctx context.Context, id string) (app.GivingUp, error) {
	g, err := a.MayGiveUp(ctx, id)
	a.mu.Lock()
	defer a.mu.Unlock()
	amount := func(n int64) catalog.Amount { return catalog.Amount{Files: n, Bytes: n * 2e7} }
	g.Elsewhere = catalog.Elsewhere{Files: amount(24204), OnNAS: amount(24204 - a.lost), Nowhere: amount(a.lost)}
	return app.GivingUp{GivingUp: g, ScannedAt: new(fixture.Now.Add(-6 * time.Hour))}, err
}

func (a *oldTapes) GiveUpTape(_ context.Context, id string, missing, _ int64) (library.Tape, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if missing != a.lost {
		return library.Tape{}, fault.New(fault.Conflict, "There are more files that only %s has.", id)
	}
	a.gone = true
	a.bus.Publish(events.TapeUpdated{Tape: id})
	return library.Tape{}, nil
}

// The button "Nobody needs it" asks first, says it when files have gone from the NAS since, and asks once more
// before it gives them up. Then the page of the tape has no such button.
func TestNobodyNeedsATape(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	a := &oldTapes{App: fixture.Open(fixture.Everyday), bus: events.New()}
	now := func() time.Time { return fixture.Now }
	rd := render.New(log)
	live := sse.New(rd, a, eventstream.New(a.bus, a.StillAllowed))
	h := tapes.New(rd, live, a, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tapes", h.Page)
	mux.HandleFunc("GET /tapes/{id}/give-up", h.AskGiveUp)
	mux.HandleFunc("POST /tapes/{id}/give-up", h.GiveUp)
	mux.HandleFunc("GET /events", live.Events)
	mux.HandleFunc("GET /frag/{name}", live.ServeFragment)
	mux.Handle("/", web.DemoRoutes(log, web.Demo{App: a.App, Now: now, Refusal: fixture.Refused()}))
	server := serve(t, behindGate(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tapeshelf", "1") // without it, app.js takes this for a proxy
		mux.ServeHTTP(w, r)
	})))

	page := routes.TapesWith(routes.TapesView{Tape: "T003"})
	const (
		dialog = "#tapes-dialog"
		opener = `.tapes-one a[aria-haspopup="dialog"]`
		yes    = `#tapes-question-T003 .btn--solid`
	)
	p := open(t, server+page)
	p.click(opener)
	p.waitUntil("the question is there", shows(dialog, "Without T003, you still have everything that is on it: 24,204 files."))
	for _, width := range []int{390, 1300} {
		p.widen(width)
		if wide := value[string](p, tooWide); wide != "" {
			t.Errorf("at %d px, the page is too wide: %s", width, wide)
		}
	}
	p.press(kb.Escape)
	p.waitUntil("the dialog is gone", `!document.querySelector("`+dialog+`") && document.activeElement?.matches('`+opener+`')`)

	// Files go from the NAS while somebody reads the question.
	p.click(opener)
	p.waitUntil("the question is there again", shows(dialog, "24,204 files."))
	a.mu.Lock()
	a.lost = 3
	a.mu.Unlock()
	p.expect("/tapes/T003/give-up: status 409")
	p.click(yes)
	p.waitUntil("the question has the new number", shows(dialog, "There are more files that only T003 has.")+` && `+shows(yes, "Give up 3 files"))

	asked := make(chan string, 1)
	p.tab.OnDialog(func(question string) bool { asked <- question; return true })
	p.click(yes)
	if question := <-asked; !strings.Contains(question, "3 files that nothing else has") {
		t.Errorf("the last question is %q", question)
	}
	p.waitUntil("the tape is retired", `!document.querySelector("`+dialog+`") && !document.querySelector('`+opener+`') && `+shows(".tapes-one", "Nobody needs this tape any more."))

	// The address of the question by itself.
	a.mu.Lock()
	a.gone = false
	a.mu.Unlock()
	p = open(t, server+routes.TapeGiveUp("T003"))
	p.waitUntil("the page opens with the question", shows(dialog, "3 of the 24,204 files on T003 exist nowhere else."))
	p.click(dialog + " .dialog-head [data-close]")
	p.waitUntil("the address is that of the page", `location.pathname + location.search === "`+page+`"`)

	// Nobody knows everything that is on it.
	a.mu.Lock()
	a.unlisted = true
	a.mu.Unlock()
	p = open(t, server+routes.Tapes())
	p.waitUntil("the list says it", shows("#tapes-list-row-T003", "May have more files"))
	p.widen(390)
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the list is too wide: %s", wide)
	}
	p = open(t, server+page)
	p.waitUntil("the list and the details say it", shows("#tapes-list-row-T003", "May have more files")+" && "+shows(".tapes-one", "Nobody knows everything that is on T003"))
	p.click(opener)
	p.waitUntil("the question says it too", shows(dialog, "T003 can have files that the catalog does not know"))
	for _, width := range []int{390, 1300} {
		p.widen(width)
		if wide := value[string](p, tooWide); wide != "" {
			t.Errorf("at %d px, the page is too wide: %s", width, wide)
		}
	}
}
