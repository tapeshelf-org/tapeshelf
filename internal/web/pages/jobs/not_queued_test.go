package jobs

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestNewNotQueued(t *testing.T) {
	later := catalog.ItemAmount{Items: 1, Bytes: 38e9}
	for _, tt := range []struct {
		n    collection.NotQueued
		want string // title, caption, pill, tone, link and buttons
	}{
		{collection.NotQueued{Reason: collection.NotYet, Waiting: 210e9}, "Films · 210 GB|enough is waiting, so its job is about to be added|in a moment|info||"},
		{collection.NotQueued{Reason: collection.NotStopped, Waiting: 74e9}, "Films · 74 GB|nothing more is written until it is active again, and its tapes stay|stopped|muted||"},
		{collection.NotQueued{Reason: collection.NotLater, Waiting: 74e9}, "Films · 74 GB|no tape is planned until you start it|later|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotLater, Later: later}, "Films|nothing new is ticked, so nothing is written|later|muted|1 item for later · 38 GB|"},
		{collection.NotQueued{Reason: collection.NotEnough, Waiting: 74e9, Missing: 126e9, Later: later}, "Films · 74 GB|waits for 200 GB|126 GB to go|muted|1 item for later · 38 GB|Start now anyway"},
		{collection.NotQueued{Reason: collection.NotCancelled, Waiting: 210e9, Missing: 200e9, Job: 57},
			"Films · 210 GB|job #57 was cancelled, so it doesn't come back by itself until 200 GB more are waiting|job cancelled|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotCancelled, Waiting: 210e9, Missing: 1, Job: 57}, // volumes begin with any amount
			"Films · 210 GB|job #57 was cancelled, so it doesn't come back by itself until something more is waiting|job cancelled|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotFailed, Waiting: 210e9, Missing: 20e9, Job: 57},
			"Films · 210 GB|job #57 failed, so it isn't tried again by itself until 20 GB more are waiting|job failed|bad||Add to queue"},
		{collection.NotQueued{Reason: collection.NotWritten, Waiting: 210e9, Job: 57},
			"Films · 210 GB|job #57 could write nothing of what waits, so it isn't tried again by itself|nothing written|warn||Add to queue"},
		{collection.NotQueued{Reason: collection.NotReached, Waiting: 210e9, Job: 57},
			"Films · 210 GB|job #57 was finished without the files that it couldn't reach, so they wait until you add them|folder not reached|warn||Add to queue"},
		{collection.NotQueued{Reason: collection.NotBegun, Waiting: 210e9}, "Films · 210 GB|you start the first job yourself; later ones are added by themselves|ready to start|info||Add to queue"},
		{collection.NotQueued{Reason: collection.NotSettled, Waiting: 210e9},
			"Films · 210 GB|only a scan that gets to its end tells new files from files that were moved|waits for a scan|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotSeen, Waiting: 210e9},
			"Films · 210 GB|the catalog came back from the tapes, and no scan has found the files of this collection since|waits for the NAS|warn||Add to queue"},
		{collection.NotQueued{Reason: collection.NotBlank, Waiting: 210e9}, "Films · 210 GB|waits until you have a blank tape that isn't planned|needs a blank tape|bad||Add to queue"},
		{collection.NotQueued{Reason: collection.NotDrivable, Waiting: 210e9}, "Films · 210 GB|no drive here can write a new tape for it|needs a drive|bad||"},
		{collection.NotQueued{Reason: collection.NotTapeSized, Waiting: 210e9}, "Films · 210 GB|its items don't fit on a tape; a larger item depth makes smaller ones|too large|bad||"},
		{collection.NotQueued{Reason: "something_new", Waiting: 210e9}, "Films · 210 GB||something new|muted||Add to queue"},
	} {
		tt.n.Collection, tt.n.Name = "films", "Films"
		row := newNotQueued(app.NotQueuedYet{Collections: []collection.NotQueued{tt.n}}, golden.Now).Rows[0]
		var buttons []string
		for _, a := range row.Actions {
			buttons = append(buttons, a.Label)
			if a.URL != "/collections/films/archive" || a.Name != "force" || a.Value != "true" || a.Target != "#"+notQueuedID {
				t.Errorf("%s: the button is %+v", tt.n.Reason, a)
			}
		}
		got := strings.Join([]string{row.Title, row.Caption, row.Pill, string(row.Tone), row.Later.Label, strings.Join(buttons, ", ")}, "|")
		if got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.n.Reason, got, tt.want)
		}
	}
}

