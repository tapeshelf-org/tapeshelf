package overview

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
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
	golden.Check(t, "collections-none", Collections(newCollections(rowData{now: golden.Now})))
	golden.Check(t, "undecided-none", Undecided(newUndecided(app.Overview{})))
	golden.Check(t, "drives-none", Drives(newDrives(nil, nil, golden.Now)))
	golden.Check(t, "next-none", Next(newNext(app.Overview{}, golden.Now)))
	golden.Check(t, "tiles-none", Tiles(newTiles(app.Overview{})))

	insert := running(t, func(j *job.Job) { j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonBlankTape, Generation: 5} })
	golden.Check(t, "collections-waiting", Collections(newCollections(rowData{all: []collection.Collection{sampleCollection(t, "ps5")}, jobs: []job.Job{insert}, now: golden.Now})))
	golden.Check(t, "next-due", Next(newNext(app.Overview{TapeChanges: []app.TapeChange{{Job: 57, Due: true, Tape: "T008", Name: "PS5 Vol. 3", Copy: 1}}}, golden.Now)))
}

func TestTapeLeaves(t *testing.T) {
	t.Parallel()
	d := drives.Drive{
		DriveInfo: tape.DriveInfo{Serial: "HU 1", Generation: 5}, State: drives.StateIdle, Role: drives.RoleAll,
		Loaded: &drives.Loaded{Tape: "T008", Stay: "abc", Leaving: drives.Leaving{At: golden.Now.Add(30 * time.Minute)}},
	}
	var body strings.Builder
	if err := Drives(newDrives([]drives.Drive{d}, nil, golden.Now)).Render(t.Context(), &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Comes out at 21:54, because no job needs it.",
		`hx-action="/drives/HU%201/keep" hx-method="post" hx-target="#overview-drives"`,
		`hx-vals="{&#34;stay&#34;:&#34;abc&#34;}"`,
		`aria-label="Keep it in, HU 1">Keep it in</button>`,
	} {
		if !strings.Contains(body.String(), want) {
			t.Errorf("Overview lacks %q:\n%s", want, body.String())
		}
	}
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
		o := app.Overview{Collections: tt.collections, Totals: app.Totals{Volumes: tt.tapes}}
		if got := newStatus(o, tt.last, golden.Now).Text; got != tt.want {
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
		{"the first drive", app.NewDrive{Drive: drive(5)}, "connected.", []string{"Use this drive", "Later"}},
		{
			"one that writes", app.NewDrive{Drive: drive(6), Others: []tape.Generation{5, 5}, Tapes: []app.DriveUse{{Generation: 5, Reads: true, Writes: true}}},
			"connected next to your LTO-5 drives. It reads your LTO-5 tapes and can add to them.", []string{"It replaces the old drives", "Later"},
		},
		{
			"one that reads some", app.NewDrive{Drive: drive(8), Others: []tape.Generation{5, 7}, Tapes: []app.DriveUse{{Generation: 5}, {Generation: 7, Reads: true, Writes: true}}},
			"connected next to your LTO-5 and LTO-7 drives. It reads your LTO-7 tapes and can add to them. | It can't read your LTO-5 tapes, so keep a drive that does for as long as you need them.",
			[]string{"It replaces the old drives", "Later"},
		},
		{
			"one that only reads", app.NewDrive{Drive: drive(7), Others: []tape.Generation{5}, Tapes: []app.DriveUse{{Generation: 5, Reads: true}}, HasPlan: true},
			"connected next to your LTO-5 drive. It reads all your LTO-5 tapes but can't add to them, so a few collections will change how they grow.",
			[]string{"It replaces the old drive", "Later"},
		},
	} {
		d := newNewDrives([]app.NewDrive{tt.drive}).Drives[0]
		var buttons []string
		for _, a := range d.Actions {
			buttons = append(buttons, a.Label)
		}
		if d.Warn != "" {
			d.Text += " | " + d.Warn
		}
		if see := map[bool]string{false: "/settings/drives", true: "/migration?generation=7"}[tt.drive.HasPlan]; d.SeeURL != see {
			t.Errorf("%s: what changes is at %s, want %s", tt.name, d.SeeURL, see)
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
		{"nothing", app.Overview{}, [4]string{"Nothing yet / the first tape is still to come", "Nothing / there are no collections yet", "– / the first tape is still to come", "0 / none planned"}, false},
		{
			"all is well", app.Overview{Collections: 1, CopyPlaces: []string{"Cellar", "Office"}, Totals: app.Totals{Volumes: 2, Copies: 2, OnTape: 2000 * gb, BlankTapes: app.BlankTapes{Blank: 4, Planned: 1}}},
			[4]string{"2.00 TB / 2 volumes, plus 2 copies", "Nothing / everything in your collections is on tape", "None / every volume has a second copy", "4 / 1 planned"}, false,
		},
		{
			"too few tapes", app.Overview{
				MissingCopies: []app.MissingCopy{{Name: "A Vol. 1", Copy: 2}, {Name: "A Vol. 2", Copy: 2}},
				Totals:        app.Totals{Volumes: 1, OnTape: 1500 * gb, OneCopy: 1, OnlyAtHome: 1500 * gb, Waiting: gb, WaitingIn: 1, BlankTapes: app.BlankTapes{Blank: 2, Planned: 3, ForCopies: 2, ToBuy: 3}},
			},
			[4]string{"1.50 TB / 1 volume", "1.0 GB / in 1 collection", "1 of 1 volume / 1.50 TB has every copy in one place", "2 / all 2 planned · buy 3 more"}, true,
		},
		{
			"only a tape to spare, and something for later", app.Overview{Collections: 2, Totals: app.Totals{Volumes: 1, OnTape: gb, OneCopy: 1, Later: 38 * gb, BlankTapes: app.BlankTapes{Blank: 1, Planned: 1, ToBuy: 1, Spare: 1}}},
			[4]string{"1.0 GB / 1 volume", "Nothing / 38 GB stays off tape for now", "1 of 1 volume / ", "1 / all 1 planned · buy 1 more to spare"}, false,
		},
		{
			"nobody has counted", app.Overview{Collections: 2, Totals: app.Totals{Volumes: 1, OnTape: gb, OneCopy: 1, Waiting: gb, WaitingIn: 2, BlankTapes: app.BlankTapes{NotCounted: true, Planned: 1, ForWaiting: 2}}},
			[4]string{"1.0 GB / 1 volume", "1.0 GB / in 2 collections", "1 of 1 volume / ", "– / not counted yet · 3 needed"}, true,
		},
		{
			"a blank tape in the drive that nobody has counted", app.Overview{Collections: 1, Totals: app.Totals{Volumes: 1, OnTape: gb, OneCopy: 1, BlankTapes: app.BlankTapes{InDrives: 1}}},
			[4]string{"1.0 GB / 1 volume", "Nothing / everything in your collections is on tape", "1 of 1 volume / ", "0 / 1 is in a drive · none planned"}, false,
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
		why  collection.NotQueued
		want string // state / note / what there is to press
	}{
		{"writing", waits("ps5", 96*gb, noCopies), of(toStep(job.StepWrite)), collection.NotQueued{}, "Writing now · 62% / 2 new items → Vol. 3 · about 6 min left, then read-back / Open job"},
		{"reading back", waits("ps5", 96*gb, noCopies), of(toStep(job.StepVerify)), collection.NotQueued{}, "Reading back now · 62% / 2 new items → Vol. 3 · about 6 min left / Open job"},
		{"between steps", waits("ps5", 96*gb, noCopies), of(toStep("none")), collection.NotQueued{}, "Running now / 2 new items → Vol. 3 / Open job"},
		{"paused", waits("ps5", 96*gb, noCopies), of(func(j *job.Job) { j.State = job.Paused }), collection.NotQueued{}, "Paused · 62% / 2 new items → Vol. 3 / Open job"},
		{"waiting for a drive", waits("ps5", 96*gb, noCopies), of(func(j *job.Job) { j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonDrive} }), collection.NotQueued{}, "Waiting for the drive · 62% / 2 new items → Vol. 3 / Open job"},
		{"the job of another collection", waits("photos", 0, nil), of(func(*job.Job) {}), collection.NotQueued{}, "Nothing to add /  / "},
		{"nothing waits", waits("ps4", 0, nil), nil, collection.NotQueued{}, "Nothing to add / Vol. 2 still needs copy 2 / "},
		{"below the threshold", waits("retro-games", 50*gb, nil), nil, collection.NotQueued{Reason: collection.NotEnough, Waiting: 50 * gb, Missing: 150 * gb}, "50 GB to add / waits for 200 GB · 150 GB to go / Start now anyway"},
		{"at the threshold", waits("retro-games", 200*gb, nil), nil, collection.NotQueued{Reason: collection.NotYet, Waiting: 200 * gb}, "200 GB to add / enough is waiting, so its job is about to be added / "},
		{
			"no blank tape", waits("retro-games", 200*gb, nil), nil, collection.NotQueued{Reason: collection.NotBlank, Waiting: 200 * gb},
			"200 GB to add / waits until you have a blank tape that isn't planned / Add to queue",
		},
		{
			"the last job failed", waits("retro-games", 200*gb, nil), nil, collection.NotQueued{Reason: collection.NotFailed, Job: 7, Missing: 90 * gb, Waiting: 200 * gb},
			"200 GB to add / job #7 failed, so it isn't tried again by itself until 90 GB more are waiting / Add to queue",
		},
		{"no drive", waits("retro-games", 200*gb, nil), nil, collection.NotQueued{Reason: collection.NotDrivable, Waiting: 200 * gb}, "200 GB to add / no drive here can write a new tape for it / "},
		{"its job was added a moment ago", waits("retro-games", 200*gb, nil), nil, collection.NotQueued{}, "200 GB to add /  / "},
		{"a volume is open", waits("ps5", gb, nil), nil, collection.NotQueued{Reason: collection.NotEnough, Waiting: gb, Missing: 49 * gb}, "1.0 GB to add / waits for 50 GB · 49 GB to go · Vol. 2 copy queued / Start now anyway"},
		{"queued by hand", waits("retro-games", 50*gb, nil), queued("write", 3, false), collection.NotQueued{}, "50 GB to add / waits for its turn / Queued · 3rd"},
		{"queued by the threshold", waits("retro-games", 630*gb, nil), queued("write", 1, true), collection.NotQueued{}, "630 GB to add / over the 200 GB threshold, so queued / Queued · next"},
		{"only a copy is queued", waits("retro-games", 50*gb, nil), queued("copy", 1, true), collection.NotQueued{Reason: collection.NotEnough, Waiting: 50 * gb, Missing: 150 * gb}, "50 GB to add / waits for 200 GB · 150 GB to go / Start now anyway"},
		{"later", waits("retro-games", 50*gb, func(c *collection.Collection) { c.State = collection.Later }), nil, collection.NotQueued{Reason: collection.NotLater, Waiting: 50 * gb}, "Later / no tape is planned until you start it / Add to queue"},
		{"stopped", waits("retro-games", 50*gb, func(c *collection.Collection) { c.State = collection.Stopped }), nil, collection.NotQueued{Reason: collection.NotStopped, Waiting: 50 * gb}, "Stopped / nothing more is written; the tapes stay / "},
		{"a snapshot without a date", waits("projects-docs", 0, nil), nil, collection.NotQueued{}, "Nothing changed / no snapshot is scheduled / Snapshot now"},
		{
			"a queued snapshot", waits("projects-docs", gb, nil), []job.Job{{ID: 60, Kind: "snapshot", Collection: "projects-docs", State: job.Queued, Position: 2}}, collection.NotQueued{},
			"1.0 GB to add / waits for its turn / Queued · 2nd",
		},
		{
			"a snapshot with one", waits("projects-docs", gb, nil), []job.Job{{Collection: "projects-docs", State: job.Scheduled, ScheduledAt: day(time.December, 20)}}, collection.NotQueued{},
			"1.0 GB changed / next snapshot Dec 20, in 2 days / Snapshot now",
		},
	} {
		d := rowData{all: []collection.Collection{tt.c}, jobs: tt.jobs, now: golden.Now}
		if tt.why.Reason != "" {
			tt.why.Collection = tt.c.ID
			d.waits = []collection.NotQueued{tt.why}
		}
		vm := newState(tt.c, d)
		if got := vm.State + " / " + vm.Note + " / " + vm.Pill + vm.Link.Label + vm.Action.Label; got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// A Photos collection that waits says how far its previews are, also while it waits for its
// turn in the queue, and says nothing once they are there or while its own job runs.
func TestPreviewsOfAWaitingCollection(t *testing.T) {
	t.Parallel()
	photos := sampleCollection(t, "photos")
	photos.Statistics.WaitingBytes = 300 * gb
	ps5 := sampleCollection(t, "ps5")
	ps5.Statistics.WaitingBytes = 96 * gb
	making := &preview.Status{State: preview.Making, Files: 1000, Done: 310, Collections: []preview.CollectionStatus{{Collection: "photos", Files: 1000, Done: 310}}}
	with := func(change func(s *preview.Status)) *preview.Status {
		s := *making
		s.Collections = slices.Clone(making.Collections)
		change(&s)
		return &s
	}
	notYet := collection.NotQueued{Collection: "photos", Reason: collection.NotYet, Waiting: 300 * gb}
	queued := []job.Job{{ID: 60, Kind: "write", Collection: "photos", State: job.Queued, Position: 2}}
	for _, tt := range []struct {
		name     string
		c        collection.Collection
		jobs     []job.Job
		previews *preview.Status
		want     string
	}{
		{"being made", photos, nil, making, "enough is waiting, so its job is about to be added · previews are being made now, 31%"},
		{"in the queue", photos, queued, making, "waits for its turn · previews are being made now, 31%"},
		{"after a job", photos, nil, with(func(s *preview.Status) { s.WaitsForJob = 57 }), "enough is waiting, so its job is about to be added · previews are 31% made, the rest after job #57"},
		{"all made", photos, nil, with(func(s *preview.Status) { s.State, s.Done, s.Collections[0].Done = preview.Idle, 1000, 1000 }), "enough is waiting, so its job is about to be added"},
		{"some cannot be read", photos, nil, with(func(s *preview.Status) { s.State = preview.Idle }), "enough is waiting, so its job is about to be added"},
		{"another collection is at work", photos, nil, with(func(s *preview.Status) { s.Collections[0].Done = 1000 }), "enough is waiting, so its job is about to be added"},
		{"no previews here", photos, nil, nil, "enough is waiting, so its job is about to be added"},
		{"an archive", ps5, nil, making, "enough is waiting, so its job is about to be added · Vol. 2 copy queued"},
		{"its own job writes", photos, []job.Job{running(t, func(j *job.Job) { j.Collection = "photos" })}, making, "PS5: 2 new items → Vol. 3 · about 6 min left, then read-back"},
	} {
		why := notYet
		why.Collection = tt.c.ID
		d := rowData{all: []collection.Collection{tt.c}, jobs: tt.jobs, waits: []collection.NotQueued{why}, previews: tt.previews, now: golden.Now}
		if got := newState(tt.c, d).Note; got != tt.want {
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
		d := rowData{now: golden.Now, waits: []collection.NotQueued{{Collection: "photos", Reason: collection.NotEnough, Waiting: 74 * gb, Missing: 126 * gb}}}
		row := newRow(c, d)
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
	making := library.Copy{Number: 2, State: library.CopyWritten, Tape: "T101", Incomplete: true, Empty: true, Job: 58, Works: true}

	for _, tt := range []struct {
		name   string
		state  library.VolumeState
		copies []library.Copy
		drives []drives.Drive
		want   string // code / badge / tone / meaning
	}{
		{"all copies", library.VolumeClosed, []library.Copy{written, second}, nil, "T001 / 2/2 / ok / 2 of 2 copies"},
		{"the only one", library.VolumeClosed, []library.Copy{written}, nil, "T001 / 1/1 /  / 1 of 1 copy"},
		{"open", library.VolumeOpen, []library.Copy{written, missing}, nil, "T001 / 1/2 /  / 1 of 2 copies, the others are made from a full tape"},
		{"a copy is missing", library.VolumeClosed, []library.Copy{written, missing}, nil, "T001 / 1/2 / bad / 1 of 2 copies"},
		{"a copy is queued", library.VolumeClosed, []library.Copy{written, queued}, nil, "T001 / 1/2 / bad / 1 of 2 copies, the next one is queued"},
		{"a copy is being made", library.VolumeClosed, []library.Copy{written, making}, nil, "T001 / 1/2 / bad / 1 of 2 copies, the next one is being made"},
		{"one is lost", library.VolumeOpen, []library.Copy{lost, second}, nil, "T101 / 1/2 / bad / 1 of 2 copies"},
		{"all are lost", library.VolumeClosed, []library.Copy{lost}, nil, " / 0/1 / bad / 0 of 1 copy"},
		{"the second is in the drive", library.VolumeClosed, []library.Copy{written, second}, inDrive, "T101 / 2/2 / ok / 2 of 2 copies"},
	} {
		p := newVolume(library.Volume{Number: 1, State: tt.state, Copies: tt.copies}, 2, rowData{drives: tt.drives})
		if got := strings.Join([]string{p.Code, p.Badge, string(p.BadgeTone), p.BadgeMeaning}, " / "); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
		if (p.NoteStrong != "") != (tt.drives != nil) {
			t.Errorf("%s: the note in bold is %q", tt.name, p.NoteStrong)
		}
	}

	// A tape on which nothing counts yet is no copy, and it is not lost either.
	for _, tt := range []struct {
		works bool
		tape  string // in the drive
		want  string
	}{{true, "T001", "being written · in drive"}, {true, "", "being written"}, {false, "", "nothing on it yet"}} {
		empty := library.Copy{Number: 1, State: library.CopyWritten, Tape: "T001", Incomplete: true, Empty: true, Works: tt.works}
		p := newVolume(library.Volume{Number: 1, State: library.VolumeOpen, Copies: []library.Copy{empty, missing}}, 2, rowData{drives: []drives.Drive{{Loaded: &drives.Loaded{Tape: tt.tape}}}})
		if got := p.Note + p.NoteStrong; got != tt.want || p.Code != "T001" || p.BadgeMeaning != "0 of 2 copies" || p.BadgeTone != "" || p.Fill == ui.FillRed {
			t.Errorf("an empty tape: %+v, want %q", p, tt.want)
		}
	}

	// An old tape is left of a volume. That is no copy of it, but it is not nothing.
	left := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{lost}, OnlyOlder: true,
		Older: []library.OlderCopy{{Copy: library.Copy{Number: 1, State: library.CopyWritten, Tape: "T009"}}}, Usage: tape.Usage{Capacity: 1000e9, Free: 619e9}}
	if p := newVolume(left, 1, rowData{}); p.Code != "T009" || p.Note != "381 GB · left on an old tape" || p.Badge != "0/1" || p.BadgeTone != ui.Bad || p.Pct != 38 || p.Fill == ui.FillRed {
		t.Errorf("with only an old tape: %+v", p)
	}

	// A volume whose files are in another one is not shown.
	c := collection.Collection{Kind: collection.Archive, Volumes: []library.Volume{
		{Number: 1, State: library.VolumeReplaced, Copies: []library.Copy{written}}, {Number: 2, State: library.VolumeOpen, Copies: []library.Copy{second}},
	}}
	if row := newRow(c, rowData{now: golden.Now}); len(row.Volumes) != 1 || !strings.HasPrefix(row.Facts, "1 volume ·") {
		t.Errorf("with a replaced volume: %+v", row)
	}
}

func TestUndecided(t *testing.T) {
	for _, tt := range []struct {
		names string
		more  int
		loose int64
		want  string
	}{
		{"", 0, 3, " / "}, // nobody can decide about files outside of every folder
		{"a", 0, 0, "1 folder isn't in any collection / a · 1.0 GB"},
		{"a b c d e", 0, 0, "5 folders aren't in any collection / a, b, c, d, 1 more · 5.0 GB"},
		{"a b c d e", 7, 3, "12 folders aren't in any collection / a, b, c, d, 8 more, 3 files directly in the storage folder · 5.0 GB"},
		{"a b?", 0, 0, "2 folders aren't in any collection / a, b · 1.0 GB · not all of them were scanned"},
	} {
		u := collection.Unassigned{More: tt.more, Loose: catalog.Amount{Files: tt.loose}}
		for name := range strings.FieldsSeq(tt.names) {
			name, unknown := strings.CutSuffix(name, "?")
			f := collection.UnassignedFolder{Path: "/storage/x/" + name}
			if !unknown {
				f.Amount = &catalog.Amount{Bytes: gb}
				u.Add(*f.Amount)
			}
			u.Folders = append(u.Folders, f)
		}
		if vm := newUndecided(app.Overview{Undecided: u}); vm.Title+" / "+vm.Facts != tt.want {
			t.Errorf("%q: %+v, want %s", tt.names, vm, tt.want)
		}
	}

	// With the storage folder, which the sample data has, a folder is named by its path below
	// it, unless that is long.
	if vm := newUndecided(facts(t)); vm.Title+" / "+vm.Facts != "4 folders in /storage aren't in any collection / Downloads, recordings, home/shared, cloud · 1.27 TB" {
		t.Errorf("the sample data: %+v", vm)
	}

	// Another storage folder is named as it is.
	u := collection.Unassigned{Storage: "/srv/nas", Folders: []collection.UnassignedFolder{{Path: "/srv/nas/a/b", Amount: &catalog.Amount{}}}, Loose: catalog.Amount{Files: 2}}
	if vm := newUndecided(app.Overview{Undecided: u}); vm.Title+" / "+vm.Facts != "1 folder in /srv/nas isn't in any collection / a/b, 2 files directly in /srv/nas" {
		t.Errorf("in /srv/nas: %+v", vm)
	}
}

// The tape of a collection of snapshots says how many it has, and a copy that no job makes
// says why.
func TestVolumeFacts(t *testing.T) {
	written := library.Copy{Number: 1, State: library.CopyWritten, Tape: "T009"}
	open := library.Volume{Number: 1, State: library.VolumeOpen, Chains: true, Copies: []library.Copy{written}, Usage: tape.Usage{Capacity: 1500 * gb, Free: 1119 * gb}}
	for _, tt := range []struct {
		name      string
		v         library.Volume
		snapshots map[string]int
		want      string
	}{
		{"open", open, map[string]int{"T009": 3}, "381 GB · 3 snaps"},
		{"one", open, map[string]int{"T009": 1}, "381 GB · 1 snap"},
		{"nobody counted", open, nil, "381 GB · open"},
		{"full", func() library.Volume { v := open; v.State = library.VolumeClosed; return v }(), map[string]int{"T009": 12}, "381 GB · full · 12 snaps"},
		{"no snapshots", func() library.Volume { v := open; v.Chains = false; return v }(), map[string]int{"T009": 3}, "381 GB · open"},
	} {
		if p := newVolume(tt.v, 1, rowData{snapshots: tt.snapshots}); p.Note != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, p.Note, tt.want)
		}
	}

	c := collection.Collection{ID: "ps4", Copies: 2, Volumes: []library.Volume{
		{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, State: library.CopyWritten, Tape: "T002"}, {Number: 2, State: library.CopyPlanned}}},
		{Number: 2, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, State: library.CopyWritten, Tape: "T004"}, {Number: 2, State: library.CopyPlanned}}},
	}}
	due := func(tape string, why collection.WhyNot) app.CopyDue {
		return app.CopyDue{NotQueued: copying.NotQueued{Collection: "ps4", From: library.Tape{ID: tape}, Copy: 2, Reason: why}}
	}
	for _, tt := range []struct {
		name string
		due  []app.CopyDue
		want string
	}{
		{"nobody asked", nil, "2 copies still missing"},
		{"one needs a blank tape", []app.CopyDue{due("T004", collection.NotBlank), due("T002", collection.NotYet)}, "Vol. 2 copy waits for a blank tape · Vol. 1 still needs copy 2"},
		{"both", []app.CopyDue{due("T004", collection.NotBlank), due("T002", collection.NotBlank)}, "2 copies wait for blank tapes"},
		{"of another collection", []app.CopyDue{{NotQueued: copying.NotQueued{Collection: "ps5", From: library.Tape{ID: "T004"}, Copy: 2, Reason: collection.NotBlank}}}, "2 copies still missing"},
	} {
		if got := copiesNote(c, tt.due); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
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
		{"times count from the change before", app.Overview{Notifies: true, TapeChanges: []app.TapeChange{blank("T001", time.Hour), blank("T002", 3*time.Hour)}},
			"In about 1 h: insert a blank tape / it becomes T001, A Vol. 1. You'll get a notification.\nThen, about 2 h later: another blank tape / it becomes T002, A Vol. 1\n"},
		{"without estimates", app.Overview{TapeChanges: []app.TapeChange{blank("T001", 0), blank("T002", 0)}},
			"Next: insert a blank tape / it becomes T001, A Vol. 1\nThen: another blank tape / it becomes T002, A Vol. 1\n"},
		{"the job waits", app.Overview{TapeChanges: []app.TapeChange{{Due: true, Tape: "T008", Name: "A Vol. 3", Copy: 1}}},
			"Now: insert T008 / A Vol. 3 / Insert the tape\n"},
		{"a drive test waits", app.Overview{Notifies: true, TapeChanges: []app.TapeChange{{Due: true, Blank: true, Name: "Test of the drive"}}},
			"Now: insert a blank tape / Test of the drive / Insert the tape\n"},
		{"more than three", app.Overview{TapeChanges: slices.Repeat([]app.TapeChange{{Tape: "T001", Name: "A"}}, 4)},
			"Next: insert T001 / A\nThen: T001 / A\nThen: T001 / A\n1 more tape after that."},
		{"one tape for one copy", app.Overview{MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{BlankTapes: app.BlankTapes{ForCopies: 1, ToBuy: 1}}},
			"Buy 1 blank tape / A Vol. 1 still needs its copy 2\n"},
		{"the same and one to spare", app.Overview{MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{BlankTapes: app.BlankTapes{ForCopies: 1, ToBuy: 2, Spare: 1}}},
			"Buy 2 blank tapes / A Vol. 1 still needs its copy 2 · one is to spare\n"},
		{"only one to spare", app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{Planned: 1, Blank: 1, ToBuy: 1, Spare: 1}}},
			"Buy 1 blank tape / to have a spare one for new data\n"},
		{"for what waits", app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{ForWaiting: 2, ToBuy: 3, Spare: 1}}},
			"Buy 3 blank tapes / what waits needs 2, and you have 0 · one is to spare\n"},
		{"for the queue and what waits", app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{Planned: 1, ForWaiting: 2, Blank: 1, ToBuy: 2}}},
			"Buy 2 blank tapes / the queue needs 1, what waits needs 2 more, and you have 1\n"},
		{"nobody has counted", app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{NotCounted: true, Planned: 1}}},
			"Count your blank tapes / 1 tape will be needed, and tapeshelf can't say whether you have enough / Enter the number\n"},
		{"nobody has counted, and none is needed", app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{NotCounted: true}}}, ""},
		{"several tapes", app.Overview{MissingCopies: []app.MissingCopy{missing, missing}, Totals: app.Totals{BlankTapes: app.BlankTapes{Planned: 3, ForCopies: 2, Blank: 1, ToBuy: 4}}},
			"Buy 4 blank tapes / the queue needs 3, 2 copies are missing, and you have 1\n"},
		{"a copy that can be made", app.Overview{MakesCopies: true, MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{BlankTapes: app.BlankTapes{Blank: 2, ForCopies: 1}}},
			"Make copy 2 of A Vol. 1 /  / Copy the tape\n"},
		{"a copy that nobody can make yet", app.Overview{MissingCopies: []app.MissingCopy{missing}, Totals: app.Totals{BlankTapes: app.BlankTapes{Blank: 2, ForCopies: 1}}},
			"Copy 2 of A Vol. 1 is missing / \n"},
		{"tapes to check", app.Overview{ChecksDue: []app.CheckDue{
			{Tape: library.Tape{ID: "T001", Name: "A Vol. 1", Copy: 1, FormattedAt: *day(time.January, 2)}},
			{Tape: library.Tape{ID: "T101", Name: "A Vol. 1", Copy: 2, CheckedAt: day(time.March, 4)}, At: "Office"},
			{Tape: library.Tape{ID: "T002", Name: "A Vol. 2", Copy: 1, Suspect: true}},
		}}, "Check A Vol. 1 / T001 was not read back since it was formatted on Jan 2 / Add to queue\nCheck copy 2 of A Vol. 1 / T101 was last read back on Mar 4, and it is at Office / Add to queue\nCheck A Vol. 2 / something on T002 could not be written or read / Add to queue\n"},
		{"a tape that no drive can check", app.Overview{ChecksDue: []app.CheckDue{{Tape: library.Tape{ID: "T003", Name: "A Vol. 3", Copy: 1, Suspect: true}, At: "Office", CannotRead: true}}},
			"Check A Vol. 3 / something on T003 could not be written or read, and no drive here can read it\n"},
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
	vm := newDrives(list, []job.Job{paused}, golden.Now)
	if d := vm.Drives[0]; d.State != "Paused" || d.Job != "job #57, 62%" {
		t.Errorf("the drive of a paused job: %+v", d)
	}
	if d := vm.Drives[1]; d.State != "New" || d.Tape != "Empty" || d.Job != "not set up yet" {
		t.Errorf("a new drive: %+v", d)
	}
	list[1].Loaded = &drives.Loaded{Tape: "T012", Cartridge: tape.Tape{Volume: tape.VolumeInfo{Name: "PS5 Vol. 4"}}}
	if d := newDrives(list, nil, golden.Now).Drives[1]; d.Tape != "PS5 Vol. 4" || d.Code != "T012" || d.Job != "not set up yet" {
		t.Errorf("a new drive with a tape: %+v", d)
	}
	if d := vm.Drives[0]; d.Model != "unknown generation · " {
		t.Errorf("the model of one of two drives: %q", d.Model)
	}
	one := []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 3000", Generation: 5}, State: drives.StateIdle}}
	if d := newDrives(one, nil, golden.Now).Drives[0]; d.Model != "HP Ultrium 3000 · LTO-5" {
		t.Errorf("the model of the only drive: %q", d.Model)
	}
	if want := "PS5: 2 new items → Vol. 3: Paused."; vm.Status != want {
		t.Errorf("the status is %q, want %q", vm.Status, want)
	}
}

// A drive whose computer tapeshelf has switched off says so in place of the tape.
func TestDriveOfAComputerThatIsOff(t *testing.T) {
	d := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 3000", Generation: 5, Computer: "workshop"}, State: drives.StateGone, OffSince: golden.Now.Add(-time.Hour)}
	if got := newDrives([]drives.Drive{d}, nil, golden.Now).Drives[0]; got.Tape != "Switched off by tapeshelf at 20:24" {
		t.Errorf("%+v", got)
	}
}
