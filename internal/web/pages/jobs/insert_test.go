package jobs

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking/drivecheck"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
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
	r.Example, r.Notified, r.Blank = false, nil, nil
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

// leftNoEnd is for a job that has left a tape without an end of data.
func leftNoEnd(r *app.TapeRequest) {
	r.Job.Wait.OutTape, r.Job.Wait.OutNumber, r.Job.Wait.OutNoEnd = "PS4 Vol. 2", "T004", true
}

var (
	nothing = func(*library.Case) {}
	foreign = drives.Loaded{Foreign: true, LTFS: true, Stay: "one", Cartridge: tape.Tape{Cartridge: "C1", Generation: 5, Volume: tape.VolumeInfo{Name: "Old backups"}}}
)

// asks makes the job ask about the tape in the drive, with a change of the question.
func asks(l drives.Loaded, change func(q *blanktape.Question)) func(r *app.TapeRequest) {
	return func(r *app.TapeRequest) {
		r.Job.Wait, r.Job.Problem = &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape, Problem: 6}, new(int64(6))
		r.Drive.Loaded = &l
		r.Erase = &blanktape.Question{Cartridge: l.Cartridge.Cartridge, Stay: l.Stay, Name: l.Cartridge.Volume.Name}
		change(r.Erase)
	}
}

func asIs(*blanktape.Question) {}

// givenUp and another make the question about a tape that tapeshelf has written.
func givenUp(q *blanktape.Question) {
	q.Known = &blanktape.Known{Tape: "T004", Condition: library.Destroyed, OnlyFiles: 120, OnlyBytes: 3_000_000_000}
	q.Archive = &blanktape.Archive{Tape: "T004", Collection: "PS4", Volume: 2, Copy: 1}
}

// inDoubt is givenUp after a recovery, for the second time.
func inDoubt(q *blanktape.Question) {
	givenUp(q)
	q.Known.OnlyFiles, q.Known.OnlyBytes, q.Known.NotSeenFiles, q.Known.NotSeenBytes, q.Known.Unknown = 0, 0, 80, 2_000_000_000, true
	q.Again = true
}
func another(q *blanktape.Question) {
	q.Archive = &blanktape.Archive{Tape: "X012", Collection: "Films", Volume: 1, Copy: 1}
}

