package tapes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func amount(files int64) catalog.Amount { return catalog.Amount{Files: files, Bytes: files * 1e6} }

// oldTape is T003, which T005 has replaced, with 100 files, all of them on the NAS.
func oldTape() app.GivingUp {
	scanned := time.Date(2026, 12, 18, 3, 12, 0, 0, now.Location())
	return app.GivingUp{ScannedAt: &scanned, GivingUp: library.GivingUp{
		Tape:      library.Tape{ID: "T003", Name: "Photos Vol. 1", Collection: "photos", Copy: 1, Condition: library.Replaced, Version: 4},
		Newer:     "T005",
		Elsewhere: catalog.Elsewhere{Files: amount(100), OnNAS: amount(100)},
	}}
}

func TestQuestion(t *testing.T) {
	photos := collection.Collection{ID: "photos", Name: "Photos", Copies: 1}
	for name, tt := range map[string]struct {
		change  func(*app.GivingUp)
		copies  int
		kind    ui.BoxKind
		title   string
		label   string // of the button
		confirm string // a part of the second question
		missing string
	}{
		"question-safe": {func(*app.GivingUp) {}, 1, ui.BoxOk, "Without T003, you still have everything that is on it: 100 files.", "Nobody needs it", "", "0"},
		"question-loses": {func(g *app.GivingUp) {
			g.Tape.Condition, g.Tape.PartOf, g.Tape.Copy = library.OK, "T005", 2
			g.Elsewhere.OnNAS, g.Elsewhere.OnTapes, g.Elsewhere.Nowhere = amount(80), amount(17), amount(3)
		}, 2, ui.BoxBad, "3 of the 100 files on T003 exist nowhere else.", "Give up 3 files", "with it 3 files that nothing else has", "3"},
		"question-damaged": {func(g *app.GivingUp) {
			g.Tape.Condition, g.Tape.PartOf, g.Tape.Copy = library.Damaged, "T005", 2
		}, 2, ui.BoxOk, "Without T003, you still have everything that is on it: 100 files.", "Nobody needs it", "", "0"},
		"question-loses-one": {func(g *app.GivingUp) {
			g.Elsewhere.OnNAS, g.Elsewhere.Nowhere = amount(99), amount(1)
		}, 1, ui.BoxBad, "1 of the 100 files on T003 exists nowhere else.", "Give up 1 file", "with it 1 file that", "1"},
		"question-loses-all": {func(g *app.GivingUp) {
			g.Elsewhere.OnNAS, g.Elsewhere.Nowhere = amount(0), amount(100)
		}, 1, ui.BoxBad, "Nothing else has what is on T003: 100 files.", "Give up 100 files", "with it 100 files that", "100"},
		"question-doubts": {func(g *app.GivingUp) {
			g.Elsewhere.OnNAS, g.Elsewhere.OnTapes = amount(90), amount(10)
			g.ScannedAt, g.NotSeen = nil, []string{"/storage/photos/2019"}
			g.Others = []library.OtherTape{{Tape: library.Tape{ID: "T005", Suspect: true}}}
		}, 1, ui.BoxWarn, "As far as tapeshelf knows, everything on T003 also exists somewhere else: 100 files.", "Nobody needs it", "", "0"},
		"question-unknown": {func(g *app.GivingUp) {
			g.Elsewhere = catalog.Elsewhere{}
			g.Tape.Usage.Capacity, g.Tape.Usage.Free = 1000, 400
		}, 1, ui.BoxBad, "Nobody knows what is on T003", "Nobody needs it", "although nobody knows", "0"},
		"question-unlisted": {func(g *app.GivingUp) { g.Tape.Unlisted = true },
			1, ui.BoxBad, "Nobody knows everything that is on T003", "Nobody needs it", "Give up T003, although nobody knows everything that is on it?", "0"},
		"question-unlisted-loses": {func(g *app.GivingUp) {
			g.Tape.Condition, g.Tape.PartOf, g.Tape.Unlisted = library.OK, "T005", true
			g.Elsewhere.OnNAS, g.Elsewhere.Nowhere = amount(97), amount(3)
		}, 1, ui.BoxBad, "3 of the 100 files on T003 exist nowhere else.", "Give up 3 files", "with it 3 files that nothing else has, although nobody knows everything", "3"},
	} {
		t.Run(name, func(t *testing.T) {
			g, c := oldTape(), photos
			c.Copies = tt.copies
			tt.change(&g)
			vm := newQuestion(g, c, now)
			if vm.Kind != tt.kind || vm.Title != tt.title {
				t.Errorf("the box is %s %q, want %s %q", vm.Kind, vm.Title, tt.kind, tt.title)
			}
			yes := vm.Yes
			if yes.Label != tt.label || yes.Name != "missing" || yes.Value != tt.missing || yes.Version != 4 {
				t.Errorf("the button is %+v", yes)
			}
			if (yes.Confirm == "") != (tt.confirm == "") || !strings.Contains(yes.Confirm, tt.confirm) {
				t.Errorf("the second question is %q, want %q", yes.Confirm, tt.confirm)
			}
			if tt.missing != "0" != (vm.Files.Href == routes.TapeLostFiles("T003")) {
				t.Errorf("the list of files is %+v", vm.Files)
			}
			golden.Check(t, name, Question(vm))
		})
	}
}

