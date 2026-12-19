package jobs

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func sampleRequest(t *testing.T, s fixture.Scenario, id int64) app.TapeRequest {
	t.Helper()
	r, err := fixture.Open(s).TapeRequest(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// waitsFor is the sample request with an empty drive, as the application returns it, after
// a change.
func waitsFor(t *testing.T, change func(r *app.TapeRequest)) app.TapeRequest {
	t.Helper()
	r := sampleRequest(t, fixture.FreshInstall, 2)
	r.CanErase, r.Example, r.Notified, r.Blank = false, false, nil, nil
	change(&r)
	return r
}

// wants makes the job wait for a tape that exists already.
func wants(t *testing.T, number string, change func(c *library.Case)) func(r *app.TapeRequest) {
	return func(r *app.TapeRequest) {
		c, err := fixture.Open(fixture.Everyday).TapeCase(t.Context(), number)
		if err != nil {
			t.Fatal(err)
		}
		change(&c)
		r.Want, r.Job.Wait = c, &job.Wait{Reason: job.ReasonTape, Tape: number, Since: *at(21, 23)}
	}
}

func inDrive(l drives.Loaded) func(r *app.TapeRequest) {
	return func(r *app.TapeRequest) { r.Drive.Loaded = &l }
}

var (
	nothing = func(*library.Case) {}
	foreign = drives.Loaded{Foreign: true, LTFS: true, Cartridge: tape.Tape{Generation: 5, Volume: tape.VolumeInfo{Name: "Old backups"}}}
)

// asks makes the job ask about the tape in the drive.
func asks(problem int64, l drives.Loaded) func(r *app.TapeRequest) {
	return func(r *app.TapeRequest) {
		r.Job.Wait = &job.Wait{Reason: job.ReasonDecision, Problem: problem}
		r.Drive.Loaded = &l
	}
}

// requests are the states of the page, by the name of their golden file.
func requests(t *testing.T) map[string]app.TapeRequest {
	second := sampleRequest(t, fixture.Everyday, 58).Job
	second.ID, second.Title = 59, "Retro Games · Vol. 2"
	return map[string]app.TapeRequest{
		"mockup":  sampleRequest(t, fixture.Everyday, 58),
		"foreign": sampleRequest(t, fixture.Migration, 58),
		"blank":   waitsFor(t, func(*app.TapeRequest) {}),
		"no-blank": waitsFor(t, func(r *app.TapeRequest) {
			r.Blank, r.Next = new(0), nil
		}),
		"ejected": waitsFor(t, func(r *app.TapeRequest) {
			r.Job.Wait.WrongTape = "PS4"
			r.Job.Steps = []job.Step{{Name: job.StepFormat, State: job.StepRunning, Detail: insert}}
		}),
		"own":       waitsFor(t, wants(t, "T006", nothing)),
		"elsewhere": waitsFor(t, wants(t, "T101", nothing)),
		"on-the-way": waitsFor(t, wants(t, "T101", func(c *library.Case) {
			c.Trip = &library.Trip{From: "family-house", To: "home"}
		})),
		"lost": waitsFor(t, wants(t, "T006", func(c *library.Case) { c.Tape.Condition = library.Lost })),
		"two-drives": waitsFor(t, func(r *app.TapeRequest) {
			r.SeveralDrives, r.Others = true, []job.Job{second}
		}),
		"skipped": waitsFor(t, func(r *app.TapeRequest) {
			r.Job.HoldsDrive, r.Drive, r.Job.Wait.SnoozedUntil = false, nil, at(22, 30)
		}),
		"cleaning": waitsFor(t, func(r *app.TapeRequest) { r.Job.Wait = &job.Wait{Reason: job.ReasonCleaning} }),
		"queued":   sampleRequest(t, fixture.Everyday, 59),
		"running":  sampleRequest(t, fixture.Everyday, 57),
		"done":     sampleRequest(t, fixture.Everyday, 56),
	}
}

func TestInsertFragments(t *testing.T) {
	for name, r := range requests(t) {
		golden.Check(t, "insert-"+name, Request(newRequest(r, golden.Now)))
	}
	for name, r := range map[string]app.TapeRequest{"mockup": sampleRequest(t, fixture.Everyday, 58), "nothing": sampleRequest(t, fixture.Everyday, 59)} {
		golden.Check(t, "insert-side-"+name, Side(newSide(r, golden.Now)))
	}
}

func TestInsertStates(t *testing.T) {
	all := requests(t)
	for name, want := range map[string]struct {
		title   string
		says    string // a part of where the tape is, or of the note
		buttons string
		kinds   int
	}{
		"mockup":     {"Insert a blank LTO-5 tape", "3 blank tapes on the shelf.", "Skip, run the next job, Remind me in 1 h", 6},
		"foreign":    {"This tape belongs to another program", "Use this drive: LTO-5 · Ultrium 3000, serial number HU10427XJK.", "Skip, run the next job, Remind me in 1 h", 6},
		"blank":      {"Insert a blank LTO-5 tape", "Waiting since Dec 18, 21:23.", "Skip, run the next job, Remind me in 1 h", 6},
		"no-blank":   {"Insert a blank LTO-5 tape", "No blank tape is left", "Skip, run the next job, Remind me in 1 h", 6},
		"ejected":    {"Insert a blank LTO-5 tape", "", "Skip, run the next job, Remind me in 1 h", 6},
		"own":        {"Insert T006", "It is here (Home), in the case marked T006.", "Skip, run the next job, Remind me in 1 h", 7},
		"elsewhere":  {"Insert T101", "It is at Family house, 102 km away, so somebody has to bring it first. Until it is here, you can skip", "Skip, run the next job, Remind me in 1 h", 7},
		"on-the-way": {"Insert T101", "It is on the way to Home, and nobody has said yet that it has arrived. Until it is here, you can skip", "Skip, run the next job, Remind me in 1 h", 7},
		"lost":       {"Insert T006", "It is marked as lost", "Skip, run the next job, Remind me in 1 h", 7},
		"two-drives": {"Insert a blank LTO-5 tape", "serial number HU10427XJK", "Skip, run the next job, Remind me in 1 h", 6},
		"skipped":    {"Insert a blank LTO-5 tape", "You will be reminded on Dec 18, 22:30. You have skipped this job", "Remind me in 1 h", 6},
		"cleaning":   {"Insert a cleaning cartridge", "The job goes on by itself after it.", "Skip, run the next job, Remind me in 1 h", 0},
		"queued":     {"Not yet", "waits for its turn", "", 0},
		"running":    {"There is nothing to insert now", "working with the drive", "", 0},
		"done":       {"There is nothing to insert now", "The job is over.", "", 0},
	} {
		vm := newRequest(all[name], golden.Now)
		var buttons []string
		for _, a := range vm.Actions {
			buttons = append(buttons, a.Label)
			if a.Target != "#"+vm.ID || a.Of == "" {
				t.Errorf("%s: the button %+v changes something else, or does not say which job it means", name, a)
			}
		}
		if says := strings.Join(append(vm.Where, vm.Note), " "); vm.Title != want.title || !strings.Contains(says, want.says) || strings.Join(buttons, ", ") != want.buttons || len(vm.Kinds) != want.kinds {
			t.Errorf("%s: %q with %q, the buttons %q and %d kinds of tape, want %+v", name, vm.Title, says, buttons, len(vm.Kinds), want)
		}
		delete(all, name)
	}
	if len(all) > 0 {
		t.Error("a state has no line in this test")
	}
	// Skipping helps only if this job keeps others from running.
	if text := strings.Join(newRequest(requests(t)["skipped"], golden.Now).ActionNotes, " "); strings.Contains(text, "Skip") {
		t.Errorf("a skipped job can be skipped: %s", text)
	}
	gone := waitsFor(t, func(r *app.TapeRequest) { r.Want, r.Job.Wait.Generation, r.Drive = library.Case{}, 0, nil })
	if vm := newRequest(gone, golden.Now); vm.Title != "Insert a blank tape" || vm.Becomes != "" || vm.For != "For “"+gone.Job.Title+"”." {
		t.Errorf("without any details: %+v", vm)
	}
}

// What is in the drive, what tapeshelf does with it, and whether it can be erased: only
// the tape of another program, and only as the answer to a question.
func TestWrongTapes(t *testing.T) {
	ours := drives.Loaded{Tape: "T004", LTFS: true, Cartridge: tape.Tape{Generation: 5, Volume: tape.VolumeInfo{Name: "PS4 Vol. 2"}}}
	both := ours
	both.Foreign = true // it cannot be, and still nothing is erased
	for name, tt := range map[string]struct {
		change func(r *app.TapeRequest)
		title  string // "" for none
		text   string
		eject  bool
		erase  string
	}{
		"nothing":              {func(*app.TapeRequest) {}, "", "", false, ""},
		"a blank one":          {inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5}}), "", "", false, ""},
		"an own one":           {inDrive(ours), "That's T004, PS4 Vol. 2. It isn't blank.", "Nothing was written. It goes back into the case marked T004.", true, ""},
		"an own one, asked":    {asks(6, ours), "", "", false, ""},
		"both, asked":          {asks(6, both), "", "", false, ""},
		"another program":      {inDrive(foreign), "That tape is not in your catalog, and it is not blank.", "may hold data that exists nowhere else", true, ""},
		"another, asked":       {asks(6, foreign), "That tape is not in your catalog, and it is not blank.", "stays as it is until you decide", true, "/problems/6/resolve"},
		"another, no question": {asks(0, foreign), "", "", false, ""},
		"write-protected":      {inDrive(drives.Loaded{Blank: true, WriteProtected: true, Cartridge: tape.Tape{Generation: 5}}), "This tape is write-protected.", "red tab", true, ""},
		"too new":              {inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 7}}), "This drive cannot write LTO-7 tapes.", "Nothing was written.", true, ""},
		"blank for an own one": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(drives.Loaded{Blank: true})(r)
		}, "That's a blank tape.", "Nothing was written.", true, ""},
		"T004 for T006": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(ours)(r)
		}, "That's T004, PS4 Vol. 2.", "Nothing was written.", true, ""},
		"T006 for T006": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(drives.Loaded{Tape: "T006"})(r)
		}, "", "", false, ""},
		"ejected": {func(r *app.TapeRequest) { r.Job.Wait.WrongTape = "PS4" }, "That was “PS4”, not the right tape.", "It was ejected, and nothing was written to it.", false, ""},
	} {
		vm := newRequest(waitsFor(t, tt.change), golden.Now)
		if (vm.Wrong != nil) != (tt.title != "") {
			t.Errorf("%s: %+v", name, vm.Wrong)
			continue
		}
		if vm.Wrong == nil {
			continue
		}
		erase := ""
		if vm.Wrong.Erase != nil {
			erase = vm.Wrong.Erase.URL
		}
		if w := vm.Wrong; w.Title != tt.title || !strings.Contains(w.Text, tt.text) || (w.Eject.URL == "/drives/HU10427XJK/eject") != tt.eject || erase != tt.erase {
			t.Errorf("%s: %+v, erased at %q", name, *w, erase)
		}
		if !strings.HasPrefix(vm.Status, tt.title) {
			t.Errorf("%s: screen readers hear %q", name, vm.Status)
		}
	}
}

