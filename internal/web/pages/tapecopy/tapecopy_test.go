package tapecopy

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func handler(a *fixture.App) *Handler {
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
}

func get(id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", routes.TapeCopy(id), nil)
	r.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(handler(fixture.Open(fixture.Everyday)).Page)).ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	// T006 is the mockup. T007 is a copy that nobody asks for, T008 is still open.
	for _, id := range []string{"T006", "T007", "T008"} {
		rec := get(id)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", id, rec.Code)
		}
		golden.Check(t, "page-"+id, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
	if rec := get("T999"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "There is no tape T999.") || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
		t.Errorf("an unknown tape: %d %s", rec.Code, rec.Body)
	}
}

func of(t *testing.T, id string) data {
	t.Helper()
	d, err := handler(fixture.Open(fixture.Everyday)).load(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func labels(vm JobVM) (all []string) {
	for _, a := range vm.Actions {
		all = append(all, a.Label)
	}
	return all
}

func TestHead(t *testing.T) {
	for id, want := range map[string]string{
		"T006": "T006 · 1.49 TB · 82 items · a full volume, so it never changes",
		"T008": "T008 · 1.15 TB · 34 items · still open",
		"T009": "T009 · 381 GB · still open",
	} {
		if got := newHead(of(t, id)); got.Sub != want || got.Back.Href != "/tapes?tape="+id {
			t.Errorf("%s: %q, back to %s", id, got.Sub, got.Back.Href)
		}
	}
	d := of(t, "T006")
	d.plan.From.Condition = library.Lost
	if got := newHead(d).Sub; got != "T006 · 1.49 TB · 82 items" {
		t.Errorf("a lost tape: %q", got)
	}
}

func TestJob(t *testing.T) {
	const buy = " No blank tape is left that isn't planned. This one then waits until you have another."
	for _, tt := range []struct {
		name, id   string
		change     func(*app.TapeCopyPlan)
		pill, text string
		actions    []string
	}{
		{"the mockup", "T006", nil, "Queued · 3rd",
			"Added by itself because PS5 keeps 2 copies and Vol. 2 is full. Starts after Retro Games Vol. 2, about 5 h from now. You'll get a notification to insert T006.",
			[]string{"Move to the front", "Remove"}},
		{"the next one", "T006", func(p *app.TapeCopyPlan) {
			p.Job.Position, p.Job.Automatic, p.Job.AddedBy, p.In, p.After = 1, false, "cron", 0, ""
		}, "Queued · 1st", "Added by cron. It is the next one, and starts when a drive is free. You'll get a notification to insert T006.", []string{"Move to the front", "Remove"}},
		{"under way", "T006", func(p *app.TapeCopyPlan) { p.Job.State = job.Running }, "Running", "Job #60 makes this copy.", nil},
		{"missing", "T004", nil, "Copy 2 is missing", "PS4 keeps 2 copies, and no job makes this one of Vol. 2." + buy, []string{"Make a copy for Family house"}},
		{"one more", "T007", nil, "One more than 1 copy", "Retro Games keeps 1 copy, and Vol. 1 has that. You can still make one more, only of this tape." + buy,
			[]string{"Make a copy for Family house", "Make a copy for Home"}},
		{"after one that nobody can time", "T006", func(p *app.TapeCopyPlan) { p.In, p.Notifies = 0, false },
			"Queued · 3rd", "Added by itself because PS5 keeps 2 copies and Vol. 2 is full. Starts after Retro Games Vol. 2.", []string{"Move to the front", "Remove"}},
		{"nobody knows what comes before", "T006", func(p *app.TapeCopyPlan) { p.In, p.After, p.Notifies = 0, "", false },
			"Queued · 3rd", "Added by itself because PS5 keeps 2 copies and Vol. 2 is full. Starts when the jobs before it are done.", []string{"Move to the front", "Remove"}},
		{"refused", "T004", func(p *app.TapeCopyPlan) { p.Refused = "No drive here can read T004." }, "Not possible now", "No drive here can read T004.", nil},
		{"begun", "T004", func(p *app.TapeCopyPlan) { p.GoesOn = true }, "Copy 2 is missing",
			"PS4 keeps 2 copies, and no job makes this one of Vol. 2. A job has begun it on T104, and the next one goes on there.", []string{"Go on with the copy"}},
		{"begun on a tape of a newer drive", "T004", func(p *app.TapeCopyPlan) { p.Leaves, p.To, p.Blank = "T104", "T204", 9 }, "Copy 2 is missing",
			"PS4 keeps 2 copies, and no job makes this one of Vol. 2. It was begun on T104, but no drive here can write to that tape. A new tape takes its place.", []string{"Make a copy for Family house"}},
		{"nobody has counted the blank tapes", "T004", func(p *app.TapeCopyPlan) { p.Blank, p.NotCounted = 0, true }, "Copy 2 is missing",
			"PS4 keeps 2 copies, and no job makes this one of Vol. 2.", []string{"Make a copy for Family house"}},
		{"with a blank tape", "T004", func(p *app.TapeCopyPlan) { p.Blank = 4 }, "Copy 2 is missing", "PS4 keeps 2 copies, and no job makes this one of Vol. 2.", []string{"Make a copy for Family house"}},
	} {
		d := of(t, tt.id)
		if tt.change != nil {
			tt.change(&d.plan)
		}
		vm := newJob(d)
		if vm.Pill != tt.pill || vm.Text != tt.text || !slices.Equal(labels(vm), tt.actions) || vm.Hidden {
			t.Errorf("%s: %q %q %q", tt.name, vm.Pill, vm.Text, labels(vm))
		}
		for _, a := range vm.Actions {
			if a.Target != "#tapes-copy-job-"+tt.id {
				t.Errorf("%s: the button %q replaces %s", tt.name, a.Label, a.Target)
			}
			if a.Label == "Move to the front" && a.Disabled != (tt.name == "the next one") {
				t.Errorf("%s: %q is disabled: %t", tt.name, a.Label, a.Disabled)
			}
		}
	}
}

// An older copy never says that the newer tape has all of it: after a recovery, that can be wrong. A first
// copy that the recovery has kept for that reason says so.
func TestAnOlderCopy(t *testing.T) {
	for number, want := range map[int]string{
		1: "The catalog does not have every file of this tape on T012, which is newer. Copies are made only of the newer tape, so this one is still needed.",
		2: "Copies are made only of T012, which is newer. Copy that one when it is full.",
	} {
		d := of(t, "T006")
		d.plan.Block, d.plan.From.PartOf, d.plan.From.Copy = app.CopyOlder, "T012", number
		if got := newPlan(d, golden.Now).Block; got.Title != "T006 is an older copy" || got.Text != want || len(got.Links) != 1 {
			t.Errorf("copy %d: %+v", number, got)
		}
		for is, want := range map[library.Condition]string{
			library.Lost:    "Copies are made only of T012, which is newer and is lost. Rebuild that one: the job takes files from this tape too.",
			library.Retired: "Copies are made only of T012, which is newer and is retired.",
		} {
			d.plan.From.PartOfIs = is
			if got := newPlan(d, golden.Now).Block; got.Text != want || (len(got.Links) == 2) != (is == library.Lost) {
				t.Errorf("copy %d of a tape that is %s: %+v", number, is, got)
			}
		}
	}
}

// Nothing rebuilds an older copy that does not count, so nothing says so.
func TestADamagedOlderCopy(t *testing.T) {
	for partOf, want := range map[string]string{"": "Rebuild it", "T012": "What to do now"} {
		d := of(t, "T006")
		d.plan.Block, d.plan.From.PartOf, d.plan.From.Condition = app.CopyNotCounted, partOf, library.Damaged
		got := newPlan(d, golden.Now).Block
		if last := got.Links[len(got.Links)-1]; last.Label != want || strings.Contains(got.Text, "rebuild this one") != (partOf == "") {
			t.Errorf("an older copy of %q: %+v", partOf, got)
		}
	}
}

// Whatever cannot be copied has no button that would do it, and no steps.
func TestBlocked(t *testing.T) {
	d := of(t, "T006")
	for block, want := range map[app.TapeCopyBlock]string{
		app.CopyWhenFull: "PS5 Vol. 2 is not full yet", app.CopyOwnChain: "PS5 has a chain of snapshots",
		app.CopyNotCounted: "T006 does not count any more", app.CopyEnough: "PS5 Vol. 2 has 1 copy",
		app.CopySuspect: "Check T006 first",
	} {
		d.plan.Block = block
		plan, job := newPlan(d, golden.Now), newJob(d)
		if plan.Block.Title != want || plan.Block.Text == "" || len(plan.Block.Links) == 0 || len(plan.Steps.Steps) != 0 || !job.Hidden || len(job.Actions) != 0 {
			t.Errorf("%s: %+v and %+v", block, plan, job)
		}
	}
	d.plan.Block, d.plan.From.Unlisted = app.CopySuspect, true
	if b := newPlan(d, golden.Now).Block; b.Title != "Check T006 first" || !strings.Contains(b.Text, "T006 can have files that the catalog does not know") {
		t.Errorf("a tape of which nobody knows everything: %+v", b)
	}
	d.plan.From.Unlisted = false
	golden.Check(t, "job-hidden", Job(newJob(d)))
	golden.Check(t, "plan-not-counted", Plan(func() PlanVM { d.plan.Block = app.CopyNotCounted; return newPlan(d, golden.Now) }()))
}

func TestPlan(t *testing.T) {
	d := of(t, "T006")
	vm := newPlan(d, golden.Now)
	if vm.From.Where != "stays at Home" || vm.To.Where != "goes to Family house" || vm.To.Number != "T106" || vm.Blank.Buy != "" || vm.Staging.Pct != 82 || len(vm.Steps.Steps) != 5 {
		t.Errorf("T006: %+v", vm)
	}
	// The page says which tape is only read, and that no tape with data is written over.
	for _, want := range []string{"T006 is only read", "never goes on a tape from your catalog", "ERASE"} {
		if !strings.Contains(vm.Blank.Safe, want) {
			t.Errorf("the page does not say %q: %s", want, vm.Blank.Safe)
		}
	}

	d.plan.Blank = 2
	if got := newPlan(d, golden.Now).Blank.Buy; got == "" {
		t.Error("with two blank tapes for three jobs, nobody is told to buy one")
	}
	d.plan.Staging.Free = 1_000e9
	if got := newPlan(d, golden.Now).Staging; got.Pct != 100 || !strings.Contains(got.Short, "490 GB") {
		t.Errorf("without room: %+v", got)
	}
	golden.Check(t, "plan-no-room", Plan(newPlan(d, golden.Now)))

	d = of(t, "T006")
	d.plan.Direct, d.plan.Read, d.plan.Staging, d.plan.Trip = true, 0, app.Staging{}, nil
	vm = newPlan(d, golden.Now)
	if len(vm.Steps.Steps) != 4 || vm.Staging.Dir != "" || vm.Steps.Note != "about 6 h, mostly unattended" {
		t.Errorf("with two drives: %+v", vm)
	}
	golden.Check(t, "plan-two-drives", Plan(vm))

	if vm := newPlan(of(t, "T101"), golden.Now); !vm.From.Away || vm.From.Copy != "copy 2" || vm.To.Number != "T201" || vm.To.Where != "goes where you choose" {
		t.Errorf("a copy of a copy that is elsewhere: %+v, %+v", vm.From, vm.To)
	}
	if vm := newPlan(of(t, "T004"), golden.Now); vm.Blank.Buy == "" || !strings.HasPrefix(vm.Blank.Shelf, "3 blank tapes on the shelf, and the jobs in the queue need 3.") {
		t.Errorf("T004: %+v", vm.Blank)
	}
}

// What nobody knows is not there, and no number stands in for it.
func TestPlanWithoutNumbers(t *testing.T) {
	d := of(t, "T006")
	d.plan.Read, d.plan.Write, d.plan.Check, d.plan.Notifies, d.plan.NotCounted, d.plan.Blank = 0, 0, 0, false, true, 0
	d.plan.Place, d.plan.PlaceIsSet, d.plan.Trip = "", false, nil
	vm := newPlan(d, golden.Now)
	if vm.Steps.Note != "" || vm.Steps.Steps[0].Aside != "" || vm.Steps.Steps[2].Aside != "" || strings.Contains(vm.Steps.Steps[1].Text, "notification") {
		t.Errorf("the steps are %+v", vm.Steps)
	}
	if vm.Blank.Shelf != "Nobody has counted the blank tapes on the shelf. The jobs in the queue need 3." || vm.Blank.Buy != "" {
		t.Errorf("the blank tapes: %+v", vm.Blank)
	}
	if vm.To.Where != "nobody has said where it goes" || vm.PlaceNote == "" || len(vm.Steps.Steps[4].Parts) != 1 {
		t.Errorf("without a place: %+v, %q, %+v", vm.To, vm.PlaceNote, vm.Steps.Steps[4])
	}
	golden.Check(t, "plan-unknown", Plan(vm))

	// The files of a job that has begun are in the folder already.
	d.plan.Job.State, d.plan.Staging.Free = job.Running, 0
	if got := newPlan(d, golden.Now).Staging.Short; got != "" {
		t.Errorf("a job that runs needs more room: %q", got)
	}
}

func TestPlanThatGoesOn(t *testing.T) {
	d := of(t, "T004")
	d.plan.GoesOn, d.plan.PlaceIsSet = true, false
	vm := newPlan(d, golden.Now)
	if vm.To.New != "" || vm.To.Where != "goes to Family house" || vm.PlaceNote != "" || vm.Blank.Title != "No blank tape" || vm.Blank.Buy != "" ||
		vm.Steps.Steps[1].Text != "T004 comes out, you insert T104. You get a notification." || !strings.HasPrefix(vm.Steps.Steps[2].Text, "The job goes on with T104") {
		t.Errorf("%+v", vm)
	}
	golden.Check(t, "plan-goes-on", Plan(vm))
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	body := get("T006").Body.String() + get("T101").Body.String() + get("T008").Body.String()
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}
