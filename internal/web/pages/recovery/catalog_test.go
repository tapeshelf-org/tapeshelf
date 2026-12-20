package recovery

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// recovered returns the recovery of a scenario, with changes.
func recovered(t *testing.T, s fixture.Scenario, change ...func(*progress)) progress {
	t.Helper()
	p, err := catalogHandler(s).load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.Tapes = slices.Clone(p.Tapes)
	for _, c := range change {
		c(&p)
	}
	return p
}

func set(tape string, state app.RecoveredState) func(*progress) {
	return func(p *progress) {
		for i := range p.Tapes {
			if p.Tapes[i].ID == tape {
				p.Tapes[i].State = state
			}
		}
	}
}

func matched(p *progress) {
	p.Match, p.Matched = app.MatchDone, catalog.Amount{Files: 486_310, Bytes: 11_200_000_000_000}
}

func found(kind app.FoundKind) func(*progress) {
	return func(p *progress) { p.Found = &app.FoundCatalog{Kind: kind, Tape: "T004", Name: "PS4 Vol. 2"} }
}

func TestSteps(t *testing.T) {
	tests := []struct {
		name    string
		p       progress
		states  string // of the four steps
		buttons string
		has     string
		left    string
	}{
		{"mockup", recovered(t, fixture.Everyday), "done current todo todo", "I inserted T008, Skip, T008 is not here", "After that, T009 may have more too.", "Finish: 3 steps left"},
		{"empty drive", recovered(t, fixture.FreshInstall), "current todo todo todo", "", "Insert any tape", "Finish: 4 steps left"},
		{"a tape", recovered(t, fixture.FreshInstall, found(app.FoundUnread)), "current todo todo todo", "Read this tape", "The tape in the drive has one.", "Finish: 4 steps left"},
		{"reads it", recovered(t, fixture.FreshInstall, found(app.FoundUnread), func(p *progress) { p.Job = &job.Job{ID: 1} }), "current todo todo todo", "", "Reading the tape in the drive.", "Finish: 4 steps left"},
		{"waits", recovered(t, fixture.FreshInstall, found(app.FoundUnread), func(p *progress) {
			p.Job = &job.Job{ID: 1, State: job.Waiting, Steps: []job.Step{{Detail: "The tape is worn out."}}}
		}), "current todo todo todo", "", "The tape is worn out.", "Finish: 4 steps left"},
		{"problem", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), func(p *progress) { p.Match, p.Problem = app.MatchWaits, "The disk is full." }), "done done current todo", "", "The disk is full.", "Finish: 2 steps left"},
		{"reads the next", recovered(t, fixture.Everyday, func(p *progress) { p.Job = &job.Job{ID: 1} }), "done current todo todo", "", "Reading the tape in the drive.", "Finish: 3 steps left"},
		{"in another order", recovered(t, fixture.Everyday, found(app.FoundUnread)), "done current todo todo", "Read this tape, Skip, T008 is not here", "T004 is in the drive and was not read yet.", "Finish: 3 steps left"},
		{"skipped", recovered(t, fixture.Everyday, set("T008", app.RecoveredSkipped)), "done current todo todo", "I inserted T009, Skip, T009 is not here", "You go on without T008, so the catalog does not have what was written to it after Dec 12.", "Finish: 3 steps left"},
		{"away", recovered(t, fixture.Everyday, set("T008", app.RecoveredKnown), set("T009", app.RecoveredKnown), set("T101", app.RecoveredWanted)), "done current todo todo", "I inserted T101, Skip, T101 is not here", "It was last seen at Family house.", "Finish: 3 steps left"},
		{"damaged", recovered(t, fixture.Everyday, set("T008", app.RecoveredDamaged), set("T009", app.RecoveredSkipped), func(p *progress) { p.Match = app.MatchRunning }), "done done current todo", "", "You go on without T009, T008, so the catalog does not have what was written to them", "Finish: 2 steps left"},
		{"all read", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched), "done done done current", "", "On your NAS and in the catalog: 486,310 files, 11.2 TB.", ""},
	}
	for _, tt := range tests {
		vm, finish := newSteps(tt.p, golden.Now), newFinish(tt.p)
		name := strings.ReplaceAll(tt.name, " ", "-")
		golden.Check(t, "steps-"+name, Steps(vm))
		golden.Check(t, "tapes-"+name, Tapes(newTapes(tt.p, golden.Now)))
		var states, buttons, texts []string
		for i, s := range vm.Steps {
			states = append(states, map[ui.StepState]string{ui.StepDone: "done", ui.StepCurrent: "current", ui.StepTodo: "todo"}[s.State])
			texts = append(texts, s.Texts...)
			for _, a := range s.Actions {
				buttons = append(buttons, a.Label)
			}
			if len(s.Actions) > 0 && s.State != ui.StepCurrent {
				t.Errorf("%s: step %d has buttons and is not the current one", tt.name, i+1)
			}
		}
		if strings.Join(states, " ") != tt.states || strings.Join(buttons, ", ") != tt.buttons || !strings.Contains(strings.Join(texts, " "), tt.has) || finish.Left != tt.left {
			t.Errorf("%s: %v, buttons %q, %q, texts %q", tt.name, states, buttons, finish.Left, texts)
		}
	}
	golden.Check(t, "finish-done", Finish(newFinish(recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched))))
}