// copies makes the job a copy that needs T006 and a blank tape at the same time, in two drives.
func copies(t *testing.T, change func(second *drives.Drive)) func(r *app.TapeRequest) {
	return func(r *app.TapeRequest) {
		original, err := fixture.Open(fixture.Everyday).TapeCase(t.Context(), "T006")
		if err != nil {
			t.Fatal(err)
		}
		second := drives.Drive{DriveInfo: tape.DriveInfo{Vendor: "HP", Model: "Ultrium 3000", Serial: "HU2", Generation: 5}, State: drives.StateIdle}
		change(&second)
		also := job.Wanted{Reason: job.ReasonTape, Tape: "T006", Drive: "HU2"}
		r.Job.HoldsDrive, r.SeveralDrives = false, true
		r.Job.Wait = &job.Wait{Reason: job.ReasonBlankTape, Generation: 5, Aside: true, Drive: r.Drive.Serial, Also: &also, Since: *at(21, 23)}
		r.Also = &app.AlsoWanted{Wanted: also, Want: original, Drive: &second}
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
			r.Job.Wait.WrongTape, r.Job.Wait.WrongNumber = "PS4", "T004"
			r.Job.Steps = []job.Step{{Name: job.StepFormat, State: job.StepRunning, Detail: insert}}
		}),
		"no-end":    waitsFor(t, leftNoEnd),
		"own":       waitsFor(t, wants(t, "T006", nothing)),
		"elsewhere": waitsFor(t, wants(t, "T101", nothing)),
		"on-the-way": waitsFor(t, wants(t, "T101", func(c *library.Case) {
			c.Trip = &library.Trip{From: "family-house", To: "home"}
		})),
		"lost": waitsFor(t, wants(t, "T006", func(c *library.Case) { c.Tape.Condition = library.Lost })),
		"two-drives": waitsFor(t, func(r *app.TapeRequest) {
			r.SeveralDrives, r.Others = true, []job.Job{second}
		}),
		"both": waitsFor(t, copies(t, func(*drives.Drive) {})),
		"both-wrong": waitsFor(t, copies(t, func(second *drives.Drive) {
			second.Loaded = new(ours("T004"))
		})),
		"skipped": waitsFor(t, func(r *app.TapeRequest) {
			r.Job.HoldsDrive, r.Drive, r.Job.Wait.SnoozedUntil = false, nil, at(22, 30)
		}),
		"given-up": waitsFor(t, asks(ours("T004"), givenUp)),
		"in-doubt": waitsFor(t, asks(ours("T004"), inDoubt)),
		"erase-no-end": waitsFor(t, asks(ours("T004"), func(q *blanktape.Question) {
			givenUp(q)
			q.NoEnd = true
		})),
		"another-tapeshelf": waitsFor(t, asks(foreign, another)),
		"answered": waitsFor(t, func(r *app.TapeRequest) {
			asks(foreign, asIs)(r)
			r.Job.Problem, r.Erase, r.Job.Wait.Answer = nil, nil, "erase"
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

func TestInsertTapeLeaves(t *testing.T) {
	t.Parallel()
	r := waitsFor(t, inDrive(drives.Loaded{
		Tape: "T008", Stay: "abc", Leaving: drives.Leaving{At: golden.Now.Add(30 * time.Minute)},
	}))
	r.Drive.Serial = "HU 1"
	body := html(t, Side(newSide(r, golden.Now)))
	for _, want := range []string{
		"Comes out at 21:54, because no job needs it.",
		`hx-action="/drives/HU%201/keep" hx-method="post" hx-target="#jobs-insert-side-2"`,
		`hx-vals="{&#34;stay&#34;:&#34;abc&#34;}"`,
		`aria-label="Keep it in, HU 1">Keep it in</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Insert a tape lacks %q:\n%s", want, body)
		}
	}
}

func TestInsertStates(t *testing.T) {
	all := requests(t)
	forCopy := map[string]string{
		"blank-copy-2": "For copy 2 of “PS5 Vol. 2”, which belongs at Family house.",
		"blank-copy-3": "For copy 3 of “PS5 Vol. 2”, which belongs at Home.",
	}
	for name := range forCopy {
		all[name] = waitsFor(t, func(r *app.TapeRequest) {
			r.Job.Kind = "copy"
			var err error
			r.Want, err = fixture.Open(fixture.Everyday).TapeCase(t.Context(), "T106")
			if err != nil {
				t.Fatal(err)
			}
			if name == "blank-copy-3" {
				r.Want.Tape.Copy, r.Want.Keep = 3, "home"
			}
		})
	}
	for name, want := range map[string]struct {
		title   string
		says    string // a part of where the tape is, or of the note
		buttons string
		kinds   int
	}{
		"mockup":            {"Insert a blank LTO-5 tape", "3 blank tapes on the shelf.", "Skip, run the next job, Remind me in 1 h", 6},
		"foreign":           {"The tape in the drive has data on it", "Waiting since", "Skip, run the next job, Remind me in 1 h", 6},
		"blank":             {"Insert a blank LTO-5 tape", "Waiting since Dec 18, 21:23.", "Skip, run the next job, Remind me in 1 h", 6},
		"blank-copy-2":      {"Insert a blank LTO-5 tape", "Waiting since Dec 18, 21:23.", "Skip, run the next job, Remind me in 1 h", 6},
		"blank-copy-3":      {"Insert a blank LTO-5 tape", "Waiting since Dec 18, 21:23.", "Skip, run the next job, Remind me in 1 h", 6},
		"no-blank":          {"Insert a blank LTO-5 tape", "No blank tape is left", "Skip, run the next job, Remind me in 1 h", 6},
		"ejected":           {"Insert a blank LTO-5 tape", "", "Skip, run the next job, Remind me in 1 h", 6},
		"no-end":            {"Insert a blank LTO-5 tape", "Waiting since Dec 18, 21:23.", "Skip, run the next job, Remind me in 1 h", 6},
		"own":               {"Insert T006", "It is here (Home), in the case marked T006.", "Skip, run the next job, Remind me in 1 h", 7},
		"elsewhere":         {"Insert T101", "It is at Family house, 102 km away, so somebody has to bring it first. Until it is here, you can skip", "Skip, run the next job, Remind me in 1 h", 7},
		"on-the-way":        {"Insert T101", "It is on the way to Home, and nobody has said yet that it has arrived. Until it is here, you can skip", "Skip, run the next job, Remind me in 1 h", 7},
		"lost":              {"Insert T006", "It is marked as lost", "Skip, run the next job, Remind me in 1 h", 7},
		"two-drives":        {"Insert a blank LTO-5 tape", "serial number HU10427XJK", "Skip, run the next job, Remind me in 1 h", 6},
		"both":              {"Insert a blank LTO-5 tape", "This job needs both tapes at once, each in its drive.", "Remind me in 1 h", 6},
		"both-wrong":        {"Insert a blank LTO-5 tape", "serial number HU10427XJK", "Remind me in 1 h", 6},
		"skipped":           {"Insert a blank LTO-5 tape", "You will be reminded on Dec 18, 22:30. You have skipped this job", "Remind me in 1 h", 6},
		"given-up":          {"The tape in the drive has data on it", "", "Skip, run the next job, Remind me in 1 h", 6},
		"in-doubt":          {"The tape in the drive has data on it", "", "Skip, run the next job, Remind me in 1 h", 6},
		"erase-no-end":      {"The tape in the drive has data on it", "", "Skip, run the next job, Remind me in 1 h", 6},
		"another-tapeshelf": {"The tape in the drive has data on it", "", "Skip, run the next job, Remind me in 1 h", 6},
		"answered":          {"There is nothing to insert now", "Your answer has arrived.", "", 0},
		"cleaning":          {"Insert a cleaning cartridge", "The job goes on by itself after it.", "Skip, run the next job, Remind me in 1 h", 0},
		"queued":            {"Not yet", "waits for its turn", "", 0},
		"running":           {"There is nothing to insert now", "working with the drive", "", 0},
		"done":              {"There is nothing to insert now", "The job is over.", "", 0},
	} {
		vm := newRequest(all[name], golden.Now)
		if wantFor, ok := forCopy[name]; ok && vm.For != wantFor {
			t.Errorf("%s: the blank tape is %q, want %q", name, vm.For, wantFor)
		}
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

// What the drive did before is there in one sentence, and only what was read back without an error is
// called verified.
func TestInsertAfterAnotherJob(t *testing.T) {
	verify := func(warning bool) []job.Step {
		return []job.Step{{Name: job.StepVerify, State: job.StepDone, Warning: warning}}
	}
	for name, tt := range map[string]struct {
		kind  string
		steps []job.Step
		want  string
	}{
		"a write":                      {collection.WriteJob, verify(false), "read back and verified"},
		"a write without a summary":    {collection.WriteJob, append([]job.Step{{Name: job.StepSummary, State: job.StepDone, Warning: true}}, verify(false)...), "read back and verified"},
		"a restore":                    {restoring.Name, verify(false), "without a problem"},
		"a check":                      {checking.Name, verify(false), "read back and verified"},
		"a check of a damaged tape":    {checking.Name, verify(true), "and the tape is not healthy"},
		"a drive that reads all tapes": {drivecheck.Name, verify(false), "without a problem"},
		"a drive that does not":        {drivecheck.Name, verify(true), "but not without a problem"},
		"something short":              {"clean", nil, "without a problem"},
	} {
		at := golden.Now.Add(-time.Hour)
		r := waitsFor(t, func(r *app.TapeRequest) {
			r.Before = &job.Job{ID: 5, Kind: tt.kind, Title: "Check Games Vol. 2", State: job.Done, FinishedAt: &at, Steps: tt.steps}
		})
		if got, want := newSide(r, golden.Now).Before, "Job #5, Check Games Vol. 2, finished on "+format.DateTime(at, golden.Now)+", "+tt.want+"."; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// A copy with two drives needs two tapes at once, and the page has a part for each of them.
func TestInsertBothTapes(t *testing.T) {
	all := requests(t)
	vm := newRequest(all["both"], golden.Now)
	if vm.Also == nil || vm.Also.Title != "Insert T006 too" || vm.Also.Wrong != nil || vm.Status != "Insert a blank LTO-5 tape. Insert T006 too." {
		t.Fatalf("the second part is %+v, and the status %q", vm.Also, vm.Status)
	}
	if where := strings.Join(vm.Also.Where, " "); !strings.Contains(where, "It is here (Home), in the case marked T006.") || !strings.Contains(where, "serial number HU2.") {
		t.Errorf("it says %q", where)
	}
	wrong := newRequest(all["both-wrong"], golden.Now)
	if w := wrong.Also.Wrong; w == nil || w.Title != "That's T004, PS4 Vol. 2." || w.Eject.URL != routes.DriveEject("HU2") || wrong.Wrong != nil {
		t.Errorf("with a wrong tape in the second drive: %+v", w)
	}
	// What another job does with the drive meanwhile is no business of this one.
	busy := waitsFor(t, copies(t, func(second *drives.Drive) {
		second.State, second.Job, second.Loaded = drives.StateBusy, 99, new(ours("T004"))
	}))
	if vm := newRequest(busy, golden.Now); vm.Also.Wrong != nil {
		t.Errorf("the tape of another job is wrong: %+v", vm.Also.Wrong)
	}
}

// ours is a tape of the library.
func ours(number string) drives.Loaded {
	return drives.Loaded{Tape: number, LTFS: true, Stay: "one", Cartridge: tape.Tape{Cartridge: "C4", Generation: 5, Volume: tape.VolumeInfo{Name: "PS4 Vol. 2"}}}
}

// What is in the drive, what tapeshelf does with it, and whether it can be erased: only as
// the answer to a question, and only the tape that the question is about.
func TestWrongTapes(t *testing.T) {
	again, other := foreign, foreign
	again.Stay = "two"
	other.Cartridge.Cartridge = "C2"
	instead := func(l drives.Loaded) func(r *app.TapeRequest) {
		return func(r *app.TapeRequest) {
			asks(foreign, asIs)(r)
			r.Drive.Loaded = &l
		}
	}
	for name, tt := range map[string]struct {
		change func(r *app.TapeRequest)
		title  string // "" for none
		text   string
		eject  bool
		erase  string
	}{
		"nothing":            {func(*app.TapeRequest) {}, "", "", false, ""},
		"a blank one":        {inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5}}), "", "", false, ""},
		"an own one":         {inDrive(ours("T004")), "That's T004, PS4 Vol. 2. It isn't blank.", "Nothing was written. It stays in the drive until you eject it. It goes back into the case marked T004.", true, ""},
		"an own one, asked":  {asks(ours("T004"), asIs), "That's T004, PS4 Vol. 2. It isn't blank.", "never writes over a tape from your catalog", true, ""},
		"another own, asked": {asks(ours("T005"), givenUp), "That's T005, PS4 Vol. 2. It isn't blank.", "never writes over a tape from your catalog", true, ""},
		"given up":           {asks(ours("T004"), givenUp), "That's T004, which is marked as destroyed.", "You have given it up", true, "/problems/6/resolve"},
		"another tapeshelf":  {asks(foreign, another), "tapeshelf has written that tape, but it is not in your catalog.", "can read it and add its files", true, "/problems/6/resolve"},
		"another program":    {inDrive(foreign), "That tape is not in your catalog, and it is not blank.", "may hold data that exists nowhere else", true, ""},
		"another, asked":     {asks(foreign, asIs), "That tape is not in your catalog, and it is not blank.", "may hold data that exists nowhere else", true, "/problems/6/resolve"},
		"put in again":       {instead(again), "That tape is not in your catalog, and it is not blank.", "Nothing was written.", true, ""},
		"exchanged":          {instead(other), "That tape is not in your catalog, and it is not blank.", "Nothing was written.", true, ""},
		"write-protected":    {inDrive(drives.Loaded{Blank: true, WriteProtected: true, Cartridge: tape.Tape{Generation: 5}}), "This tape is write-protected.", "red tab", true, ""},
		"too new":            {inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 7}}), "tapeshelf cannot write to this tape.", "This is an LTO-7 tape, which the LTO-5 drive cannot use.", true, ""},
		"too old":            {inDrive(drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 4}}), "tapeshelf cannot write to this tape.", "which needs LTO-5 or newer. Nothing was written.", true, ""},
		"WORM":               {inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5, Variant: tape.VariantWORM}}), "tapeshelf cannot write to this tape.", "This is a WORM tape", true, ""},
		"blank for an own one": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5}})(r)
		}, "That's a blank tape.", "Nothing was written.", true, ""},
		"T004 for T006": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(ours("T004"))(r)
		}, "That's T004, PS4 Vol. 2.", "Nothing was written.", true, ""},
		"T006 for T006": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(drives.Loaded{Tape: "T006"})(r)
		}, "", "", false, ""},
		"one of ours, ejected": {func(r *app.TapeRequest) { r.Job.Wait.WrongTape, r.Job.Wait.WrongNumber = "PS4 Vol. 2", "T004" }, "That's T004, PS4 Vol. 2.", "It was ejected.", false, ""},
		"ejected":              {func(r *app.TapeRequest) { r.Job.Wait.WrongTape = "PS4" }, "That was “PS4”, not the right tape.", "It was ejected.", false, ""},
		// The job left it in the drive, and somebody has pressed "Eject now".
		"one of ours, kept and taken out": {func(r *app.TapeRequest) {
			r.Job.Wait.WrongTape, r.Job.Wait.WrongNumber, r.Job.Wait.Kept = "PS4 Vol. 2", "T004", "HU1 uuid"
		}, "", "", false, ""},
		// A job has used these, so nobody has inserted a wrong one.
		"used, of ours": {func(r *app.TapeRequest) {
			l := ours("T004")
			l.Used = true
			inDrive(l)(r)
		}, "T004, PS4 Vol. 2, is still in the drive.", "this job needs another one. It goes back into the case marked T004.", true, ""},
		"used, for T006": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			l := ours("T004")
			l.Used = true
			inDrive(l)(r)
		}, "T004, PS4 Vol. 2, is still in the drive.", "this job needs another one.", true, ""},
		"used and the right one": {func(r *app.TapeRequest) {
			wants(t, "T006", nothing)(r)
			inDrive(drives.Loaded{Tape: "T006", Used: true})(r)
		}, "", "", false, ""},
		"used and ejected": {func(r *app.TapeRequest) { r.Job.Wait.OutTape, r.Job.Wait.OutNumber = "PS4 Vol. 2", "T004" },
			"T004, PS4 Vol. 2, is out of the drive.", "That is all right: this job needs another one. It goes back into the case marked T004.", false, ""},
		"without an end of data": {leftNoEnd, "T004, PS4 Vol. 2, is out of the drive.",
			"this job needs another one. It goes back into the case marked T004. Do not repair it with another program: that can make files on it unreadable.", false, ""},
		"without an end of data, in the drive": {func(r *app.TapeRequest) {
			leftNoEnd(r)
			l := ours("T004")
			l.Used = true
			inDrive(l)(r)
		}, "T004, PS4 Vol. 2, is still in the drive.", "Do not repair it with another program", true, ""},
		"a used one that is not of the library": {func(r *app.TapeRequest) { r.Job.Wait.OutTape = "TEST" }, "“TEST” is out of the drive.", "this job needs another one.", false, ""},
	} {
		vm := newRequest(waitsFor(t, tt.change), golden.Now)
		if vm.Question != nil && vm.Wrong != nil {
			t.Errorf("%s: a tape that the job asks about is not wrong: %+v", name, vm.Wrong)
		}
		title, text, eject, erase := "", "", "", ""
		if w := vm.Wrong; w != nil {
			title, text, eject = w.Title, w.Text, w.Eject.URL
		}
		if q := vm.Question; q != nil {
			title, text, eject, erase = q.Lead, q.Text, q.Eject.URL, q.Type.URL
		}
		if title != tt.title || !strings.Contains(text, tt.text) || (eject == "/drives/HU10427XJK/eject") != tt.eject || erase != tt.erase {
			t.Errorf("%s: %q, %q, ejected at %q, erased at %q", name, title, text, eject, erase)
		}
		// Only a tape of tapeshelf can be read instead.
		if link := `href="` + routes.Recovery() + `"`; strings.Contains(html(t, Request(vm)), link) != (name == "another tapeshelf") {
			t.Errorf("%s: the link to read the tape is there or missing", name)
		}
		if !strings.HasPrefix(vm.Status, tt.title) {
			t.Errorf("%s: screen readers hear %q", name, vm.Status)
		}
	}
}

// While a drive calibrates a tape, the page asks for no other one, and shows no way to eject it.
func TestInsertWhileCalibrating(t *testing.T) {
	r := waitsFor(t, func(r *app.TapeRequest) {
		d := calibrating()
		r.Drive = &d
		r.Job.Wait.WrongTape = "PS4" // from before
	})
	vm := newRequest(r, golden.Now)
	if vm.Wrong != nil || vm.Title != "Calibrating a new tape" || vm.Kinds != nil || len(vm.Actions) == 0 {
		t.Errorf("%+v", vm)
	}
	golden.Check(t, "insert-calibrating", Request(vm))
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
		asked := name == "foreign" || name == "given-up" || name == "in-doubt" || name == "erase-no-end" || name == "another-tapeshelf"
		if has := strings.Contains(html(t, Request(newRequest(r, golden.Now))), "ERASE\""); has != asked {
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

// The title of the page says what somebody has to do, and asks for a tape only if the job needs one.
func TestInsertHead(t *testing.T) {
	t.Parallel()
	all := requests(t)
	all["cleaning itself"] = waitsFor(t, func(r *app.TapeRequest) {
		r.Job.Wait = &job.Wait{Reason: job.ReasonCleaning}
		r.Drive.State, r.Drive.Cleaning = drives.StateBusy, true
	})
	all["a cleaning cartridge in place of a tape"] = waitsFor(t, func(r *app.TapeRequest) { r.Drive.State, r.Drive.Cleaning = drives.StateBusy, true })
	all["a blank one is inside"] = waitsFor(t, inDrive(drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5}}))
	all["a tape is moving"] = waitsFor(t, func(r *app.TapeRequest) { r.Drive.State = drives.StateBusy })
	all["asked, and the tape is out"] = waitsFor(t, func(r *app.TapeRequest) { asks(foreign, asIs)(r); r.Drive.Loaded = nil })
	all["write-protected"] = waitsFor(t, inDrive(drives.Loaded{Blank: true, WriteProtected: true, Cartridge: tape.Tape{Generation: 5}}))
	for name, want := range map[string]struct{ head, title string }{
		"blank":                      {"Insert a tape", "Insert a blank LTO-5 tape"},
		"own":                        {"Insert a tape", "Insert T006"},
		"mockup":                     {"Insert a tape", "Insert a blank LTO-5 tape"},
		"write-protected":            {"Insert a tape", "Insert a blank LTO-5 tape"},
		"both":                       {"Insert a tape", "Insert a blank LTO-5 tape"},
		"foreign":                    {"Decide about this tape", "The tape in the drive has data on it"},
		"given-up":                   {"Decide about this tape", "The tape in the drive has data on it"},
		"in-doubt":                   {"Decide about this tape", "The tape in the drive has data on it"},
		"another-tapeshelf":          {"Decide about this tape", "The tape in the drive has data on it"},
		"asked, and the tape is out": {"Insert a tape", "Insert a blank LTO-5 tape"},
		"answered":                   {"The tape of this job", "There is nothing to insert now"},
		"cleaning":                   {"Clean the drive", "Insert a cleaning cartridge"},
		"cleaning itself":            {"The tape of this job", "The drive is cleaning itself"},
		"a cleaning cartridge in place of a tape": {"The tape of this job", "The drive is cleaning itself"},
		"a blank one is inside":                   {"The tape of this job", "There is a tape in the drive"},
		"a tape is moving":                        {"The tape of this job", "The drive is moving a tape"},
		"queued":                                  {"The tape of this job", "Not yet"},
		"running":                                 {"The tape of this job", "There is nothing to insert now"},
	} {
		r := all[name]
		if head, vm := newHead(r, golden.Now), newRequest(r, golden.Now); head.Title != want.head || vm.Title != want.title {
			t.Errorf("%s: %q above %q, want %+v", name, head.Title, vm.Title, want)
		}
	}
}

// The question is the same on the card of the job, and the card has nothing that looks like writing.
func TestQuestionOnTheCard(t *testing.T) {
	t.Parallel()
	a := fixture.Open(fixture.UsedTape)
	h := &Handler{app: a, now: func() time.Time { return golden.Now }}
	card, err := h.runningCard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	body := html(t, card)
	for _, want := range []string{"The tape in the drive has data on it", "Old backups", "18,204 files, 812 GB", "2016, 2017, laptop", `hx-post="/problems/6/resolve" hx-target="#jobs-running-card"`,
		`name="confirm" required pattern="ERASE"`, "Eject now", "Waiting for your decision", "Nothing is written until then."} {
		if !strings.Contains(body, want) {
			t.Errorf("the card lacks %q:\n%s", want, body)
		}
	}
	for _, wrong := range []string{"Insert the tape", "insert-tape", `role="progressbar"`, "0%"} {
		if strings.Contains(body, wrong) {
			t.Errorf("the card has %q:\n%s", wrong, body)
		}
	}
	golden.Check(t, "running-card-question", card)

	r := sampleRequest(t, fixture.UsedTape, 1)
	if l := TapeLink(r.Job); l.Label != "Decide about this tape" || l.Href != routes.JobInsertTape(1) {
		t.Errorf("the link is %+v", l)
	}
	if part := DonePart(r.Job); part != "" {
		t.Errorf("a job that has written nothing has done %s", part)
	}
	r.Job.Wait.Answer = "erase"
	if AsksAboutTape(r.Job) {
		t.Error("the job asks for an answer that it has got")
	}
}

// What the page promises about tapes of other programs is what the application does.
func TestKindsOfTapes(t *testing.T) {
	text := func(r app.TapeRequest) string {
		kinds := newRequest(r, golden.Now).Kinds
		return kinds[slices.IndexFunc(kinds, func(k TapeKindVM) bool { return k.Title == "Data from another program" })].Text
	}
	if got := text(requests(t)["own"]); !strings.Contains(got, "ejected, nothing written") {
		t.Errorf("for a tape with data: %q", got)
	}
	if got := text(requests(t)["blank"]); !strings.Contains(got, "only if you type ERASE") {
		t.Errorf("for a blank tape: %q", got)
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
	golden.CheckPage(t, "insert-page", body)
	for _, path := range []string{"/jobs/999/insert-tape", "/jobs/last/insert-tape"} {
		if rec := ask(h.Insert, "GET", "/jobs/{id}/insert-tape", path); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// Below the notification, the page says that a wrong tape sends a second one, and quotes it for a
// tape of the catalog.
func TestWrongSends(t *testing.T) {
	t.Parallel()
	told := func(change func(r *app.TapeRequest)) func(r *app.TapeRequest) {
		return func(r *app.TapeRequest) {
			r.Notified = &app.Notified{At: golden.Now}
			change(r)
		}
	}
	for name, tt := range map[string]struct {
		r    app.TapeRequest
		want string
	}{
		"the mockup":    {sampleRequest(t, fixture.Everyday, 58), "A wrong tape sends a second one: “That's T004, not blank. It goes back into the case marked T004.”"},
		"nothing wrong": {waitsFor(t, told(func(*app.TapeRequest) {})), "A wrong tape sends a second one."},
		"another tape for one of the catalog": {waitsFor(t, told(func(r *app.TapeRequest) {
			wants(t, "T008", nothing)(r)
			inDrive(drives.Loaded{Tape: "T004", Used: true})(r)
		})), "A wrong tape sends a second one: “That's T004, not T008. It goes back into the case marked T004.”"},
		"the right one": {waitsFor(t, told(func(r *app.TapeRequest) {
			wants(t, "T008", nothing)(r)
			inDrive(drives.Loaded{Tape: "T008"})(r)
		})), "A wrong tape sends a second one."},
		"ejected before": {waitsFor(t, told(func(r *app.TapeRequest) { r.Job.Wait.WrongTape, r.Job.Wait.WrongNumber = "PS4 Vol. 2", "T004" })),
			"A wrong tape sends a second one: “That's T004, not blank. It goes back into the case marked T004.”"},
		"a question":        {waitsFor(t, told(asks(foreign, asIs))), ""},
		"without a message": {waitsFor(t, func(*app.TapeRequest) {}), ""},
		"waits for a drive": {waitsFor(t, told(func(r *app.TapeRequest) { r.Job.Wait = &job.Wait{Reason: job.ReasonDrive} })), ""},
	} {
		if got := newSide(tt.r, golden.Now).Wrong; got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tt.want)
		}
	}
}
