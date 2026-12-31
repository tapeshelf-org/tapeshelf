package recovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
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

// oldList says of the damaged tapes that they were read, and that their lists are too old.
func oldList(p *progress) {
	for i := range p.Tapes {
		p.Tapes[i].OldList = p.Tapes[i].State == app.RecoveredDamaged
	}
}

func matched(p *progress) {
	p.Ready, p.Match, p.Matched = true, app.MatchDone, catalog.Amount{Files: 486_310, Bytes: 11_200_000_000_000}
	p.Again.Writers = p.Drives
}

func inUse(match app.MatchState) func(*progress) {
	return func(p *progress) {
		matched(p)
		p.Match = match
		p.Scan.Found.Files, p.Scan.Expected = 120_000, 486_310
	}
}

// missed has a folder that is not there, and all that can be set again.
func missed(folders ...string) func(*progress) {
	return func(p *progress) {
		matched(p)
		p.NotFound, p.Waiting = folders, catalog.Amount{Files: 12, Bytes: 34_000_000_000}
		p.Again = app.SetAgain{
			Messages: []app.Messages{{Channel: "ntfy"}, {Channel: "email"}}, Tokens: 1, NoSignIn: true,
			Commands: []collection.Collection{{ID: "projects-docs", Name: "Projects & docs"}}, Photos: []collection.Collection{{ID: "photos", Name: "Photos"}},
		}
	}
}

// onlyLists is a recovery without any copy of the catalog.
func onlyLists(p *progress) {
	matched(p)
	p.Read, p.NoFolder = nil, []collection.Collection{{ID: "films", Name: "Films"}}
	for i := range p.Tapes {
		p.Tapes[i].State = app.RecoveredOlder
	}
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
		{"problem and read", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), found(app.FoundRead), func(p *progress) { p.Match, p.Problem = app.MatchWaits, "Read it again." }), "done done current todo", "Read this tape", "Read it again.", "Finish: 2 steps left"},
		{"reads the next", recovered(t, fixture.Everyday, func(p *progress) { p.Job = &job.Job{ID: 1} }), "done current todo todo", "", "Reading the tape in the drive.", "Finish: 3 steps left"},
		{"in another order", recovered(t, fixture.Everyday, found(app.FoundUnread)), "done current todo todo", "Read this tape, Skip, T008 is not here", "T004 is in the drive and was not read yet.", "Finish: 3 steps left"},
		{"skipped", recovered(t, fixture.Everyday, set("T008", app.RecoveredSkipped)), "done current todo todo", "I inserted T009, Skip, T009 is not here", "You go on without T008, so the catalog does not have what was written to it after Dec 12.", "Finish: 3 steps left"},
		{"away", recovered(t, fixture.Everyday, set("T008", app.RecoveredKnown), set("T009", app.RecoveredKnown), set("T101", app.RecoveredWanted)), "done current todo todo", "I inserted T101, Skip, T101 is not here", "It was last seen at Family house.", "Finish: 3 steps left"},
		{"damaged", recovered(t, fixture.Everyday, set("T008", app.RecoveredDamaged), set("T009", app.RecoveredSkipped), func(p *progress) { p.Match = app.MatchRunning }), "done done current todo", "", "You go on without T009, T008, so the catalog does not have what was written to them", "Finish: 2 steps left"},
		{"comparing", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), inUse(app.MatchRunning)), "done done current todo", "", "120,000 files of about 486,310 so far.", ""},
		{"stopped", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), inUse(app.MatchStopped)), "done done current todo", "Compare now", "nothing goes on tape by itself", ""},
		{"another tape", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched, func(p *progress) {
			p.Found = &app.FoundCatalog{Kind: app.FoundUnread, Tape: "T010"}
		}), "done done done current", "Read this tape", "T010 is in the drive and was not read yet.", ""},
		{"not there", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), missed("/storage/photos")), "done done warned current", "Compare again", "Most files of the catalog are not in /storage/photos.", ""},
		{"nothing there", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), missed("/a", "/b", "/c", "/d", "/e", "/f", "/g")), "done done warned current", "Compare again", "are not in /a, /b, /c, /d, /e and 2 more.", ""},
		{"lists", recovered(t, fixture.Migration, onlyLists), "done done done current", "", "No copy of the catalog has the folders of Films.", ""},
		{"damaged lists", recovered(t, fixture.Migration, onlyLists, set("T001", app.RecoveredDamaged)), "done done done current", "", "The list of the files on T001 is damaged, so the catalog may lack files that are on it.", ""},
		{"old list", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched, set("T001", app.RecoveredDamaged), oldList), "done done done current", "", "T001 has files that are not in its list, and the catalog does not know them.", ""},
		{"all read", recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched), "done done done current", "", "On your NAS and in the catalog: 486,310 files, 11.2 TB.", ""},
	}
	for _, tt := range tests {
		vm, finish := newSteps(tt.p, golden.Now), newFinish(tt.p)
		name := strings.ReplaceAll(tt.name, " ", "-")
		golden.Check(t, "steps-"+name, Steps(vm))
		golden.Check(t, "tapes-"+name, Tapes(newTapes(tt.p, golden.Now)))
		var states, buttons, texts []string
		for i, s := range vm.Steps {
			states = append(states, map[ui.StepState]string{ui.StepDone: "done", ui.StepCurrent: "current", ui.StepTodo: "todo", ui.StepWarned: "warned"}[s.State])
			texts = append(texts, s.Texts...)
			for _, a := range s.Actions {
				buttons = append(buttons, a.Label)
			}
			if len(s.Actions) > 0 && s.State == ui.StepTodo {
				t.Errorf("%s: step %d has buttons and did not begin", tt.name, i+1)
			}
			if i == 3 && (len(s.Settings) > 0) != tt.p.Ready {
				t.Errorf("%s: the last step has the settings %+v", tt.name, s.Settings)
			}
		}
		if strings.Join(states, " ") != tt.states || strings.Join(buttons, ", ") != tt.buttons || !strings.Contains(strings.Join(texts, " "), tt.has) || finish.Left != tt.left {
			t.Errorf("%s: %v, buttons %q, %q, texts %q", tt.name, states, buttons, finish.Left, texts)
		}
	}
	vm := newFinish(recovered(t, fixture.Migration, set("T009", app.RecoveredOlder), matched))
	if vm.Finish.URL != routes.SetupComplete() || vm.Finish.Target != "#"+finishID {
		t.Errorf("the button is %+v", vm.Finish)
	}
	golden.Check(t, "finish-done", Finish(vm))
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
		{"other", recovered(t, fixture.Migration), "T003 · Scans Vol. 2", "or to a catalog that was lost"},
		{"not added", recovered(t, fixture.Everyday, found(app.FoundOther), func(p *progress) { p.Found.Why = "The number T004 belongs to another tape here." }), "T004 · PS4 Vol. 2", "The number T004 belongs to another tape here. Insert another tape."},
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

