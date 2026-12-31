package recovery

import (
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func notSeen(p *app.RecoveryPlan) {
	p.NotSeen = []string{"/storage/photos/2020", "/storage/photos/2021", "/storage/photos/2022"}
}

func otherSuspect(p *app.RecoveryPlan) { p.Others[0].Tape.Suspect = true }
func notFull(p *app.RecoveryPlan)      { p.Tape.Full, p.Copies = false, nil }
func packed(p *app.RecoveryPlan)       { p.Tape.Trip = 7 }
func inPlaceOf(p *app.RecoveryPlan)    { p.Tape.Replaces = "T003" }
func unlisted(p *app.RecoveryPlan)     { p.Tape.Unlisted = true }

// nothing makes a tape of which the catalog knows no file.
func nothing(p *app.RecoveryPlan) {
	p.Files, p.OnNAS, p.OnTapes, p.Nowhere = catalog.Amount{}, catalog.Amount{}, catalog.Amount{}, catalog.Amount{}
}

func goesTo(d data, place string) data {
	d.trips = []library.Trip{{ID: 7, To: place}}
	return d
}

func text(t *testing.T, c templ.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The last question before nothing can undo it says what nobody knows, and nothing more if everything is known.
func TestConfirmDestroyed(t *testing.T) {
	t.Parallel()
	confirm := func(changes ...func(*app.RecoveryPlan)) string {
		for _, r := range newLost(of(t, fixture.Everyday, "T005", changes...), golden.Now).Ask.Reasons {
			if r.Value == string(library.Destroyed) {
				return r.Do.MarkAlone.Confirm
			}
		}
		t.Fatal("nobody can mark the tape as destroyed")
		return ""
	}
	if got := confirm(); got != "Mark T005 as destroyed? Nothing can undo this." {
		t.Errorf("without a doubt: %q", got)
	}
	got := confirm(notSeen, unlisted)
	for _, want := range []string{"could not look into /storage/photos/2020 and 2 more", "T005 can have files that the catalog does not know", "Nothing can undo this."} {
		if !strings.Contains(got, want) {
			t.Errorf("the question is %q, want %q", got, want)
		}
	}
}

// Everything that speaks against "you still have everything" is on the page.
func TestLostDoubts(t *testing.T) {
	nothingGone := func(p *app.RecoveryPlan) { p.OnNAS, p.Nowhere, p.Folders = p.Files, catalog.Amount{}, nil }
	one := catalog.Amount{Files: 1, Bytes: 1}
	oneGone := func(p *app.RecoveryPlan) { p.OnNAS.Files, p.Nowhere = p.Files.Files-1, one }
	for _, tt := range []struct {
		name    string
		d       data
		kind    ui.BoxKind
		has     []string
		hasNot  []string
		rebuild bool // whether the page offers it
	}{
		{"all on the NAS", of(t, fixture.Everyday, "T005", nothingGone), ui.BoxOk, []string{"you still have everything"}, []string{"As far as", "gets no more files"}, true},
		{"one gone", of(t, fixture.Everyday, "T005", oneGone), ui.BoxBad, []string{"1 of the 24,310 files on T005 exists nowhere else."}, []string{"you still have everything"}, true},
		{
			"nobody knows all of it", of(t, fixture.Everyday, "T005", nothingGone, unlisted), ui.BoxWarn,
			[]string{"Nobody knows everything that is on T005", "The numbers here are only about the files that it knows."}, []string{"you still have everything"}, true,
		},
		{
			"some gone and nobody knows all of it", of(t, fixture.Everyday, "T005", oneGone, unlisted), ui.BoxBad,
			[]string{"1 of the 24,310 files on T005 exists nowhere else.", "T005 can have files that the catalog does not know"}, nil, true,
		},
		{
			"not seen", of(t, fixture.Everyday, "T005", nothingGone, notSeen), ui.BoxWarn,
			[]string{"As far as tapeshelf knows", "could not look into /storage/photos/2020 and 2 more"}, []string{"you still have everything"}, true,
		},
		{
			"some gone and not seen", of(t, fixture.Everyday, "T005", notSeen), ui.BoxBad,
			[]string{"109 of the 24,310 files on T005 exist nowhere else", "could not look into"}, []string{"As far as"}, true,
		},
		{
			"suspect copy", of(t, fixture.Everyday, "T001", otherSuspect), ui.BoxWarn,
			[]string{"As far as tapeshelf knows", "T101 has to be checked itself"}, []string{"you still have everything", "was read back"}, true,
		},
		{
			"scan running", of(t, fixture.Everyday, "T005", nothingGone, noEstimate), ui.BoxWarn,
			[]string{"As far as tapeshelf knows", "has not come to its end, so this can still change"}, nil, true,
		},
		{
			"lacks files", of(t, fixture.Everyday, "T001", lacks), ui.BoxWarn,
			[]string{"T001 itself lacks 3 files of its volume", `href="/tapes/T001/missing"`}, nil, true,
		},
		{"still open", of(t, fixture.Everyday, "T005", notFull), ui.BoxBad, []string{"because T005 was still open"}, nil, true},
		{
			"packed", goesTo(of(t, fixture.Everyday, "T005", packed), "family-house"), ui.BoxBad,
			[]string{"packed for the trip to Family house", "The trip to Family house does not wait for T005"}, []string{"last seen"}, true,
		},
		{
			"snapshots", of(t, fixture.Migration, "T009"), ui.BoxBad,
			[]string{"No other tape has the last snapshot.", "The 3 snapshots on T009 are on no other tape.", "What only T009 has comes back if it turns up."}, []string{"Show you the plan", "can go on the new tape"}, false,
		},
		{"unfinished new tape", of(t, fixture.Everyday, "T005", inPlaceOf), ui.BoxBad, nil, []string{"Show you the plan"}, false},
		{
			"found", of(t, fixture.Everyday, "T005", rebuilds, inPlace), ui.BoxBad,
			[]string{"T005 counts, and a new tape is made all the same", "Job #62 goes on. When T012 is complete", "cancel the job"}, nil, false,
		},
	} {
		vm := newLost(tt.d, golden.Now)
		page := text(t, Lost(vm))
		for _, want := range tt.has {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page does not say %q", tt.name, want)
			}
		}
		for _, not := range tt.hasNot {
			if strings.Contains(page, not) {
				t.Errorf("%s: the page says %q", tt.name, not)
			}
		}
		if vm.Safe.Kind != tt.kind {
			t.Errorf("%s: the box is %q", tt.name, vm.Safe.Kind)
		}
		if got := vm.Ask.Reasons[0].Do.RebuildURL != ""; got != tt.rebuild {
			t.Errorf("%s: the page offers to rebuild: %t", tt.name, got)
		}
	}
}

// A page says why there is no button, what each button leaves out and what to buy.
func TestRebuildSays(t *testing.T) {
	wasRead := func(p *app.RecoveryPlan) { p.Damage = &library.Damage{Reading: catalog.Reading{Readable: p.Files}} }
	refused := func(p *app.RecoveryPlan) { p.Refused = "The staging folder has no room for the files of T005." }
	tooOld := func(p *app.RecoveryPlan) { p.CannotRead = []string{"T101"} }
	twoAway := func(p *app.RecoveryPlan) {
		other := p.Others[0]
		other.Tape.ID, other.Files = "T103", 4
		p.Others = append(p.Others, other)
		p.Files.Files += 4
	}
	shelf := func(blank, planned int) func(*app.RecoveryPlan) {
		return func(p *app.RecoveryPlan) { p.Blank, p.BlankPlanned = &blank, planned }
	}
	noDrive := func(d data) data { d.cannotRead = true; return d }
	for _, tt := range []struct {
		name    string
		d       data
		actions []string
		has     []string
		hasNot  []string
	}{
		{"nobody knows all of it", of(t, fixture.Everyday, "T005", unlisted), nil, []string{"Check T005 first", "T005 can have files that the catalog does not know"}, []string{"Rebuild now"}},
		{"damaged, and nobody knows all of it", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted), []string{"Rebuild now"}, []string{"T005 can have files that the catalog does not know", "So check the tape first", "Then rebuild it."}, nil},
		{"damaged, and nobody knows any of it", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, nothing), nil, []string{"Nobody knows everything that is on T005", "So check the tape first", "Add a check to the queue</button>"}, []string{"Rebuild now"}},
		{"damaged, and a check has learned nothing", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, nothing, wasRead), nil, []string{"not all of them can be read", "Add a check to the queue</button>"}, []string{"Rebuild now"}},
		{"lost, and nobody knows any of it", of(t, fixture.Everyday, "T005", is(library.Lost), unlisted, nothing), nil, []string{"Nobody knows everything that is on T005"}, []string{"Rebuild now", "Add a check to the queue"}},
		{"nobody knows any of it, and too old", noDrive(of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, nothing)), nil, []string{"No drive here can read T005, so it cannot be checked."}, []string{"Add a check to the queue</button>"}},
		{"damaged, and a check has learned a part", of(t, fixture.Everyday, "T005", is(library.Damaged), unlisted, wasRead), []string{"Rebuild now"}, []string{"not all of them can be read", "Clean the drive and check the tape again."}, []string{"So check the tape first"}},
		{"lost, and nobody knows all of it", of(t, fixture.Everyday, "T005", is(library.Lost), unlisted), []string{"Rebuild now"}, []string{"T005 can have files that the catalog does not know"}, []string{"So check the tape first"}},
		{"refused", of(t, fixture.Everyday, "T005", is(library.Lost), refused), nil, []string{"This cannot be done now", "The staging folder has no room"}, []string{"Rebuild now"}},
		{"too old", of(t, fixture.Everyday, "T001", is(library.Lost), tooOld), []string{"Rebuild now"}, []string{"No drive here can read T101, so the new tape does not get 9 files"}, nil},
		{
			"the tape itself is too old", noDrive(of(t, fixture.Everyday, "T005", is(library.Damaged))), []string{"Rebuild now"},
			[]string{"No drive here can read T005, so it cannot be checked.", "so the job takes nothing from it. Nothing else has 109 files of it, so keep T005 safe."},
			[]string{"Add a check to the queue", "asks you to insert it"},
		},
		{"too old and suspect", noDrive(of(t, fixture.Everyday, "T005", suspect)), nil, []string{"T005 has to be checked first", "No drive here can read T005, so it cannot be checked."}, []string{"Add a check to the queue"}},
		{"too old and read once", noDrive(of(t, fixture.Everyday, "T001")), []string{"Rebuild now", "Wait for T101"}, []string{"No drive here can read T001, so the job takes nothing from it."}, []string{"The job reads them once more"}},
		{
			"one away", of(t, fixture.Everyday, "T001", is(library.Lost)), []string{"Rebuild now", "Wait for T101"},
			[]string{"Without T101, the new tape gets 12,894 files. The other 9 files can follow the next time T101 is in the drive. Until then, nothing else has them.", "asks for T101, copy 2 at Family house"}, nil,
		},
		{
			"two away", of(t, fixture.Everyday, "T001", is(library.Lost), twoAway), []string{"Rebuild now", "Wait for T101 and T103"},
			[]string{"Without T101 and T103, the new tape gets 12,894 files. The other 13 files can follow the next time these tapes are in the drive."}, nil,
		},
		{"enough", of(t, fixture.Everyday, "T005", is(library.Lost), shelf(3, 2)), []string{"Rebuild now"}, []string{"you have 3 blank LTO-5 tapes, and the jobs in the queue need 2 of them: enough for this one"}, nil},
		{"short", of(t, fixture.Everyday, "T005", is(library.Lost), shelf(1, 2)), []string{"Rebuild now"}, []string{"you have 1 blank LTO-5 tape, and the jobs in the queue need 2 of them: buy 2 blank LTO-5 tapes"}, nil},
		{"none", of(t, fixture.Everyday, "T005", is(library.Lost), shelf(0, 0)), []string{"Rebuild now"}, []string{"you have 0 blank LTO-5 tapes: buy 1 blank LTO-5 tape"}, nil},
		{
			"nobody has counted", of(t, fixture.Everyday, "T005", is(library.Lost), noEstimate), []string{"Rebuild now"},
			[]string{"Nobody has counted yours", `href="/tapes"`}, []string{"enough for this one"},
		},
		{"not seen", of(t, fixture.Everyday, "T005", is(library.Lost), notSeen), []string{"Rebuild now"}, []string{"could not look into"}, nil},
		{"still open", of(t, fixture.Everyday, "T005", is(library.Lost), notFull), []string{"Rebuild now"}, []string{"a rebuilt tape gets no more files"}, nil},
		{"snapshots", of(t, fixture.Migration, "T009", is(library.Damaged)), nil, []string{"Your folders are not safe on a tape now", "See the snapshots"}, []string{"Rebuild now", "until the volume is rebuilt"}},
		{"unfinished new tape", of(t, fixture.Everyday, "T005", is(library.Damaged), inPlaceOf), nil, []string{"T005 was never complete", `href="/tapes/T003/rebuild"`}, []string{"Rebuild now"}},
		{"found", of(t, fixture.Everyday, "T005", rebuilds, inPlace), nil, []string{"Job #62 rebuilds this volume", "The new tape is T012.", "T005 counts"}, []string{"Rebuild now"}},
	} {
		vm := newRebuild(tt.d, golden.Now)
		page := text(t, Rebuild(vm))
		var labels []string
		for _, a := range vm.Actions {
			labels = append(labels, a.Label)
		}
		if strings.Join(labels, "|") != strings.Join(tt.actions, "|") {
			t.Errorf("%s: the buttons are %q", tt.name, labels)
		}
		for _, want := range tt.has {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page does not say %q", tt.name, want)
			}
		}
		for _, not := range tt.hasNot {
			if strings.Contains(page, not) {
				t.Errorf("%s: the page says %q", tt.name, not)
			}
		}
	}
}

