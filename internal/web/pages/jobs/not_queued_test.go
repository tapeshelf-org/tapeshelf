package jobs

import (
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestNewNotQueued(t *testing.T) {
	later := catalog.ItemAmount{Items: 1, Bytes: 38e9}
	for _, tt := range []struct {
		n    collection.NotQueued
		want string // title, caption, pill, tone, link and buttons
	}{
		{collection.NotQueued{Reason: collection.NotYet, Waiting: 210e9}, "Films · 210 GB|enough is waiting, so its job is about to be added|in a moment|info||"},
		{collection.NotQueued{Reason: collection.NotStopped, Waiting: 74e9}, "Films · 74 GB|nothing more of it is written until it is active again|stopped|muted||"},
		{collection.NotQueued{Reason: collection.NotLater, Waiting: 74e9}, "Films · 74 GB|no tape is planned until you start it|later|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotLater, Later: later}, "Films|nothing new is ticked, so nothing is written|later|muted|1 item for later · 38 GB|"},
		{collection.NotQueued{Reason: collection.NotEnough, Waiting: 74e9, Missing: 126e9, Later: later}, "Films · 74 GB|waits for 200 GB|126 GB to go|muted|1 item for later · 38 GB|Start now anyway"},
		{collection.NotQueued{Reason: collection.NotCancelled, Waiting: 210e9, Missing: 200e9, Job: 57},
			"Films · 210 GB|job #57 was cancelled, so it doesn't come back by itself until 200 GB more are waiting|job cancelled|muted||Add to queue"},
		{collection.NotQueued{Reason: collection.NotFailed, Waiting: 210e9, Missing: 20e9, Job: 57},
			"Films · 210 GB|job #57 failed, so it isn't tried again by itself until 20 GB more are waiting|job failed|bad||Add to queue"},
		{collection.NotQueued{Reason: collection.NotWritten, Waiting: 210e9, Job: 57},
			"Films · 210 GB|job #57 could write nothing of what waits, so it isn't tried again by itself|nothing written|warn||Add to queue"},
		{collection.NotQueued{Reason: collection.NotReached, Waiting: 210e9, Job: 57},
			"Films · 210 GB|job #57 was finished without the files that it couldn't reach, so they wait until you add them|folder not reached|warn||Add to queue"},
		{collection.NotQueued{Reason: collection.NotBegun, Waiting: 210e9}, "Films · 210 GB|you start the first job yourself; later ones are added by themselves|ready to start|info||Add to queue"},
		{collection.NotQueued{Reason: collection.NotSettled, Waiting: 210e9},
			"Films · 210 GB|only a scan that gets to its end tells new files from files that were moved|waits for a scan|muted||Add to queue"},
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

// Every reason has words.
func TestEveryReason(t *testing.T) {
	for _, reason := range collection.WhyNots {
		if why := WhyNot(collection.NotQueued{Reason: reason, Waiting: 1}); why.Note == "" || why.Short == strings.ReplaceAll(string(reason), "_", " ") && why.Tone == ui.Muted && reason != collection.NotLater && reason != collection.NotStopped {
			t.Errorf("%s: %+v", reason, why)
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