// The check of a tape has a button, unless no drive here can read the tape.
func TestNewCheckRow(t *testing.T) {
	check := app.CheckDue{Tape: library.Tape{ID: "T001", Name: "Films Vol. 1", Copy: 1, FormattedAt: golden.Now}, At: "Office", Takes: 3 * time.Hour}
	if row := newCheckRow(check, golden.Now); !strings.HasSuffix(row.Caption, " · about 3 h · bring T001 back from Office first") || len(row.Actions) != 1 {
		t.Errorf("the row is %+v", row)
	}
	check.CannotRead = true
	if row := newCheckRow(check, golden.Now); !strings.HasSuffix(row.Caption, "Dec 18 · no drive here can read T001") || len(row.Actions) != 0 {
		t.Errorf("without a drive for it, the row is %+v", row)
	}
}

// The row of a check says first how often a tape is read back, which is a setting.
func TestCheckEvery(t *testing.T) {
	t.Parallel()
	last := time.Date(2025, time.December, 9, 14, 20, 0, 0, golden.Now.Location())
	for months, want := range map[int]string{
		0:  "last read back on Dec 9, 2025 · about 3 h · insert T001",
		1:  "read T001 back once a month · last read back on Dec 9, 2025 · about 3 h · insert T001",
		6:  "read T001 back every 6 months · last read back on Dec 9, 2025 · about 3 h · insert T001",
		12: "read T001 back once a year · last read back on Dec 9, 2025 · about 3 h · insert T001",
		18: "read T001 back every 18 months · last read back on Dec 9, 2025 · about 3 h · insert T001",
		24: "read T001 back every 2 years · last read back on Dec 9, 2025 · about 3 h · insert T001",
	} {
		check := app.CheckDue{Tape: library.Tape{ID: "T001", Name: "PS5 Vol. 1", Copy: 1, CheckedAt: &last}, Takes: 3 * time.Hour, Every: months}
		if got := newCheckRow(check, golden.Now).Caption; got != want {
			t.Errorf("%d months:\n got %s\nwant %s", months, got, want)
		}
	}
	// A suspect tape is due at once, whatever the setting says.
	suspect := app.CheckDue{Tape: library.Tape{ID: "T001", Copy: 1, Suspect: true, FormattedAt: golden.Now}, Takes: 3 * time.Hour, Every: 12}
	if got := newCheckRow(suspect, golden.Now).Caption; strings.Contains(got, "once a year") {
		t.Errorf("a suspect tape: %s", got)
	}
}

// Every reason has words.
func TestEveryReason(t *testing.T) {
	for _, reason := range collection.WhyNots {
		if why := WhyNot(collection.NotQueued{Reason: reason, Waiting: 1}); why.Note == "" || why.Short == strings.ReplaceAll(string(reason), "_", " ") && why.Tone == ui.Muted && reason != collection.NotLater && reason != collection.NotStopped {
			t.Errorf("%s: %+v", reason, why)
		}
	}
}

