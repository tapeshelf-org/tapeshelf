package overview

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

const gb = int64(1_000_000_000)

func day(month time.Month, d int) *time.Time {
	t := time.Date(2026, month, d, 12, 0, 0, 0, golden.Now.Location())
	return &t
}

// facts are those of the everyday library.
func facts(t *testing.T) app.Overview {
	t.Helper()
	o, err := fixture.Open(fixture.Everyday).Overview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func sampleCollection(t *testing.T, id string) collection.Collection {
	t.Helper()
	c, err := fixture.Open(fixture.Everyday).Collection(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return *c
}

// running returns the sample job after a change.
func running(t *testing.T, change func(j *job.Job)) job.Job {
	t.Helper()
	page, err := fixture.Open(fixture.Everyday).Jobs(t.Context(), []job.State{job.Running}, paging.Request{})
	if err != nil {
		t.Fatal(err)
	}
	j := page.Items[0]
	j.Steps = slices.Clone(j.Steps)
	change(&j)
	return j
}

// toStep makes a step the one that runs.
func toStep(name string) func(j *job.Job) {
	return func(j *job.Job) {
		state := job.StepDone
		for i := range j.Steps {
			if j.Steps[i].Name == name {
				j.Steps[i].State, state = job.StepRunning, job.StepPending
			} else {
				j.Steps[i].State = state
			}
		}
	}
}

// What the fragments look like without anything, and in states that no scenario has.
func TestFragments(t *testing.T) {
	golden.Check(t, "new-drives-none", NewDrives(newNewDrives(nil)))
	golden.Check(t, "collections-none", Collections(newCollections(nil, nil, nil, golden.Now)))
	golden.Check(t, "undecided-none", Undecided(newUndecided(app.Overview{})))
	golden.Check(t, "drives-none", Drives(newDrives(nil, nil)))
	golden.Check(t, "next-none", Next(newNext(app.Overview{}, golden.Now)))
	golden.Check(t, "tiles-none", Tiles(newTiles(app.Overview{})))

	insert := running(t, func(j *job.Job) { j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonBlankTape, Generation: 5} })
	golden.Check(t, "collections-waiting", Collections(newCollections([]collection.Collection{sampleCollection(t, "ps5")}, []job.Job{insert}, nil, golden.Now)))
	golden.Check(t, "next-due", Next(newNext(app.Overview{TapeChanges: []app.TapeChange{{Job: 57, Due: true, Tape: "T008", Name: "PS5 Vol. 3", Copy: 1}}}, golden.Now)))
}

func TestStatus(t *testing.T) {
	done := scan.Status{State: scan.Idle, FinishedAt: day(time.December, 17)}
	busy := done
	busy.State = scan.Walking
	for _, tt := range []struct {
		tapes, collections int
		last               scan.Status
		want               string
	}{
		{11, 6, done, "11 tapes · 6 collections · catalog synced Dec 17, 12:00"},
		{1, 1, busy, "1 tape · 1 collection · reading the storage folder now"},
		{0, 0, scan.Status{State: scan.Idle}, "0 tapes · 0 collections · the storage folder was not read yet"},
	} {
		o := app.Overview{Totals: app.Totals{Volumes: tt.tapes}}
		if got := newStatus(o, tt.collections, tt.last, golden.Now).Text; got != tt.want {
			t.Errorf("got  %s\nwant %s", got, tt.want)
		}
	}
}

func TestNewDrives(t *testing.T) {
	drive := func(g tape.Generation) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Serial: "CZ 1", Vendor: "HP", Model: "Ultrium", Generation: g}, State: drives.StateNew}
	}
	for _, tt := range []struct {
		name    string
		drive   app.NewDrive
		text    string
		buttons []string
	}{
		{"the first drive", app.NewDrive{Drive: drive(5)}, "connected.", []string{"Later"}},
		{
			"one that writes", app.NewDrive{Drive: drive(6), Others: []tape.Generation{5, 5}, Tapes: []app.DriveUse{{Generation: 5, Reads: true, Writes: true}}},
			"connected next to your LTO-5 drive. It reads your LTO-5 tapes and can add to them.", []string{"It replaces the old drive", "Later"},
		},
		{
			"one that reads some", app.NewDrive{Drive: drive(8), Others: []tape.Generation{5, 7}, Tapes: []app.DriveUse{{Generation: 5}, {Generation: 7, Reads: true, Writes: true}}},
			"connected next to your LTO-5 and LTO-7 drive. It can't read your LTO-5 tapes, so keep the old drive for them. It reads your LTO-7 tapes and can add to them.",
			[]string{"It replaces the old drive", "Later"},
		},
	} {
		d := newNewDrives([]app.NewDrive{tt.drive}).Drives[0]
		var buttons []string
		for _, a := range d.Actions {
			buttons = append(buttons, a.Label)
		}
		if d.Text != tt.text || !slices.Equal(buttons, tt.buttons) {
			t.Errorf("%s: %q with %q", tt.name, d.Text, buttons)
		}
	}
}

