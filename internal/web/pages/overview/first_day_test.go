package overview

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// firstDay is the fresh install: what the fragments get.
type firstDay struct {
	o           app.Overview
	collections []collection.Collection
	jobs        []job.Job
	drives      []drives.Drive
	previews    *preview.Status
}

// writing is the sample data, where job 1 writes the first tape.
func writing(t *testing.T) firstDay {
	t.Helper()
	a := fixture.Open(fixture.FreshInstall)
	var d firstDay
	var err error
	if d.o, err = a.Overview(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d.collections, err = a.Collections(t.Context()); err != nil {
		t.Fatal(err)
	}
	page, err := a.Jobs(t.Context(), job.NotEnded, paging.Request{})
	if err != nil {
		t.Fatal(err)
	}
	d.jobs, d.drives = page.Items, a.Drives()
	if d.previews, err = a.PreviewProgress(t.Context()); err != nil {
		t.Fatal(err)
	}
	return d
}

// skipped is the same household after the button "Skip": the whole plan is in the queue,
// and the drive is empty.
func skipped(t *testing.T) firstDay {
	d := writing(t)
	first := d.jobs[0]
	first.State, first.HoldsDrive, first.Drive, first.StartedAt, first.Progress = job.Queued, false, "", nil, nil
	d.jobs = append([]job.Job{first}, d.jobs[1:]...)
	d.drives[0].State, d.drives[0].Job, d.drives[0].Loaded = drives.StateIdle, 0, nil
	for i, c := range d.collections {
		if c.ID == first.Collection {
			planned := library.Volume{Collection: c.ID, Number: 1, State: library.VolumePlanned, Copies: []library.Copy{{Number: 1, State: library.CopyQueued, Tape: "T001"}}}
			d.collections[i].Volumes = []library.Volume{planned}
		}
	}
	p := &d.o.FirstDay.Plan
	p.Blank, p.Begun, d.o.Blank, d.o.Begun = p.Have(), 0, p.Have(), 0
	d.o.FirstDay.Left = p.Time()
	d.o.TapeChanges = append([]app.TapeChange{{Job: 1, Tape: "T001", Blank: true, Name: "Projects & docs Vol. 1", Copy: 1}}, d.o.TapeChanges...)
	return d
}

// under are the jobs that have begun.
func (d firstDay) under() []job.Job {
	return slices.DeleteFunc(slices.Clone(d.jobs), func(j job.Job) bool { return j.State == job.Queued })
}

func (d firstDay) card() FirstDayVM { return newFirstDay(d.o.FirstDay, d.drives, d.under()) }

func (d firstDay) list() CollectionsVM {
	waits := []collection.NotQueued{}
	for _, c := range d.collections {
		if c.State == collection.Later {
			waits = append(waits, collection.NotQueued{Collection: c.ID, Name: c.Name, Reason: collection.NotLater, Waiting: c.Statistics.WaitingBytes})
		}
	}
	return newFirstCollections(d.o, rowData{known: jobs.Known{All: d.collections, Jobs: d.jobs, Waits: waits, Now: golden.Now}, drives: d.drives, previews: d.previews})
}

// keepForLater takes the collections out of the plan.
func (d *firstDay) keepForLater() {
	p := &d.o.FirstDay.Plan
	p.Later, p.Order = p.Order, nil
	for i := range d.collections {
		d.collections[i].State, d.collections[i].Volumes = collection.Later, nil
	}
	d.jobs, d.o.TapeChanges = nil, nil
}

func TestFirstDayFragments(t *testing.T) {
	golden.Check(t, "first-day-hidden", FirstDay(newFirstDay(nil, nil, nil)))
	d := skipped(t)
	golden.Check(t, "first-day-skipped", FirstDay(d.card()))
	golden.Check(t, "first-day-skipped-collections", Collections(d.list()))
	golden.Check(t, "first-day-skipped-next", Next(newFirstNext(d.o, d.under())))
	vm := newDrives(d.drives, remote.HubState{}, d.under(), golden.Now)
	vm.Insert = insertTape(d.o.FirstDay, d.drives, d.under())
	golden.Check(t, "first-day-skipped-drives", Drives(vm))

	d.keepForLater()
	golden.Check(t, "first-day-all-later", FirstDay(d.card()))
	golden.Check(t, "first-day-all-later-collections", Collections(d.list()))
}

func TestTextOfTheCard(t *testing.T) {
	waitsFor := func(reason job.Reason) func(d *firstDay) {
		return func(d *firstDay) { d.jobs[0].State, d.jobs[0].Wait = job.Waiting, &job.Wait{Reason: reason} }
	}
	for _, tt := range []struct {
		name   string
		from   func(t *testing.T) firstDay
		change func(d *firstDay)
		want   string // the beginning
		insert bool   // the box of the drive asks for a tape
	}{
		{"writing", writing, func(*firstDay) {}, "Tape 1 is being written;", false},
		{"paused", writing, func(d *firstDay) { d.jobs[0].State = job.Paused }, "Tape 1 has begun, but nothing is being written now.", false},
		{"waiting for the drive", writing, waitsFor(job.ReasonDrive), "Tape 1 has begun, but nothing is being written now.", false},
		{"the job asks for the first tape", skipped, waitsFor(job.ReasonBlankTape), "Insert a blank tape to start:", true},
		{"skipped", skipped, func(*firstDay) {}, "Insert a blank tape and start tape 1:", true},
		{"a blank tape is there", skipped, func(d *firstDay) { d.o.FirstDay.Plan.InDrives = 1 }, "A blank tape is in the drive. Start tape 1:", false},
		{"no drive", skipped, func(d *firstDay) { d.drives = nil }, "The plan is ready, but there is no tape drive.", false},
		{"the drive is gone", skipped, func(d *firstDay) { d.drives[0].State = drives.StateGone }, "The plan is ready, but there is no tape drive.", false},
		{"everything is for later", skipped, (*firstDay).keepForLater, "You have kept every collection for later,", false},
		{"no collection", skipped, func(d *firstDay) { d.o.FirstDay.Plan, d.collections, d.jobs = app.FirstPlan{Generation: 5}, nil, nil }, "There is no collection yet,", false},
	} {
		d := tt.from(t)
		tt.change(&d)
		if got := d.card(); got.Title == "" || !strings.HasPrefix(got.Text, tt.want) {
			t.Errorf("%s: %+v, want %q", tt.name, got, tt.want)
		}
		if start := d.card().Start.Href; (start == "/setup/first-tape") != (tt.name == "skipped" || tt.name == "a blank tape is there") {
			t.Errorf("%s: the card leads to %q", tt.name, start)
		}
		if got := insertTape(d.o.FirstDay, d.drives, d.under()); (got != "") != tt.insert {
			t.Errorf("%s: the box of the drive says %q", tt.name, got)
		}
	}

	d := writing(t)
	d.o.FirstDay.Hidden = true
	if got := d.card(); got.Title != "" || len(got.Tasks) != 0 {
		t.Errorf("a hidden card has %+v", got)
	}
}

func TestTasks(t *testing.T) {
	plan := func(tapes, blank int) app.FirstPlan {
		return app.FirstPlan{Order: []app.FirstPlanRow{{Tapes: tapes}}, Blank: blank, Generation: 5}
	}
	for _, tt := range []struct {
		name string
		day  app.FirstDay
		want []string
	}{
		{"the sample", *writing(t).o.FirstDay, []string{
			"[x] Notifications / test message reached ntfy / ",
			"[ ] Print labels for tapes 1–6 / one A4 sheet of each kind / Print labels",
			"[ ] Buy 6 blank tapes / you have enough for tapes 1–6 · 5 to finish and 1 spare / ",
		}},
		{"all is done", app.FirstDay{Plan: plan(2, 5), Tested: "email", LabelsPrinted: true}, []string{
			"[x] Notifications / test message reached your mailbox / ", "[x] Print labels for tapes 1–2 / printed / ", "[x] Blank tapes / enough for the whole plan / ",
		}},
		{"nothing is done", app.FirstDay{Plan: plan(2, 0)}, []string{
			"[ ] Notifications / no test message has reached you yet / Send one", "[ ] Buy 3 blank tapes / 2 to finish and 1 spare / ",
		}},
		{"nobody has counted", app.FirstDay{Tested: "ntfy", Plan: app.FirstPlan{Order: []app.FirstPlanRow{{Tapes: 2}}, NotCounted: true}}, []string{
			"[x] Notifications / test message reached ntfy / ",
			"[ ] Count your blank tapes / 2 tapes will be needed, and tapeshelf can't say whether you have enough / Enter the number",
		}},
		{"only the spare tape is missing", app.FirstDay{Plan: plan(1, 1), Tested: "extra"}, []string{
			"[x] Notifications / test message reached your other services / ", "[ ] Print labels for tape 1 / one A4 sheet of each kind / Print labels",
			"[ ] Buy 1 blank tape / to have a spare one for new data / ",
		}},
		{"no tape is planned", app.FirstDay{Tested: "ntfy"}, []string{"[x] Notifications / test message reached ntfy / "}},
	} {
		var got []string
		for _, task := range newTasks(&tt.day) {
			box := "[ ] "
			if task.Done {
				box = "[x] "
			}
			got = append(got, box+task.Title+" / "+task.Text+" / "+task.Link.Label)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", tt.name, got, tt.want)
		}
	}
}

func TestFirstNumbers(t *testing.T) {
	d, s := writing(t), skipped(t)
	later := skipped(t)
	later.keepForLater()
	enough := skipped(t)
	enough.o.FirstDay.Plan.Blank = 20
	uncounted := writing(t)
	uncounted.o.FirstDay.Plan.Blank, uncounted.o.FirstDay.Plan.NotCounted = 0, true
	inDrive := skipped(t)
	inDrive.o.FirstDay.Plan.Blank, inDrive.o.FirstDay.Plan.NotCounted, inDrive.o.FirstDay.Plan.InDrives = 0, true, 1
	for _, tt := range []struct {
		name, status string
		day          firstDay
		tiles        []string
	}{
		{"writing", "1 tape in progress · 6 collections · plan: 11 tapes", d, []string{
			"Nothing yet / the first tape has begun", "12.9 TB / 6 collections · 11 tapes planned", "about 63 h / one tape a day: done in about 2 weeks", "5 / after this one · the plan needs 10 more",
		}},
		{"skipped", "no tape yet · 6 collections · plan: 11 tapes", s, []string{
			"Nothing yet / the first tape is still to come", "12.9 TB / 6 collections · 11 tapes planned", "about 63 h / one tape a day: done in about 2 weeks", "6 / the plan needs 11",
		}},
		{"nobody has counted", "1 tape in progress · 6 collections · plan: 11 tapes", uncounted, []string{
			"Nothing yet / the first tape has begun", "12.9 TB / 6 collections · 11 tapes planned", "about 63 h / one tape a day: done in about 2 weeks", "– / not counted yet · the plan needs 10 more",
		}},
		{"enough tapes", "no tape yet · 6 collections · plan: 11 tapes", enough, []string{
			"Nothing yet / the first tape is still to come", "12.9 TB / 6 collections · 11 tapes planned", "about 63 h / one tape a day: done in about 2 weeks", "20 / enough for the whole plan",
		}},
		{"a blank tape is in the drive", "no tape yet · 6 collections · plan: 11 tapes", inDrive, []string{
			"Nothing yet / the first tape is still to come", "12.9 TB / 6 collections · 11 tapes planned", "about 63 h / one tape a day: done in about 2 weeks", "– / 1 is in a drive · not counted yet · the plan needs 11",
		}},
	} {
		if got := newFirstStatus(tt.day.o.FirstDay.Plan, len(tt.day.collections)).Text; got != tt.status {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.status)
		}
		var got []string
		for _, tile := range newFirstTiles(tt.day.o).Tiles {
			got = append(got, tile.Value+" / "+tile.Note)
		}
		if !slices.Equal(got, tt.tiles) {
			t.Errorf("%s:\ngot  %q\nwant %q", tt.name, got, tt.tiles)
		}
	}
	if got := newFirstStatus(later.o.FirstDay.Plan, 6).Text; got != "no tape yet · 6 collections" {
		t.Errorf("everything is for later: %q", got)
	}
	if got := newFirstTiles(later.o).Tiles; !slices.Equal(got, newTiles(later.o).Tiles) {
		t.Errorf("a plan without tapes has the tiles %+v", got)
	}
}