// settled is an application whose setup has ended.
type settled struct{ *fixture.App }

func (settled) CatalogRecovery(context.Context) (app.CatalogRecovery, error) {
	return after(found(app.FoundUnread)).CatalogRecovery, nil
}

func (settled) StartCatalogRebuild(context.Context) (*job.Job, error) { return &job.Job{ID: 1}, nil }

// after is a catalog in use, with one drive.
func after(changes ...func(*progress)) progress {
	p := progress{}
	p.Adds, p.Drives = true, []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "HU1"}}}
	for _, change := range changes {
		change(&p)
	}
	return p
}

// After the setup, the page has one more thing to do, and its button answers with that part of the page.
func TestAddOnThePage(t *testing.T) {
	h := catalogHandler(fixture.Everyday)
	h.app = settled{fixture.Open(fixture.Everyday)}
	body := checkPage(t, "page-catalog-in-use", send(h.Page, "GET", "/recovery", "", ""))
	if !strings.Contains(body, `<section id="recovery-add"`) || strings.Contains(body, "FRESH") || strings.Contains(body, `id="recovery-steps"`) {
		t.Errorf("the page is %s", body)
	}
	r := httptest.NewRequest("POST", routes.RecoveryReadTape(), nil)
	r.Header.Set("HX-Target", "section#"+addID)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.ReadTape)).ServeHTTP(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<section id="recovery-add"`) {
		t.Errorf("the button answers %d: %s", rec.Code, rec.Body)
	}
}

func TestAdd(t *testing.T) {
	works := func(state job.State, detail string) func(*progress) {
		return func(p *progress) { p.Job = &job.Job{ID: 8, State: state, Steps: []job.Step{{Detail: detail}}} }
	}
	held := func(state job.State) func(*progress) {
		return func(p *progress) { p.Holder = &job.Job{ID: 7, State: state} }
	}
	with := func(change func(*app.FoundCatalog)) func(*progress) { return func(p *progress) { change(p.Found) } }
	new40 := with(func(f *app.FoundCatalog) { f.Added = catalog.Amount{Files: 40, Bytes: 1_100_000_000} })
	why := func(text string) func(*progress) { return with(func(f *app.FoundCatalog) { f.Why = text }) }
	known := with(func(f *app.FoundCatalog) { f.Known = true })
	several := func(p *progress) {
		p.Drives = []drives.Drive{{Loaded: &drives.Loaded{}}, {Loaded: &drives.Loaded{}}}
	}
	for _, tt := range []struct {
		name    string
		p       progress
		pill    string
		has     string // in the text or a note
		button  ui.BtnKind
		pressed bool   // there is a button
		link    string // the only one, or "" for none
	}{
		{"empty", after(), "", "Insert a tape.", "", false, ""},
		{"no drive", after(func(p *progress) { p.Drives = nil }), "", "Connect it", "", false, "/drives"},
		{"unknown", after(found(app.FoundUnread)), "not in the catalog", "does not know this tape", ui.BtnPrimary, true, ""},
		{"known", after(found(app.FoundUnread), known), "In catalog", "after your backup", ui.BtnOutline, true, ""},
		{"several drives", after(found(app.FoundUnread), several), "not in the catalog", "Eject the other tapes first", ui.BtnPrimary, true, ""},
		{"asked about", after(found(app.FoundUnread), held(job.Waiting)), "not in the catalog", "Job #7 waits and keeps the drive, and maybe the number of this tape for a new one. Cancel that job", ui.BtnPrimary, true, "/jobs"},
		{"in use", after(found(app.FoundUnread), known, held(job.Running)), "In catalog", "Job #7 uses the drive.", "", false, "/jobs"},
		{"queued behind it", after(found(app.FoundUnread), held(job.Waiting), works(job.Queued, "")), "not in the catalog", "Cancel that job, and start it again", "", false, "/jobs"},
		{"a restore waits", after(found(app.FoundUnread), held(job.Waiting), func(p *progress) { p.Holder.Wait = &job.Wait{Reason: job.ReasonTape} }), "not in the catalog", "Open it and choose “Skip, run the next job”", ui.BtnPrimary, true, "/jobs/7/insert-tape"},
		{"queued", after(found(app.FoundUnread), works(job.Queued, "")), "not in the catalog", "as soon as the drive is free", "", false, "/jobs"},
		{"reading", after(found(app.FoundUnread), works(job.Running, "")), "not in the catalog", "Reading the tape in the drive.", "", false, ""},
		{"waits", after(works(job.Waiting, "The tape left the drive.")), "", "The tape left the drive.", "", false, "/jobs"},
		{"added", after(found(app.FoundRead), new40), "read", "T004 was read. New in the catalog: 40 files, 1.1 GB.", "", false, "/tapes?tape=T004"},
		{"nothing new", after(found(app.FoundRead)), "read", "The catalog knew every file on it already.", "", false, "/tapes?tape=T004"},
		{"a part", after(found(app.FoundRead), new40, why("The list is damaged.")), "read", "New in the catalog: 40 files, 1.1 GB. The list is damaged.", "", false, "/tapes?tape=T004"},
		{"lost", after(found(app.FoundRead), why("T004 is lost in the catalog.")), "read", "T004 is lost in the catalog.", "", false, "/tapes?tape=T004"},
		{"not added", after(found(app.FoundOther), why("The number T004 belongs to another tape here.")), "not added", "The number T004 belongs to another tape here.", ui.BtnOutline, true, ""},
		{"damaged", after(found(app.FoundDamaged)), "damaged", "Clean the drive and try again", ui.BtnPrimary, true, ""},
		{"blank", after(found(app.FoundBlank)), "blank", "There is nothing on it.", "", false, ""},
		{"foreign", after(found(app.FoundForeign)), "not a tapeshelf tape", "another program", "", false, ""},
	} {
		vm := newAdd(tt.p, golden.Now)
		golden.Check(t, "add-"+strings.ReplaceAll(tt.name, " ", "-"), Add(vm))
		text := strings.Join(append([]string{vm.Drive.Text}, vm.Notes...), " ")
		links := vm.Links
		if vm.Drive.Link.Href != "" {
			links = append(links, vm.Drive.Link)
		}
		if vm.Drive.Pill != tt.pill || !strings.Contains(text, tt.has) || len(vm.Actions) > 0 != tt.pressed || len(links) != min(1, len(tt.link)) || tt.link != "" && links[0].Href != tt.link {
			t.Errorf("%s: %q, %q, %+v, %+v", tt.name, vm.Drive.Pill, text, vm.Actions, links)
		}
		if tt.pressed && (vm.Actions[0].Kind != tt.button || vm.Actions[0].Target != "#"+addID || vm.Actions[0].URL != routes.RecoveryReadTape()) {
			t.Errorf("%s: the button is %+v", tt.name, vm.Actions[0])
		}
	}
	if text := newAdd(after(found(app.FoundRead), why("It is lost.")), golden.Now).Drive.Text; strings.Contains(text, "knew every file") {
		t.Errorf("a tape whose files were not added says %q", text)
	}
}

// empty is an application without a catalog, and without a tape in the drive.
type empty struct{ *fixture.App }

func (empty) CatalogRecovery(context.Context) (app.CatalogRecovery, error) {
	return app.CatalogRecovery{Possible: true, Match: app.MatchWaits}, nil
}

// Setup drive leads here before any tape is in the drive, and back again.
func TestNothingInTheDrive(t *testing.T) {
	h := catalogHandler(fixture.FreshInstall)
	h.app = empty{fixture.Open(fixture.FreshInstall)}
	p, err := h.load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "finish-nothing", Finish(newFinish(p)))
	if body := send(h.Page, "GET", "/recovery", "", "").Body.String(); !strings.Contains(body, "Insert any tape") || strings.Contains(body, "There is nothing to recover") {
		t.Errorf("the page does not ask for a tape: %s", body)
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
		stepsID: Steps(newSteps(p, golden.Now)), tapesID: Tapes(newTapes(p, golden.Now)), driveID: Drive(newDrive(p, golden.Now)), finishID: Finish(newFinish(p)), addID: Add(newAdd(p, golden.Now)),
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
