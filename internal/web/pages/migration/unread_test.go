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
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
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
	for _, want := range []string{"1 file is left only on T0-ps4", "It could not be read there the last time", `hx-action="` + routes.TapeCheck("T0-ps4") + `"`, `hx-target="#migration-changed"`, "Add a check to the queue"} {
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

// left is an app in which a move leaves files behind on a damaged older copy.
type left struct {
	App
	move  func(*app.MoveProgress)
	asked int
}

func (l *left) LeftByMove(context.Context, string, tape.Generation) ([]rebuilding.Unread, error) {
	l.asked++
	return []rebuilding.Unread{{Tape: library.Tape{ID: "T001", Unlisted: true}, Files: 3, Unknown: true}, {Tape: library.Tape{ID: "T002", Unlisted: true}, Job: 58, Unknown: true}}, nil
}

func (l *left) MigrationMove(ctx context.Context, collection string) (app.MoveProgress, error) {
	p, err := l.App.MigrationMove(ctx, collection)
	l.move(&p)
	return p, err
}

// Both pages about a move name the damaged older copies, whose files the move leaves behind.
func TestLeftBehind(t *testing.T) {
	h := handler(fixture.Migration)
	h.app = &left{App: h.app}
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.Tapes)).ServeHTTP(rec, httptest.NewRequest("GET", routes.MigrationPlan()+"?chosen=1&move=ps4", nil))
	for _, want := range []string{
		"The move leaves 3 files behind on T001, which is marked as damaged", "Nothing else has what is left there. It can have files that the catalog does not know.",
		"it counts again, and the move takes these files along", `hx-action="` + routes.TapeCheck("T001") + `"`,
		"The move does not read T002, which is marked as damaged", "Job #58 needs T002 now.",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the page with the new tapes does not have %q:\n%s", want, rec.Body)
		}
	}
	for _, done := range []bool{false, true} {
		if text := copy.MoveLeavesNote("T001", true, true, done, true); !strings.Contains(text, "it never counts again") || strings.Contains(text, "the move takes these") || strings.Contains(text, "Mount the tape") {
			t.Errorf("about a tape without an end of data, the page says %q", text)
		}
	}
	for name, tt := range map[string]struct {
		move  func(*app.MoveProgress)
		asked int
		says  string
	}{
		"not begun": {func(p *app.MoveProgress) { p.Job, p.ReplacedAt = nil, nil }, 1, "the move takes these files along"},
		"under way": {func(p *app.MoveProgress) { p.ReplacedAt = nil; working(job.Running, job.StepWrite, nil)(p) }, 0, ""},
		"checked":   {func(p *app.MoveProgress) { p.ReplacedAt = nil }, 1, "Restore what only it has, to a folder of a collection"},
		"replaced":  {func(p *app.MoveProgress) { p.ReplacedAt = new(golden.Now) }, 0, ""},
	} {
		a := &left{App: handler(fixture.Migration).app, move: tt.move}
		h.app = a
		c, err := h.loadMove(t.Context(), "ps5")
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := c.Render(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
		// Only the button at the end asks about them, and sends what the page has named.
		if asks := strings.Contains(b.String(), `/replace?left=3&amp;unknown=true"`) && strings.Contains(b.String(), "3 files are only on T001 and stay behind there"); asks != (name == "checked") {
			t.Errorf("%s: the button asks: %t\n%s", name, asks, b.String())
		}
		if name != "under way" && name != "replaced" && !strings.Contains(b.String(), `href="`+routes.TapeLostFiles("T001")+`"`) {
			t.Errorf("%s: no link leads to the list of the files", name)
		}
		if is := strings.Contains(b.String(), "The move leaves 3 files behind on T001"); a.asked != tt.asked || is != (tt.asked > 0) || !strings.Contains(b.String(), tt.says) {
			t.Errorf("%s: it was asked %d times, and says it: %t\n%s", name, a.asked, is, b.String())
		}
	}
}

// The question of the button Replace names what the new tapes lack and what stays behind, and asks once.
func TestReplaceAsksAboutWhatIsLeft(t *testing.T) {
	const lacks, all = "2 files are missing on the new tapes, because nobody had them. ", "Replace the old tapes all the same?"
	one := rebuilding.Unread{Tape: library.Tape{ID: "T021"}, Files: 1}
	second := rebuilding.Unread{Tape: library.Tape{ID: "T022"}, Unknown: true}
	unknown := rebuilding.Unread{Tape: library.Tape{ID: "T021"}, Unknown: true}
	for name, tt := range map[string]struct {
		missing int
		left    []rebuilding.Unread
		confirm string
		url     string
	}{
		"nothing":            {url: routes.JobReplace(62)},
		"only what is gone":  {missing: 2, confirm: lacks + all, url: routes.JobReplace(62)},
		"a file":             {left: []rebuilding.Unread{one}, confirm: "1 file is only on T021 and stays behind there, because a move does not read an older copy that is marked as damaged. " + all, url: routes.JobReplaceLeaving(62, true, 1, false)},
		"nobody knows which": {left: []rebuilding.Unread{unknown}, confirm: "Nobody knows everything that is on T021, and the move did not read it. " + all, url: routes.JobReplaceLeaving(62, true, 0, true)},
		"everything": {missing: 2, left: []rebuilding.Unread{one, second}, url: routes.JobReplaceLeaving(62, true, 1, true),
			confirm: lacks + "1 file is only on T021 and stays behind there, because a move does not read an older copy that is marked as damaged. Nobody knows everything that is on T022, and the move did not read it. " + all},
	} {
		vm := newMove(moving(t, func(p *app.MoveProgress) {
			if tt.missing > 0 {
				p.Missing = []app.Unreadable{{Tape: "T012", Files: tt.missing}}
			}
		}), nil, true, golden.Now)
		vm.leaves(tt.left, 62, true, true)
		if b := vm.Library.Replace; b.Confirm != tt.confirm || b.URL != tt.url || (b.Name == "missing") != (tt.missing > 0) {
			t.Errorf("%s: the button is %+v", name, b)
		}
		if name == "everything" {
			golden.Check(t, "move-left-behind", Move(vm))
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