func TestInDays(t *testing.T) {
	for n, want := range map[int]string{1: "1 day", 9: "9 days", 10: "1 week", 11: "2 weeks", 17: "2 weeks", 18: "3 weeks"} {
		if got := inDays(n); got != want {
			t.Errorf("%d tapes take %s, want %s", n, got, want)
		}
	}
}

// The rows are in the order of the plan, and the numbers of the tapes go on from one
// collection to the next.
func TestFirstCollections(t *testing.T) {
	rows := func(vm CollectionsVM) (all []string) {
		for _, r := range vm.Rows {
			text := r.Name + ":"
			for _, v := range r.Volumes {
				text += " " + string(v.State) + " " + v.Code + v.Note + ","
			}
			all = append(all, text+" "+r.State+" / "+r.Note+" / "+r.Pill+r.Link.Label+r.Action.Label)
		}
		return all
	}
	d := writing(t)
	want := []string{
		"Projects & docs: current T001being written · , Writing now · 38% / the first full copy · about 35 min left, then read-back / Open job",
		"Family archive: planned tape 2 · next, 474 GB to write / when you insert the next blank tape / Planned · 2nd",
		"Photos: planned tape 3, planned tape 4, 3.00 TB to write / previews are being made now, 31% / Planned · 3rd",
		"PS5: planned tape 5, planned tape 6, planned tape 7, 4.10 TB to write /  / Planned · 4th",
		"PS4: planned tape 8, planned tape 9, 2.90 TB to write /  / Planned · 5th",
		"Retro Games: planned tape 10, planned tape 11, 2.10 TB to write /  / Planned · 6th",
	}
	if got := rows(d.list()); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Only the plan has an order as long as there are no jobs. It also says what is not enough
	// for a tape, and what has nothing at all.
	alone := skipped(t)
	if got := alone.list().Link.Href; got != routes.Jobs() {
		t.Errorf("with jobs, the order is at %s", got)
	}
	alone.jobs, alone.o.TapeChanges = nil, nil
	small, none := &alone.o.FirstDay.Plan.Order[1], &alone.o.FirstDay.Plan.Order[2]
	small.Tapes, small.Bytes, small.Missing = 0, 10*gb, 40*gb
	none.Tapes, none.Bytes = 0, 0
	for i, c := range alone.collections {
		if c.ID == small.Collection || c.ID == none.Collection {
			alone.collections[i].Volumes, alone.collections[i].Statistics.WaitingBytes = nil, 0
		}
	}
	if got := alone.list().Link.Href; got != routes.SetupPlan() {
		t.Errorf("without jobs, the order is at %s", got)
	}
	lines := rows(alone.list())
	if got, want := lines[1], "Family archive: 10 GB to write / begins by itself when 40 GB more is there / Planned · 2nd"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := lines[2]; strings.Contains(got, "to write") {
		t.Errorf("an empty collection: %s", got)
	}

	// The first collection takes two tapes, and T002 was promised to the second one.
	two := writing(t)
	two.o.FirstDay.Plan.Order[0].Tapes = 2
	want2 := []string{"Projects & docs: current T001being written · , planned tape 12,", "Family archive: planned tape 2 · next,", "Photos: planned tape 3, planned tape 4,"}
	for i, got := range rows(two.list())[:3] {
		if !strings.HasPrefix(got, want2[i]) {
			t.Errorf("got  %s\nwant %s", got, want2[i])
		}
	}

	// PS5 is for later, so PS4 moves up and the row of PS5 is the last one. The jobs of the
	// last two are not there yet, so nothing was promised to them.
	p := &d.o.FirstDay.Plan
	p.Later, p.Order = []app.FirstPlanRow{p.Order[3]}, slices.Delete(slices.Clone(p.Order), 3, 4)
	for i := range d.collections {
		switch d.collections[i].ID {
		case "ps5":
			d.collections[i].State, d.collections[i].Volumes = collection.Later, nil
		case "ps4", "retro-games":
			d.collections[i].Volumes = nil
		}
	}
	d.jobs = slices.DeleteFunc(d.jobs, func(j job.Job) bool { return j.Collection == "ps5" })
	want = append(want[:3:3],
		"PS4: planned tape 5, planned tape 6, 2.90 TB to write /  / Planned · 4th",
		"Retro Games: planned tape 7, planned tape 8, 2.10 TB to write /  / Planned · 5th",
		"PS5: Later / no tape is planned until you start it / Add to queue",
	)
	if got := rows(d.list()); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFirstNext(t *testing.T) {
	d := writing(t)
	spare := writing(t)
	spare.o.FirstDay.Plan.Blank = 10
	last := writing(t)
	last.o.FirstDay.Plan.Order, last.o.FirstDay.Plan.Blank, last.o.TapeChanges = last.o.FirstDay.Plan.Order[:1], 4, nil
	none := skipped(t)
	none.keepForLater()
	uncounted := writing(t)
	uncounted.o.FirstDay.Plan.Blank, uncounted.o.FirstDay.Plan.NotCounted, uncounted.o.Notifies, uncounted.o.Ejects = 0, true, false, false
	skippedAll := skipped(t) // and nothing is in the queue
	skippedAll.jobs, skippedAll.o.TapeChanges = nil, nil
	loaded := skipped(t)
	loaded.jobs, loaded.o.TapeChanges, loaded.o.FirstDay.Plan.InDrives = nil, nil, 1
	slow := writing(t)
	slow.o.TapeChanges = []app.TapeChange{{Job: 2, In: 3 * time.Hour, Tape: "T002", Name: "Family archive Vol. 1"}}
	// The job writes its second tape now, and a copy makes a new one of the first.
	further, copies := writing(t), writing(t)
	further.jobs = slices.Clone(further.jobs)
	at := slices.IndexFunc(further.jobs, func(j job.Job) bool { return j.State == job.Running })
	further.jobs[at].Tapes, further.jobs[at].TapeIndex, further.jobs[at].TapeCount = []string{"T001", "T002"}, 2, 2
	further.o.FirstDay.Plan.Order, further.o.FirstDay.Plan.Blank, further.o.TapeChanges, further.o.Notifies = further.o.FirstDay.Plan.Order[:1], 4, nil, false
	copies.o = further.o
	copies.jobs = slices.Clone(further.jobs)
	copies.jobs[at].Tapes, copies.jobs[at].TapeIndex, copies.jobs[at].TapeCount = []string{"T001", "T101"}, 0, 0
	done := "In about 1 h 15 min: tape 1 is done / it's ejected; stick on label T001 and put it in its case. You'll get a notification."
	second := "Insert a blank tape whenever you like / it becomes T002, Family archive Vol. 1, about 2 h"
	for _, tt := range []struct {
		name string
		day  firstDay
		want []string
	}{
		{"writing", d, []string{done, second, "Before tape 7: buy blank tapes / 5 left on the shelf"}},
		{"only the spare tape is missing", spare, []string{done, second, "Buy 1 blank tape / to have a spare one for new data"}},
		{"the only tape", last, []string{"When tape 1 is done / it's ejected; stick on label T001 and put it in its case. You'll get a notification."}},
		{"the second tape of a job", further, []string{"When tape 1 is done / it's ejected; stick on label T002 and put it in its case."}},
		{"a copy", copies, []string{"When tape 1 is done / it's ejected; stick on label T101 and put it in its case."}},
		{"nothing after the next one", slow, []string{
			"In about 3 h: tape 1 is done / it's ejected; stick on label T001 and put it in its case. You'll get a notification.",
			"Insert a blank tape whenever you like / it becomes T002, Family archive Vol. 1", "Before tape 7: buy blank tapes / 5 left on the shelf",
		}},
		{"skipped", skipped(t), []string{"Insert a blank tape to start / it becomes T001, Projects & docs Vol. 1, about 1 h 15 min", "Before tape 7: buy blank tapes / 6 left on the shelf"}},
		{"no plan", none, nil},
		{"nobody has counted the tapes, and nobody gets a message", uncounted, []string{
			strings.NewReplacer(" You'll get a notification.", "", "it's ejected; ", "it stays in the drive until you eject it; then ").Replace(done), second,
			"Count your blank tapes / 10 tapes will be needed, and tapeshelf can't say whether you have enough",
		}},
		{"a blank tape is in the drive", loaded, []string{"A blank tape is in the drive / ", "Before tape 7: buy blank tapes / 6 left on the shelf"}},
		{"nothing is in the queue", skippedAll, []string{"Insert a blank tape and start tape 1 / ", "Before tape 7: buy blank tapes / 6 left on the shelf"}},
	} {
		var got []string
		for _, e := range newFirstNext(tt.day.o, tt.day.under()).Entries {
			got = append(got, e.Title+" / "+e.Text)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", tt.name, got, tt.want)
		}
	}
}