func TestTiles(t *testing.T) {
	for _, tt := range []struct {
		name string
		o    app.Overview
		want [4]string // value and note
		warn bool      // of what waits
	}{
		{"nothing", app.Overview{}, [4]string{"Nothing yet / the first tape is still to come", "Nothing / everything in your collections is on tape", "– / the first tape is still to come", "0 / none planned"}, false},
		{
			"all is well", app.Overview{CopyPlaces: []string{"Cellar", "Office"}, Totals: app.Totals{Volumes: 2, Copies: 2, OnTape: 2000 * gb, Blank: 4, Planned: 1}},
			[4]string{"2.00 TB / 2 volumes, plus 2 copies", "Nothing / everything in your collections is on tape", "None / every volume has a second copy", "4 / 1 planned"}, false,
		},
		{
			"too few tapes", app.Overview{
				MissingCopies: []app.MissingCopy{{Name: "A Vol. 1", Copy: 2}, {Name: "A Vol. 2", Copy: 2}},
				Totals:        app.Totals{Volumes: 1, OnTape: 1500 * gb, OneCopy: 1, OnlyAtHome: 1500 * gb, Waiting: gb, WaitingIn: 1, Blank: 2, Planned: 3, ToBuy: 3},
			},
			[4]string{"1.50 TB / 1 volume", "1.0 GB / in 1 collection", "1 of 1 volume / 1.50 TB has every copy in one place", "2 / all 2 planned · buy 3 more"}, true,
		},
	} {
		tiles := newTiles(tt.o).Tiles
		for i, want := range tt.want {
			if got := tiles[i].Value + " / " + tiles[i].Note; got != want {
				t.Errorf("%s: %s is %q, want %q", tt.name, tiles[i].Label, got, want)
			}
		}
		if tiles[1].Warn != tt.warn {
			t.Errorf("%s: the tile of what waits has Warn %t", tt.name, tiles[1].Warn)
		}
	}
}