// The form is the only thing on the page that can erase a tape, and it wants the word.
func TestErasingNeedsAWord(t *testing.T) {
	rec := html(t, Request(newRequest(sampleRequest(t, fixture.Migration, 58), golden.Now)))
	if n := strings.Count(rec, "/resolve"); n != 1 {
		t.Errorf("the problem can be answered in %d places", n)
	}
	if n := strings.Count(rec, "btn--primary"); n != 0 {
		t.Error("a button looks like the next thing to do")
	}
	for _, want := range []string{`hx-post="/problems/6/resolve"`, `name="confirm" required pattern="ERASE"`, "18,204 files, 812 GB", "2016, 2017, laptop", "Old backups"} {
		if !strings.Contains(rec, want) {
			t.Errorf("there is no %q in\n%s", want, rec)
		}
	}
	for name, r := range requests(t) {
		if has := strings.Contains(html(t, Request(newRequest(r, golden.Now))), "ERASE\""); has != (name == "foreign") {
			t.Errorf("%s: the word can be typed: %t", name, has)
		}
	}
}

func html(t *testing.T, c templ.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// What the page promises about tapes of other programs is what the application does.
func TestKindsOfTapes(t *testing.T) {
	text := func(r app.TapeRequest) string {
		kinds := newRequest(r, golden.Now).Kinds
		return kinds[slices.IndexFunc(kinds, func(k TapeKindVM) bool { return k.Title == "Data from another program" })].Text
	}
	if got := text(requests(t)["blank"]); !strings.Contains(got, "ejected, nothing written") {
		t.Errorf("without the question: %q", got)
	}
	if got := text(requests(t)["mockup"]); !strings.Contains(got, "only if you type ERASE") {
		t.Errorf("with the question: %q", got)
	}
	last := newRequest(requests(t)["blank"], golden.Now).Kinds
	if got := last[len(last)-1].Title; got != "LTO-6 or newer" {
		t.Errorf("the last kind is %q", got)
	}
}

func TestInsertPage(t *testing.T) {
	a := newRecorder()
	h := a.handler(t)
	rec := ask(h.Insert, "GET", "/jobs/{id}/insert-tape", routes.JobInsertTape(58))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, ` id="jobs-insert-58"`) || !strings.Contains(body, ` id="jobs-insert-side-58"`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	golden.Check(t, "insert-page", templ.Raw(dropStream.ReplaceAllString(body, "")))
	for _, path := range []string{"/jobs/999/insert-tape", "/jobs/last/insert-tape"} {
		if rec := ask(h.Insert, "GET", "/jobs/{id}/insert-tape", path); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}