// A copy has the same reasons with words of its own, and two more. The button names the copy.
func TestNewMissingCopies(t *testing.T) {
	reasons := map[copying.WhyNot]string{
		collection.NotYet:       "the volume is full, so its job is about to be added|in a moment|info",
		collection.NotStopped:   "no copy of it is made by itself until it is active again|stopped|muted",
		collection.NotCancelled: "job #57 was cancelled, so it doesn't come back by itself|job cancelled|muted",
		collection.NotFailed:    "job #57 failed, so it isn't tried again by itself|job failed|bad",
		collection.NotBegun:     "you start the first job yourself; later ones are added by themselves|ready to start|info",
		collection.NotBlank:     "waits until you have a blank tape that isn't planned|needs a blank tape|bad",
		collection.NotDrivable:  "no drive here can read T004 and write its copy|needs a drive|bad",
		collection.NotTapeSized: "T004 has more on it than a new tape has room for|too large|bad",
		copying.NotChecked:      "waits until a check finds nothing wrong with T004|suspect|bad",
		copying.NotStaged:       "the staging folder needs 1.50 TB free and has 300 GB|needs room|bad",
	}
	if len(reasons) != len(copying.WhyNots) {
		t.Errorf("there are %d reasons", len(copying.WhyNots))
	}
	for _, reason := range copying.WhyNots {
		c := app.CopyDue{At: "Family house", NotQueued: copying.NotQueued{
			Collection: "ps4", Name: "PS4", From: library.Tape{ID: "T004", Name: "PS4 Vol. 2", Full: true, Condition: library.OK}, Copy: 2, Reason: reason, Job: 57,
			Plan: &copying.Plan{From: library.Tape{ID: "T004", Condition: library.OK, Full: true}, To: "T104", Keeps: 2, Needed: 1.5e12, Free: 300e9, HasRoom: reason != copying.NotStaged},
		}}
		row := newNotQueued(app.NotQueuedYet{Copies: []app.CopyDue{c}}, golden.Now).Rows[0]
		note, rest, _ := strings.Cut(reasons[reason], "|")
		got := strings.Join([]string{row.Title, row.Caption, row.Pill, string(row.Tone)}, "|")
		if want := "Copy 2 of PS4 Vol. 2 → T104|PS4 keeps 2 copies · " + note + " · for Family house|" + rest; got != want {
			t.Errorf("%s:\n got %s\nwant %s", reason, got, want)
		}
		if c.CanQueue() != (len(row.Actions) == 1) || c.CanQueue() && (row.Actions[0].URL != "/tapes/T004/copy" || row.Actions[0].Name != "copy" || row.Actions[0].Value != "2") {
			t.Errorf("%s: the buttons are %+v", reason, row.Actions)
		}
	}
}

// Copy 2 of a snapshot is a chain of its own, so the rows name the snapshot and not a tape.
func TestWhyChainsAreNotQueued(t *testing.T) {
	reasons := map[collection.WhyNot]string{
		collection.NotYet:       "the first copy is on tape, so its job is about to be added|in a moment",
		collection.NotStopped:   "no copy of it is made by itself until it is active again|stopped",
		collection.NotCancelled: "job #57 was cancelled|job cancelled",
		collection.NotFailed:    "job #57 failed|job failed",
		collection.NotBegun:     "you start the first job yourself|ready to start",
		collection.NotSeen:      "the catalog came back from the tapes|waits for the NAS",
		collection.NotBlank:     "waits until you have a blank tape|needs a blank tape",
		collection.NotDrivable:  "no drive here can write a new tape for it|needs a drive",
		collection.NotTapeSized: "the snapshot has more than a new tape has room for|too large",
		collection.NotHere:      "T109 is at Office, and the job is added when it is back|tape is away",
	}
	if len(reasons) != len(collection.ChainWhyNots) {
		t.Errorf("there are %d reasons", len(collection.ChainWhyNots))
	}
	for _, reason := range collection.ChainWhyNots {
		d := app.ChainDue{Tape: "T109", At: "Office", Now: "Office", ChainDue: collection.ChainDue{
			Collection: "docs", Name: "Docs", Copy: 2, Keeps: 2, Reason: reason, Job: 57, Snapshot: catalog.Snapshot{TakenAt: golden.Now},
		}}
		row := newNotQueued(app.NotQueuedYet{Chains: []app.ChainDue{d}}, golden.Now).Rows[0]
		note, pill, _ := strings.Cut(reasons[reason], "|")
		if row.Title != "Docs: copy 2 of the snapshot of Dec 18 → T109" || !strings.HasPrefix(row.Caption, "Docs keeps 2 copies · "+note) || !strings.HasSuffix(row.Caption, " · for Office") || row.Pill != pill {
			t.Errorf("%s: %+v", reason, row)
		}
		if d.CanQueue() != (len(row.Actions) == 1) || d.CanQueue() && (row.Actions[0].URL != "/collections/docs/snapshot/copy" || row.Actions[0].Value != "2") {
			t.Errorf("%s: the buttons are %+v", reason, row.Actions)
		}
	}
}

