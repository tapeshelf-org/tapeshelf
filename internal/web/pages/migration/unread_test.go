package migration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// unread is an app in which each collection has a file only where the last check could not read it.
type unread struct {
	App
	asked string
}

func (u *unread) UnreadForMove(_ context.Context, collection string, to tape.Generation) ([]rebuilding.Unread, error) {
	u.asked += collection + " to " + to.Printed() + " "
	return []rebuilding.Unread{{Tape: library.Tape{ID: "T0-" + collection}, Files: 1}}, nil
}

// The page with the new tapes names the tapes that somebody should check first, for the collections that are
// chosen and not under way.
func TestUnread(t *testing.T) {
	h := handler(fixture.Migration)
	a := &unread{App: h.app}
	h.app = a
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.Tapes)).ServeHTTP(rec, httptest.NewRequest("GET", routes.MigrationPlan()+"?chosen=1&generation=8&move=ps4", nil))
	body := rec.Body.String()
	for _, want := range []string{"1 file is left only on T0-ps4", "It could not be read there the last time", `hx-action="` + routes.TapeCheck("T0-ps4") + `"`, `hx-target="#migration-changed"`, "Check now"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not have %q:\n%s", want, body)
		}
	}
	if a.asked != "ps4 to LTO-8 " {
		t.Errorf("the page asks for %q, want only what is chosen, to the generation of the plan", a.asked)
	}

	d := of(t, fixture.Migration, "")
	d.unread = []rebuilding.Unread{{Tape: library.Tape{ID: "T003"}, Files: 2}, {Tape: library.Tape{ID: "T004"}, Files: 1, Job: 58}}
	vm := newTapes(d).Form
	if len(vm.Unread) != 2 || vm.Unread[1].Check.Label != "" || vm.Unread[1].See.Href != routes.Jobs() || !strings.HasSuffix(vm.Unread[1].Text, "Job #58 needs T004 now. This page changes when the job knows more.") {
		t.Errorf("the page says %+v", vm.Unread)
	}
	golden.Check(t, "tapes-unread", TapesForm(vm))
}

// Nothing is moved from a tape of which nobody knows everything, so the page has no button for it, only the one
// that checks the tape.
func TestUnlisted(t *testing.T) {
	for _, chosen := range []bool{true, false} {
		d := of(t, fixture.Migration, "")
		i := slices.IndexFunc(d.plan.Moves, func(m app.Move) bool { return m.Chosen && !m.Begun() })
		m := &d.plan.Moves[i]
		if start := newTapes(d).Footer.Do; start.URL != routes.MigrationStart(m.Collection) {
			t.Fatalf("without such a tape, the button is %+v", start)
		}
		m.Unlisted, m.Chosen = m.Old[:1], chosen
		id := m.Old[0].ID
		vm := newTapes(d)
		if !chosen {
			if len(vm.Form.Unread) != 0 {
				t.Errorf("the page speaks of a collection that nobody moves: %+v", vm.Form.Unread)
			}
			continue
		}
		if len(vm.Form.Unread) != 1 || vm.Form.Unread[0].Title != "Nobody knows everything that is on "+id || vm.Form.Unread[0].Check.URL != routes.TapeCheck(id) || vm.Footer.Do.Label != "" {
			t.Errorf("the page says %+v, with the button %+v", vm.Form.Unread, vm.Footer.Do)
		}
	}
}

// Nobody can do anything before a job that has begun.
func TestUnreadUnderWay(t *testing.T) {
	h := handler(fixture.Migration)
	a := &underWay{unread: unread{App: h.app}, move: moving(t, working(job.Running, job.StepWrite, nil))}
	h.app = a
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.Tapes)).ServeHTTP(rec, httptest.NewRequest("GET", routes.MigrationPlan()+"?chosen=1&move=ps5", nil))
	if rec.Code != http.StatusOK || a.asked != "" {
		t.Errorf("status %d, and it asks for %q", rec.Code, a.asked)
	}
}

type underWay struct {
	unread
	move app.MoveProgress
}

func (u *underWay) MigrationPlan(ctx context.Context, r app.MigrationRequest) (app.MigrationPlan, error) {
	p, err := u.App.MigrationPlan(ctx, r)
	for i, m := range p.Moves {
		if m.Collection == u.move.Collection {
			p.Moves[i] = u.move.Move
		}
	}
	return p, err
}