// The state of the job is a part of its own, so that a job that writes does not load everything.
func TestJobRebuilding(t *testing.T) {
	waits := job.Job{ID: 62, State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T101"}}
	for _, tt := range []struct {
		name        string
		j           *job.Job
		state, text string
	}{
		{"none", nil, "", ""},
		{"queued", &job.Job{ID: 62, State: job.Queued}, "In the queue", ""},
		{"writes", &job.Job{ID: 62, State: job.Running, Steps: []job.Step{{State: job.StepRunning, Detail: "Writing T012"}}}, "Running", "Writing T012"},
		{"waits", &waits, "Waiting for a tape", "Insert T101"},
	} {
		vm := newJob("T005", tt.j)
		if vm.ID != "recovery-job-T005" || !strings.HasPrefix(vm.State, tt.state) || (tt.state == "") != (vm.State == "") || !strings.Contains(vm.Text, tt.text) {
			t.Errorf("%s: %+v", tt.name, vm)
		}
	}
}

// Keeping two copies asks here as on the page of the tape. Snapshots have a page for it.
func TestKeepTwoCopies(t *testing.T) {
	photos := newKeepTwo(of(t, fixture.Everyday, "T005"))
	if photos.Title == "" || photos.Button.Label == "" || photos.Button.Target != "#recovery-lost-T005" || photos.Button.Confirm == "" || len(photos.Links) != 0 {
		t.Errorf("photos: %+v", photos)
	}
	snapshots := newKeepTwo(of(t, fixture.Everyday, "T009"))
	if snapshots.Title == "" || snapshots.Button.Label != "" || len(snapshots.Links) != 1 || snapshots.Links[0].Href != routes.CollectionSettings("projects-docs") {
		t.Errorf("snapshots: %+v", snapshots)
	}
	if ps5 := newKeepTwo(of(t, fixture.Everyday, "T001")); ps5.Title != "" {
		t.Errorf("a collection with two copies: %+v", ps5)
	}
}

// The time of a rebuild has every step, because one drive does one after the other
// (tapeshelf-cqg.30).
func TestTimes(t *testing.T) {
	t.Parallel()
	read := func(tape string, minutes int, away bool) app.RebuildRead {
		return app.RebuildRead{Tape: tape, Takes: time.Duration(minutes) * time.Minute, Away: away}
	}
	plan := func(reads ...app.RebuildRead) app.RecoveryPlan {
		return app.RecoveryPlan{Read: reads, Write: 4 * time.Hour, Check: 3 * time.Hour}
	}
	for _, tt := range []struct {
		name string
		plan app.RecoveryPlan
		want string
	}{
		{"every source", plan(read("T001", 170, false), read("", 35, false), read("T101", 2, false)), "about 3 h to read T001, the NAS and T101, then about 4 h to write, then about 3 h to read it back"},
		{"only the NAS", plan(read("", 35, false)), "about 35 min to read the NAS, then about 4 h to write, then about 3 h to read it back"},
		{"a copy that is away", plan(read("", 35, false), read("T101", 5, true)), "about 35 min to read the NAS, then about 4 h to write, then about 3 h to read it back"},
		{"nothing to read before", plan(), "about 4 h to write, then about 3 h to read it back"},
		{"a source that nobody can time", plan(read("T050", 0, false), read("", 35, false)), ""},
		{"no drive", app.RecoveryPlan{Read: []app.RebuildRead{read("", 35, false)}}, ""},
	} {
		if got := times(tt.plan); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	// Only the plan of the rebuild offers to wait for a copy, so only it says what that adds.
	for _, tt := range []struct {
		name string
		plan app.RecoveryPlan
		want string
	}{
		{"a copy that is away", plan(read("", 35, false), read("T101", 5, true), read("T102", 3, true)), "about 35 min to read the NAS, then about 4 h to write, then about 3 h to read it back. Waiting for T101 and T102 adds about 8 min of reading."},
		{"nothing away", plan(read("", 35, false)), "about 35 min to read the NAS, then about 4 h to write, then about 3 h to read it back"},
		{"a copy away that nobody can time", plan(read("", 35, false), read("T050", 0, true)), "about 35 min to read the NAS, then about 4 h to write, then about 3 h to read it back"},
		{"no drive", app.RecoveryPlan{Read: []app.RebuildRead{read("T101", 5, true)}}, ""},
	} {
		if got := timesWithWait(tt.plan); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