func TestNotQueuedFragment(t *testing.T) {
	all, err := fixture.Open(fixture.Everyday).NotQueuedYet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "not-queued", NotQueued(newNotQueued(all, golden.Now)))
	golden.Check(t, "not-queued-none", NotQueued(NotQueuedVM{}))

	// Whoever may only read sees the reasons, and no button.
	ctx := ui.WithMay(t.Context(), func(method, _ string) bool { return method == "GET" })
	var page strings.Builder
	if err := NotQueued(newNotQueued(all, golden.Now)).Render(ctx, &page); err != nil || strings.Contains(page.String(), "<button") || !strings.Contains(page.String(), "126 GB to go") {
		t.Errorf("a reader gets %v\n%s", err, page.String())
	}
}

// A copy that waits for a blank tape can be added all the same. It goes to the end of the
// queue, so the row names the jobs that get the blank tapes before it, as the plan has them.
func TestCopyThatNeedsABlankTape(t *testing.T) {
	t.Parallel()
	due, err := fixture.Open(fixture.Everyday).CopiesNotQueued(t.Context())
	if err != nil || len(due) != 1 || due[0].Reason != collection.NotBlank || !due[0].CanQueue() {
		t.Fatalf("the household lacks copy 2 of T004: %+v, %v", due, err)
	}
	c := due[0]
	stuck := c
	stuck.Reason = collection.NotDrivable
	queue := []app.TapeChange{{Job: 58, Tape: "T010", Blank: true}, {Job: 60, From: "T006", Tape: "T106", Blank: true}, {Job: 61, Tape: "T008"}}
	with := func(blank app.BlankTapes, changes []app.TapeChange) app.Overview {
		return app.Overview{Totals: app.Totals{BlankTapes: blank}, TapeChanges: changes}
	}
	for _, tt := range []struct {
		name string
		due  app.CopyDue
		o    app.Overview
		want string
	}{
		{"every blank tape is planned", c, with(app.BlankTapes{Blank: 2, Planned: 2}, queue), "queued now, it comes after the jobs for T010 and T106, which get the blank tapes first"},
		{"a job needs more than its number", c, with(app.BlankTapes{Blank: 2, Planned: 3}, queue), "queued now, it comes after the jobs in the queue, which get the blank tapes first"},
		{"none is planned", c, with(app.BlankTapes{}, nil), ""},
		{"nobody has counted them", c, with(app.BlankTapes{NotCounted: true, Planned: 2}, queue), ""},
		{"no button", stuck, with(app.BlankTapes{Blank: 2, Planned: 2}, queue), ""},
	} {
		vm := newNotQueued(app.NotQueuedYet{Copies: []app.CopyDue{tt.due}}, golden.Now)
		vm.Rows[0].Link.Href = "#" + blankID // as for a copy without a blank tape
		withBlank(&vm, tt.o)
		row := vm.Rows[0]
		if row.IfAdded != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, row.IfAdded, tt.want)
		}
		if tt.want == "" {
			continue
		}
		if got := ifAdded(t.Context(), row); got != " · "+tt.want {
			t.Errorf("%s: the owner reads %q", tt.name, got)
		}
		reader := ui.WithMay(t.Context(), func(method, _ string) bool { return method == "GET" })
		if got := ifAdded(reader, row); got != "" {
			t.Errorf("%s: whoever may only read gets %q", tt.name, got)
		}
	}
}