func TestDrive(t *testing.T) {
	tests := []struct {
		name       string
		p          progress
		title, has string
	}{
		{"mockup", recovered(t, fixture.Everyday), "T007 · Retro Games Vol. 1", ""},
		{"unread", recovered(t, fixture.FreshInstall, found(app.FoundUnread)), "T004 · PS4 Vol. 2", ""},
		{"foreign", recovered(t, fixture.Everyday, func(p *progress) { p.Found = &app.FoundCatalog{Kind: app.FoundForeign} }), "A tape without a name", "Nothing on it was changed."},
		{"other", recovered(t, fixture.Migration), "T003 · Scans Vol. 2", "Nothing was read from it into this catalog."},
		{"damaged", recovered(t, fixture.FreshInstall, found(app.FoundDamaged)), "T004 · PS4 Vol. 2", "That says nothing about your files"},
		{"damaged later", recovered(t, fixture.Everyday, found(app.FoundDamaged)), "T004 · PS4 Vol. 2", "What was read from other tapes stays."},
		{"newer version", recovered(t, fixture.Everyday, found(app.FoundNewer)), "T004 · PS4 Vol. 2", "Update tapeshelf"},
		{"blank", recovered(t, fixture.Everyday, found(app.FoundBlank)), "A blank tape", "Insert another tape."},
		{"older", recovered(t, fixture.Everyday, found(app.FoundRead), func(p *progress) { p.Found.Copy = &app.CatalogCopy{Tape: "T004"} }), "T004 · PS4 Vol. 2", "so T007 counts"},
		{"empty", recovered(t, fixture.FreshInstall), "The drive is empty", "Insert a tape."},
		{"no drive", recovered(t, fixture.Everyday, func(p *progress) { p.Drives = nil }), "No drive was found", "Connect it"},
	}
	for _, tt := range tests {
		vm := newDrive(tt.p, golden.Now)
		golden.Check(t, "drive-"+strings.ReplaceAll(tt.name, " ", "-"), Drive(vm))
		if vm.Name != tt.title || !strings.Contains(vm.Text, tt.has) || (tt.has == "") != (vm.Text == "") {
			t.Errorf("%s: %q, %q", tt.name, vm.Name, vm.Text)
		}
	}
}

// intact is an application that has its catalog.
type intact struct{ *fixture.App }

func (intact) CatalogRecovery(context.Context) (app.CatalogRecovery, error) {
	return app.CatalogRecovery{}, nil
}

