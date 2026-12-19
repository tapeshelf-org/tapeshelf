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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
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
	const buy = " The jobs in the queue need all blank tapes on the shelf. This one then waits until you have another."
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

// Whatever cannot be copied has no button that would do it, and no steps.
func TestBlocked(t *testing.T) {
	d := of(t, "T006")
	for block, want := range map[app.TapeCopyBlock]string{
		app.CopyWhenFull: "PS5 Vol. 2 is not full yet", app.CopyOwnChain: "PS5 has a chain of snapshots",
		app.CopyNotCounted: "T006 does not count any more", app.CopyEnough: "PS5 Vol. 2 has 1 copy",
	} {
		d.plan.Block = block
		plan, job := newPlan(d, golden.Now), newJob(d)
		if plan.Block.Title != want || plan.Block.Text == "" || len(plan.Block.Links) == 0 || len(plan.Steps.Steps) != 0 || !job.Hidden || len(job.Actions) != 0 {
			t.Errorf("%s: %+v and %+v", block, plan, job)
		}
	}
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