func TestWhyNobodyCanGiveUpATape(t *testing.T) {
	for why, want := range map[library.NotGivenUp]string{
		library.AllThatIsLeft:     "No newer tape with Photos Vol. 1 counts any more, so T003 may be all that is left.",
		library.HasSnapshots:      "T003 has snapshots that are on no other tape that counts",
		library.NeededByJob:       "Job #57 needs T003.",
		library.NeededBySnapshots: "The snapshots on T004 and T005 need files that are on T003, so nobody can give it up.",
	} {
		g := oldTape()
		g.Refused, g.Job, g.For = why, 57, []string{"T004", "T005"}
		button, question := newGiveUp(g.GivingUp), newQuestion(g, collection.Collection{}, now)
		if button.Button.URL != "" || !strings.HasPrefix(button.Why, want) {
			t.Errorf("%s: the page has %+v", why, button)
		}
		if question.Yes.URL != "" || question.Why != button.Why || (question.Link.Href != "") != (why == library.NeededByJob) {
			t.Errorf("%s: the question is %+v", why, question)
		}
	}
	g := oldTape()
	if vm := newGiveUp(g.GivingUp); vm.Why != "" || vm.Button.URL != routes.TapeGiveUp("T003") {
		t.Errorf("an old tape has %+v", vm)
	}
	g.Refused = library.NotOld
	if vm := newGiveUp(g.GivingUp); vm.Why != "" || vm.Button.URL != "" {
		t.Errorf("a tape that is not old has %+v", vm)
	}
}

// giver is the sample data with an old tape.
type giver struct {
	*recorder
	g app.GivingUp
}

func (a *giver) MayGiveUp(_ context.Context, id string) (library.GivingUp, error) {
	if id != a.g.Tape.ID {
		return library.GivingUp{Tape: library.Tape{ID: id}, Refused: library.NotOld}, nil
	}
	return a.g.GivingUp, nil
}

func (a *giver) BeforeGivingUp(context.Context, string) (app.GivingUp, error) { return a.g, nil }

func (a *giver) GiveUpTape(_ context.Context, id string, missing, version int64) (library.Tape, error) {
	a.did = append(a.did, fmt.Sprintf("give up %s missing=%d version=%d", id, missing, version))
	return library.Tape{}, a.err
}

func (a *giver) RetireTape(_ context.Context, id string, d library.Disposition, known library.Discarded) (library.Tape, error) {
	a.did = append(a.did, fmt.Sprintf("%s %s version=%d", d, id, known.Version))
	return library.Tape{}, a.err
}