func TestStateOfACollection(t *testing.T) {
	waits := func(id string, bytes int64, change func(c *collection.Collection)) collection.Collection {
		c := sampleCollection(t, id)
		c.Statistics.WaitingBytes = bytes
		if change != nil {
			change(&c)
		}
		return c
	}
	noCopies := func(c *collection.Collection) { c.Volumes = nil }
	queued := func(kind string, position int, automatic bool) []job.Job {
		return []job.Job{{ID: 60, Kind: kind, Collection: "retro-games", State: job.Queued, Position: position, Automatic: automatic}}
	}
	of := func(change func(j *job.Job)) []job.Job { return []job.Job{running(t, change)} }

	for _, tt := range []struct {
		name string
		c    collection.Collection
		jobs []job.Job
		want string // state / note / what there is to press
	}{
		{"writing", waits("ps5", 96*gb, noCopies), of(toStep(job.StepWrite)), "Writing now · 62% / PS5: 2 new items → Vol. 3 · about 6 min left, then read-back / Open job"},
		{"reading back", waits("ps5", 96*gb, noCopies), of(toStep(job.StepVerify)), "Reading back now · 62% / PS5: 2 new items → Vol. 3 · about 6 min left / Open job"},
		{"between steps", waits("ps5", 96*gb, noCopies), of(toStep("none")), "Running now / PS5: 2 new items → Vol. 3 / Open job"},
		{"paused", waits("ps5", 96*gb, noCopies), of(func(j *job.Job) { j.State = job.Paused }), "Paused · 62% / PS5: 2 new items → Vol. 3 / Open job"},
		{"waiting for a drive", waits("ps5", 96*gb, noCopies), of(func(j *job.Job) { j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonDrive} }), "Waiting for the drive · 62% / PS5: 2 new items → Vol. 3 / Open job"},
		{"the job of another collection", waits("photos", 0, nil), of(func(*job.Job) {}), "Nothing to add /  / "},
		{"nothing waits", waits("ps4", 0, nil), nil, "Nothing to add / Vol. 2 still needs copy 2 / "},
		{"below the threshold", waits("retro-games", 50*gb, nil), nil, "50 GB to add / waits for 200 GB · 150 GB to go / Start now anyway"},
		{"at the threshold", waits("retro-games", 200*gb, nil), nil, "200 GB to add / can go to tape now / Add to queue"},
		{"a volume is open", waits("ps5", gb, nil), nil, "1.0 GB to add / goes to Vol. 3 · Vol. 2 copy queued / Add to queue"},
		{"queued by hand", waits("retro-games", 50*gb, nil), queued("write", 3, false), "50 GB to add / waits for its turn / Queued · 3rd"},
		{"queued by the threshold", waits("retro-games", 630*gb, nil), queued("write", 1, true), "630 GB to add / over the 200 GB threshold, so queued / Queued · next"},
		{"only a copy is queued", waits("retro-games", 50*gb, nil), queued(copyJob, 1, true), "50 GB to add / waits for 200 GB · 150 GB to go / Start now anyway"},
		{"later", waits("retro-games", 50*gb, func(c *collection.Collection) { c.State = collection.Later }), nil, "Later / no tape is planned until you start it / Add to queue"},
		{"stopped", waits("retro-games", 50*gb, func(c *collection.Collection) { c.State = collection.Stopped }), nil, "Stopped / nothing more is written; the tapes stay / "},
		{"a snapshot without a date", waits("projects-docs", 0, nil), nil, "Nothing changed / no snapshot is scheduled / Snapshot now"},
		{
			"a snapshot with one", waits("projects-docs", gb, nil), []job.Job{{Collection: "projects-docs", State: job.Scheduled, ScheduledAt: day(time.December, 20)}},
			"1.0 GB changed / next snapshot Dec 20, in 2 days / Snapshot now",
		},
	} {
		vm := newState(tt.c, []collection.Collection{tt.c}, tt.jobs, golden.Now)
		if got := vm.State + " / " + vm.Note + " / " + vm.Pill + vm.Link.Label + vm.Action.Label; got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// The link comes from the totals of the collection, and beside whatever else the line says.
func TestLaterItemsInARow(t *testing.T) {
	for _, tt := range []struct {
		collection string
		later      int64
		want       string
	}{
		{"ps4", 0, "Vol. 2 still needs copy 2|"},
		{"ps4", 1, "Vol. 2 still needs copy 2|1 item for later /collections/ps4/items"},
		{"photos", 1200, "waits for 200 GB · 126 GB to go|1,200 items for later /collections/photos/items"},
		{"projects-docs", 0, "no snapshot is scheduled|"},
	} {
		c := sampleCollection(t, tt.collection)
		c.Statistics.LaterItems = tt.later
		row := newRow(c, nil, nil, nil, golden.Now)
		if got := strings.TrimSuffix(row.Note+"|"+row.Later.Label+" "+row.Later.Href, " "); got != tt.want {
			t.Errorf("%s with %d: %q, want %q", tt.collection, tt.later, got, tt.want)
		}
	}
}

func TestVolumes(t *testing.T) {
	written, queued := library.Copy{Number: 1, State: library.CopyWritten, Tape: "T001"}, library.Copy{Number: 2, State: library.CopyQueued, Tape: "T101"}
	missing, lost := library.Copy{Number: 2, State: library.CopyPlanned}, library.Copy{Number: 1, State: library.CopyLost, Tape: "T001"}
	second := library.Copy{Number: 2, State: library.CopyWritten, Tape: "T101"}
	inDrive := []drives.Drive{{Loaded: &drives.Loaded{Tape: "T101"}}}

	for _, tt := range []struct {
		name   string
		state  library.VolumeState
		copies []library.Copy
		drives []drives.Drive
		want   string // code / badge / tone / meaning
	}{
		{"all copies", library.VolumeClosed, []library.Copy{written, second}, nil, "T001 / 2/2 / ok / 2 of 2 copies"},
		{"the only one", library.VolumeClosed, []library.Copy{written}, nil, "T001 / 1/1 /  / 1 of 1 copy"},
		{"open", library.VolumeOpen, []library.Copy{written, missing}, nil, "T001 / 1/2 /  / 1 of 2 copies, the others follow when it is full"},
		{"a copy is missing", library.VolumeClosed, []library.Copy{written, missing}, nil, "T001 / 1/2 / bad / 1 of 2 copies"},
		{"a copy is queued", library.VolumeClosed, []library.Copy{written, queued}, nil, "T001 / 1/2 / bad / 1 of 2 copies, the next one is queued"},
		{"one is lost", library.VolumeOpen, []library.Copy{lost, second}, nil, "T101 / 1/2 / bad / 1 of 2 copies"},
		{"all are lost", library.VolumeClosed, []library.Copy{lost}, nil, " / 0/1 / bad / 0 of 1 copy"},
		{"the second is in the drive", library.VolumeClosed, []library.Copy{written, second}, inDrive, "T101 / 2/2 / ok / 2 of 2 copies"},
	} {
		p := newVolume(library.Volume{Number: 1, State: tt.state, Copies: tt.copies}, tt.drives)
		if got := strings.Join([]string{p.Code, p.Badge, string(p.BadgeTone), p.BadgeMeaning}, " / "); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
		if (p.NoteStrong != "") != (tt.drives != nil) {
			t.Errorf("%s: the note in bold is %q", tt.name, p.NoteStrong)
		}
	}

	// A volume whose files are in another one is not shown.
	c := collection.Collection{Kind: collection.Archive, Volumes: []library.Volume{
		{Number: 1, State: library.VolumeReplaced, Copies: []library.Copy{written}}, {Number: 2, State: library.VolumeOpen, Copies: []library.Copy{second}},
	}}
	if row := newRow(c, nil, nil, nil, golden.Now); len(row.Volumes) != 1 || !strings.HasPrefix(row.Facts, "1 volume ·") {
		t.Errorf("with a replaced volume: %+v", row)
	}
}

func TestUndecided(t *testing.T) {
	for names, want := range map[string]string{
		"":          " / ",
		"a":         "1 folder isn't in any collection / a · 1.0 GB",
		"a b c d e": "5 folders aren't in any collection / a, b, c, d, 1 more · 1.0 GB",
	} {
		o := app.Overview{Totals: app.Totals{UndecidedBytes: gb}}
		for name := range strings.FieldsSeq(names) {
			o.Undecided = append(o.Undecided, storage.Node{Name: name})
		}
		if vm := newUndecided(o); vm.Title+" / "+vm.Facts != want {
			t.Errorf("%q: %+v, want %s", names, vm, want)
		}
	}
}

func TestNext(t *testing.T) {
	entries := func(vm NextVM) string {
		var lines []string
		for _, e := range vm.Entries {
			line := e.Title + " / " + e.Text
			if press := e.Link.Label + e.Action.Label; press != "" {
				line += " / " + press
			}
			lines = append(lines, line)
		}
		return strings.Join(append(lines, vm.More), "\n")
	}
	blank := func(id string, in time.Duration) app.TapeChange {
		return app.TapeChange{Tape: id, Blank: true, In: in, Name: "A Vol. 1", Copy: 1}
	}
	missing := app.MissingCopy{Name: "A Vol. 1", Copy: 2, From: "T001"}
	for _, tt := range []struct {
		name string
		o    app.Overview
		want string
	}{
		{"times count from the change before", app.Overview{TapeChanges: []app.TapeChange{blank("T001", time.Hour), blank("T002", 3*time.Hour)}},
			"In about 1 h: insert a blank tape / it becomes T001, A Vol. 1. You'll get a notification.\nThen, about 2 h later: another blank tape / it becomes T002, A Vol. 1\n"},
		{"without estimates", app.Overview{TapeChanges: []app.TapeChange{blank("T001", 0), blank("T002", 0)}},
			"Next: insert a blank tape / it becomes T001, A Vol. 1. You'll get a notification.\nThen: another blank tape / it becomes T002, A Vol. 1\n"},
		{"the job waits", app.Overview{TapeChanges: []app.TapeChange{{Due: true, Tape: "T008", Name: "A Vol. 3", Copy: 1}}},
			"Now: insert T008 / A Vol. 3 / Insert the tape\n"},
		{"more than three", app.Overview{TapeChanges: slices.Repeat([]app.TapeChange{{Tape: "T001", Name: "A"}}, 4)},
			"Next: insert T001 / A. You'll get a notification.\nThen: T001 / A\nThen: T001 / A\n1 more tape after that."},
		{"one tape for one copy", app.Overview{MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{ToBuy: 1}},
			"Buy 1 blank tape / A Vol. 1 still needs its copy 2\n"},
		{"several tapes", app.Overview{MissingCopies: []app.MissingCopy{missing, missing}, Totals: app.Totals{Planned: 3, Blank: 1, ToBuy: 4}},
			"Buy 4 blank tapes / the queue needs 3, 2 copies are missing, and you have 1\n"},
		{"a copy that can be made", app.Overview{MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{Blank: 2}},
			"Make copy 2 of A Vol. 1 /  / Copy the tape\n"},
		{"tapes to check", app.Overview{ChecksDue: []library.Tape{
			{ID: "T001", Name: "A Vol. 1", Copy: 1, FormattedAt: *day(time.January, 2)}, {ID: "T101", Name: "A Vol. 1", Copy: 2, CheckedAt: day(time.March, 4)},
		}}, "Check A Vol. 1 / T001 was not read back since it was formatted on Jan 2 / Add to queue\nCheck copy 2 of A Vol. 1 / T101 was last read back on Mar 4 / Add to queue\n"},
	} {
		if got := entries(newNext(tt.o, golden.Now)); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// A copy says what it is, and the trip that takes it along.
func TestNextWithTheSampleData(t *testing.T) {
	vm := newNext(facts(t), golden.Now)
	if e := vm.Entries[2]; e.Text != "it becomes T106, copy 2 of PS5 Vol. 2, for the trip on Dec 24" || !strings.HasSuffix(e.Title, "T006 and a blank tape") {
		t.Errorf("the copy: %+v", e)
	}
}

func TestDrives(t *testing.T) {
	list := []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "HU1"}, State: drives.StateIdle}, {DriveInfo: tape.DriveInfo{Serial: "HU2"}, State: drives.StateNew}}
	paused := running(t, func(j *job.Job) { j.State, j.Drive, j.HoldsDrive = job.Paused, "HU1", true })
	vm := newDrives(list, []job.Job{paused})
	if d := vm.Drives[0]; d.State != "Paused" || d.Job != "job #57, 62%" {
		t.Errorf("the drive of a paused job: %+v", d)
	}
	if d := vm.Drives[1]; d.State != "New" || d.Tape != "" || d.Job != "not set up yet" {
		t.Errorf("a new drive: %+v", d)
	}
	if want := "PS5: 2 new items → Vol. 3: Paused."; vm.Status != want {
		t.Errorf("the status is %q, want %q", vm.Status, want)
	}
}