func TestNotNeeded(t *testing.T) {
	h := catalogHandler(fixture.Everyday)
	h.app = intact{fixture.Open(fixture.Everyday)}
	if body := checkPage(t, "page-catalog-not-needed", send(h.Page, "GET", "/recovery", "", "")); strings.Contains(body, "FRESH") || strings.Contains(body, `id="recovery-`) {
		t.Error("a household with a catalog can start a fresh one")
	}
}

// asked is an application that does what the buttons say, or refuses it.
type asked struct {
	*fixture.App
	calls []string
	err   error
}

func (a *asked) StartCatalogRebuild(context.Context) (*job.Job, error) {
	a.calls = append(a.calls, "read")
	return &job.Job{ID: 1}, a.err
}

func (a *asked) SkipRecoveryTape(_ context.Context, number string) (app.CatalogRecovery, error) {
	a.calls = append(a.calls, "skip "+number)
	return app.CatalogRecovery{}, a.err
}

func (a *asked) StartFresh(_ context.Context, confirm string) (app.CatalogRecovery, error) {
	a.calls = append(a.calls, "fresh "+confirm)
	return app.CatalogRecovery{}, a.err
}

func TestCatalogActions(t *testing.T) {
	a := &asked{App: fixture.Open(fixture.Everyday)}
	h := catalogHandler(fixture.Everyday)
	h.app = a
	actions := []struct {
		do   http.HandlerFunc
		url  string
		form string
		to   string
	}{
		{h.ReadTape, routes.RecoveryReadTape(), "", ""},
		{h.SkipTape, routes.RecoverySkipTape(), "tape=T008", ""},
		{h.StartFresh, routes.RecoveryStartFresh(), "confirm=FRESH", routes.Setup()},
	}
	for _, one := range actions {
		rec := send(one.do, "POST", one.url, "", one.form)
		if to := rec.Header().Get("HX-Redirect"); rec.Code != http.StatusOK || to != one.to {
			t.Errorf("POST %s: %d, leads to %q, want %q", one.url, rec.Code, to, one.to)
		}
	}
	a.err = fault.New(fault.Conflict, "The tape is stuck.")
	for _, one := range actions {
		rec := send(one.do, "POST", one.url, "", one.form)
		if !strings.Contains(rec.Body.String(), "The tape is stuck.") || rec.Header().Get("HX-Redirect") != "" {
			t.Errorf("POST %s: the page does not say why it was refused: %d %s", one.url, rec.Code, rec.Body)
		}
	}
	if got := strings.Join(a.calls, ", "); got != "read, skip T008, fresh FRESH, read, skip T008, fresh FRESH" {
		t.Errorf("the application was asked for %s", got)
	}
}

// Every fragment has the id under which the server sends it again.
func TestFragmentIDs(t *testing.T) {
	p := recovered(t, fixture.Everyday)
	for id, c := range map[string]templ.Component{
		stepsID: Steps(newSteps(p, golden.Now)), tapesID: Tapes(newTapes(p, golden.Now)), driveID: Drive(newDrive(p, golden.Now)), finishID: Finish(newFinish(p)),
	} {
		var b strings.Builder
		if err := c.Render(t.Context(), &b); err != nil || !strings.HasPrefix(b.String(), fmt.Sprintf("<section id=%q", id)) {
			t.Errorf("%s: %v, %.80s", id, err, b.String())
		}
	}
	// The order does not depend on the list, only on when the tapes were written.
	slices.Reverse(p.Tapes)
	if next := p.with(app.RecoveredWanted)[0]; next.ID != "T008" {
		t.Errorf("the next tape is %s", next.ID)
	}
	later := golden.Now.Add(time.Hour)
	set("T009", app.RecoveredWanted)(&p)
	for i := range p.Tapes {
		if p.Tapes[i].ID == "T009" {
			p.Tapes[i].WrittenAt = &later
		}
	}
	if next := p.with(app.RecoveredWanted)[0]; next.ID != "T009" {
		t.Errorf("the next tape is %s, and T009 is newer", next.ID)
	}
}