func newGiver(t *testing.T) (*giver, *Handler) {
	a := &giver{newRecorder(fixture.Everyday), oldTape()}
	d := everyday(t)
	gone(d, "T003", library.Replaced)
	d.change("T003", func(t *library.Tape) { t.ReplacedBy = "T005" })
	a.tapes = d.tapes
	h := a.handler()
	h.app = a
	return a, h
}

func TestDialogToGiveUpATape(t *testing.T) {
	_, h := newGiver(t)
	show := func(target string) string {
		r := httptest.NewRequest("GET", routes.TapeGiveUp("T003"), nil)
		r.SetPathValue("id", "T003")
		if target != "" {
			r.Header.Set("HX-Request", "true")
			r.Header.Set("HX-Target", target)
		}
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(h.AskGiveUp)).ServeHTTP(rec, r)
		return rec.Body.String()
	}
	dialog, page := show("div#"+placeID), show("")
	for _, body := range []string{dialog, page} {
		if strings.Count(body, "<dialog") != 1 || !strings.Contains(body, "Does nobody need T003 any more?") || !strings.Contains(body, `id="tapes-question-T003"`) {
			t.Errorf("no question in\n%s", body)
		}
	}
	if strings.Contains(dialog, "<html") || !strings.Contains(page, "<html") || !strings.Contains(page, `id="tapes-panel-T003"`) {
		t.Error("the button gets a page, or the address no page with the tape")
	}
	if body := get(h, routes.TapesView{Tape: "T003"}).Body.String(); strings.Contains(body, "<dialog") || !strings.Contains(body, `hx-get="/tapes/T003/give-up"`) {
		t.Error("the page of the tape has a dialog, or no button")
	}
	if body := get(h, routes.TapesView{Tape: "T007"}).Body.String(); strings.Contains(body, `/give-up"`) {
		t.Error("a tape that is not old has the button")
	}
}

func TestGiveUp(t *testing.T) {
	a, h := newGiver(t)
	send := func(address string, handler http.HandlerFunc, form url.Values, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", address, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Target", target)
		r.SetPathValue("id", "T003")
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, handler).ServeHTTP(rec, r)
		return rec
	}
	const question = "section#tapes-question-T003"
	discard := func(form url.Values) *httptest.ResponseRecorder {
		return send(routes.TapeGiveUp("T003"), h.GiveUp, form, question)
	}
	if rec := discard(url.Values{"missing": {"3"}, "version": {"4"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="tapes-question-T003"`) {
		t.Errorf("the answer is %d %s", rec.Code, rec.Body)
	}
	// Whatever is missing is never taken as "nobody has to compare it".
	discard(url.Values{})
	discard(url.Values{"missing": {"x"}, "version": {"0"}})
	send(routes.TapeRetire("T003"), h.Retire, url.Values{"disposition": {"later"}, "version": {"4"}}, question)
	want := []string{"give up T003 missing=3 version=4", "give up T003 missing=-1 version=-1", "give up T003 missing=-1 version=-1", "later T003 version=4"}
	if !slices.Equal(a.did, want) {
		t.Errorf("app was told %q, want %q", a.did, want)
	}

	// The number has changed: the question comes back with the new one.
	a.g.Elsewhere.OnNAS, a.g.Elsewhere.Nowhere = amount(93), amount(7)
	a.err = fault.New(fault.Conflict, "Files on T003 that are nowhere else: 7.")
	rec := discard(url.Values{"missing": {"3"}, "version": {"4"}})
	if body := rec.Body.String(); rec.Code != 409 || !strings.Contains(body, "nowhere else: 7.") || !strings.Contains(body, "7 of the 100 files on T003 exist nowhere else.") || !strings.Contains(body, "Give up 7 files") {
		t.Errorf("a refusal answers %d %s", rec.Code, body)
	}
}
