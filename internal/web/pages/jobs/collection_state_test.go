package jobs

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// sampleCollection returns a collection of the everyday scenario, and Known without jobs and reasons.
func sampleCollection(t *testing.T, id string) (Known, *collection.Collection) {
	t.Helper()
	all, err := fixture.Open(fixture.Everyday).Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if all[i].ID == id {
			return Known{All: all, Now: golden.Now}, &all[i]
		}
	}
	t.Fatalf("there is no collection %s", id)
	return Known{}, nil
}

// What a collection says about itself on every page. The few words of What changed are at the end.
func TestCollectionState(t *testing.T) {
	const gb = int64(1e9)
	waits := func(bytes int64) func(*collection.Collection) {
		return func(c *collection.Collection) { c.Statistics.WaitingBytes = bytes }
	}
	in := func(state collection.State, bytes int64) func(*collection.Collection) {
		return func(c *collection.Collection) { c.State, c.Statistics.WaitingBytes = state, bytes }
	}
	one := func(j job.Job) []job.Job { return []job.Job{j} }
	queued := func(kind string, position int, automatic bool) []job.Job {
		return one(job.Job{ID: 60, Kind: kind, State: job.Queued, Position: position, Automatic: automatic, Tapes: []string{"T011"}})
	}
	other := job.Job{ID: 57, Kind: collection.WriteJob, Title: "PS5: 2 new items → Vol. 3", Collection: "ps5", State: job.Running}
	why := func(reason collection.WhyNot, missing int64) *collection.NotQueued {
		return &collection.NotQueued{Reason: reason, Missing: missing, Job: 7}
	}
	const write, snapshot = collection.WriteJob, collection.SnapshotJob
	for _, tt := range []struct {
		name, collection string
		change           func(*collection.Collection)
		jobs             []job.Job // of the collection, unless they say something else
		why              *collection.NotQueued
		want             string // state|tone|note|place|link or button|a few words
	}{
		{"writes", "ps5", nil, sampleJobs(t, job.Running), nil, "Writing now · 62%|info|2 new items → Vol. 3 · about 6 min left, then read-back||Open job|writing now"},
		{"between two steps", "ps5", nil, one(other), nil, "Running now|info|2 new items → Vol. 3||Open job|running now"},
		{"waits for a tape", "ps5", nil, one(job.Job{ID: 57, Kind: write, Title: "PS5 · Vol. 3", State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonBlankTape}}), nil, "Waiting for a tape|warn|Vol. 3||Insert the tape|waiting for a tape"},
		{"is copied", "photos", waits(74 * gb), one(job.Job{ID: 57, Kind: "copy", Title: "Copy 2 of Photos Vol. 1", State: job.Running}), why(collection.NotEnough, 126*gb), "Running now|info|Copy 2 of Photos Vol. 1||Open job|waits for 200 GB"},

		{"nothing is new", "ps4", func(c *collection.Collection) { c.Statistics.LaterItems = 0 }, nil, nil, "Nothing new|ok||||"},
		{"nothing is ticked", "ps4", nil, nil, nil, "Nothing waiting|ok||||"},
		{"everything is unticked", "ps4", nil, nil, why(collection.NotLater, 0), "Nothing waiting|ok||||"},
		{"the job of another collection", "ps4", nil, one(other), nil, "Nothing waiting|ok||||"},
		{"an empty folder", "retro-games", func(c *collection.Collection) { c.Statistics = catalog.Statistics{} }, nil, nil, "Nothing new|ok||||"},
		{"without a folder", "retro-games", func(c *collection.Collection) { c.Statistics, c.Folders = catalog.Statistics{}, nil }, nil, nil, "Nothing new|ok||||"},
		{"not seen by a scan", "retro-games", func(c *collection.Collection) {
			c.Statistics, c.Folders = catalog.Statistics{}, []collection.Folder{{Path: "/storage/games/retro"}}
		}, nil, nil, "Not scanned yet|muted|the next scan counts its files|||the next scan counts its files"},

		{"too little", "retro-games", waits(50 * gb), nil, why(collection.NotEnough, 150*gb), "50 GB waiting|muted|waits for 200 GB · 150 GB to go||Start now anyway|waits for 200 GB"},
		{"an open volume", "ps5", waits(gb), nil, why(collection.NotEnough, 49*gb), "1.0 GB waiting|muted|waits for 50 GB · 49 GB to go||Start now anyway|waits for 50 GB"},
		{"enough", "retro-games", waits(200 * gb), nil, why(collection.NotYet, 0), "200 GB waiting|muted|enough is waiting, so its job is about to be added|||in a moment"},
		{"no blank tape", "retro-games", waits(200 * gb), nil, why(collection.NotBlank, 0), "200 GB waiting|bad|waits until you have a blank tape that isn't planned||Add to queue|needs a blank tape"},
		{"no drive", "retro-games", waits(200 * gb), nil, why(collection.NotDrivable, 0), "200 GB waiting|bad|no drive here can write a new tape for it|||needs a drive"},
		{"the last job failed", "retro-games", waits(200 * gb), nil, why(collection.NotFailed, 90*gb), "200 GB waiting|bad|job #7 failed, so it isn't tried again by itself until 90 GB more are waiting||Add to queue|job failed"},
		{"the last job was cancelled", "ps5", waits(96 * gb), nil, why(collection.NotCancelled, 50*gb), "96 GB waiting|muted|job #7 was cancelled, so it doesn't come back by itself until 50 GB more are waiting||Add to queue|job cancelled"},
		{"its job was added a moment ago", "retro-games", waits(200 * gb), nil, nil, "200 GB waiting|muted||||"},

		{"in the queue by itself", "retro-games", waits(630 * gb), queued(write, 2, true), nil, "630 GB waiting|warn|more than 200 GB, so it's queued|Queued · 2nd||queued, T011"},
		{"in the queue by hand", "retro-games", waits(50 * gb), queued(write, 3, false), nil, "50 GB waiting|warn|waits for its turn|Queued · 3rd||queued, T011"},
		{"next", "retro-games", waits(630 * gb), append(queued(write, 1, true), other), nil, "630 GB waiting|warn|starts when PS5 is done|Queued · next||queued, T011"},
		{"next after a test", "retro-games", waits(630 * gb), append(queued(write, 1, true), job.Job{Title: "Test of the drive", Collection: "none", State: job.Running}), nil, "630 GB waiting|warn|starts when Test of the drive is done|Queued · next||queued, T011"},
		{"next, and two jobs run", "retro-games", waits(50 * gb), append(queued(write, 1, false), other, job.Job{Collection: "ps4", State: job.Running}), nil, "50 GB waiting|warn|waits for its turn|Queued · next||queued, T011"},
		{"next, and nothing runs", "retro-games", waits(630 * gb), queued(write, 1, true), nil, "630 GB waiting|warn|more than 200 GB, so it's queued|Queued · next||queued, T011"},
		{"without a tape number", "retro-games", waits(50 * gb), one(job.Job{Kind: write, State: job.Queued, Position: 1}), nil, "50 GB waiting|warn|waits for its turn|Queued · next||queued"},
		{"only a copy is in the queue", "retro-games", waits(50 * gb), queued("copy", 1, true), why(collection.NotEnough, 150*gb), "50 GB waiting|muted|waits for 200 GB · 150 GB to go||Start now anyway|waits for 200 GB"},
		{"only a check is in the queue", "ps4", nil, queued("check", 1, true), nil, "Nothing waiting|ok||||"},

		{"stopped", "retro-games", in(collection.Stopped, 50*gb), nil, why(collection.NotStopped, 0), "Stopped|muted|nothing more is written until it is active again, and its tapes stay|||stopped"},
		{"for later", "retro-games", in(collection.Later, 50*gb), nil, why(collection.NotLater, 0), "Later|muted|no tape is planned until you start it||Add to queue|later"},
		{"for later, and nothing waits", "ps4", in(collection.Later, 0), nil, nil, "Later|muted|no tape is planned until you start it|||later"},

		{"a snapshot with a date", "projects-docs", nil, one(job.Job{Kind: snapshot, State: job.Scheduled, ScheduledAt: new(golden.Now.AddDate(0, 0, 12))}), nil, "31 GB changed|muted|next snapshot Dec 30, in 12 days||Snapshot now|next snapshot Dec 30"},
		{"a snapshot without a date", "projects-docs", waits(0), nil, nil, "Nothing changed|ok|no snapshot is scheduled||Snapshot now|no snapshot is scheduled"},
		{"the first snapshot", "projects-docs", func(c *collection.Collection) { c.Volumes = nil }, nil, nil, "31 GB changed|muted|there is no snapshot yet||Snapshot now|there is no snapshot yet"},
		{"a snapshot in the queue", "projects-docs", waits(gb), queued(snapshot, 2, false), nil, "1.0 GB changed|warn|waits for its turn|Queued · 2nd||queued, T011"},
		{"snapshots for later", "projects-docs", in(collection.Later, gb), nil, nil, "Later|muted|no snapshot is taken until you start it||Snapshot now|later"},
	} {
		k, c := sampleCollection(t, tt.collection)
		if tt.change != nil {
			tt.change(c)
		}
		for _, j := range tt.jobs {
			if j.Collection == "" {
				j.Collection = c.ID
			}
			k.Jobs = append(k.Jobs, j)
		}
		if tt.why != nil {
			n := *tt.why
			n.Collection, n.Name, n.Waiting = c.ID, c.Name, c.Statistics.WaitingBytes
			k.Waits = []collection.NotQueued{n}
		}
		s := k.State(*c, "here")
		if got := strings.Join([]string{s.State, string(s.Tone), s.Note, s.Place, s.Link.Label + s.Action.Label, k.GoesOnTape(*c)}, "|"); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
		if s.Action.Label != "" && (s.Action.Target != "#here" || s.Action.Of != c.Name) {
			t.Errorf("%s: the button is %+v", tt.name, s.Action)
		}
	}
}

// Every reason has words, a new one too.
func TestEveryReasonHasWordsForACollection(t *testing.T) {
	for _, reason := range collection.WhyNots {
		k, c := sampleCollection(t, "photos")
		k.Waits = []collection.NotQueued{{Collection: c.ID, Name: c.Name, Reason: reason, Waiting: 74e9, Missing: 126e9, Job: 7}}
		if s := k.State(*c, "here"); s.Note == "" || s.Short == "" {
			t.Errorf("%s: %+v", reason, s)
		}
	}
}

// Of two jobs of a collection that have begun, the pages show the one that runs.
func TestBegun(t *testing.T) {
	jobs := []job.Job{
		{ID: 1, Collection: "ps5", State: job.Queued}, {ID: 2, Collection: "ps5", State: job.Paused}, {ID: 3, Collection: "ps5", State: job.Stopped},
		{ID: 4, Collection: "ps4", State: job.Running}, {ID: 5, Collection: "ps5", State: job.Running}, {ID: 6, Collection: "ps5", State: job.Scheduled},
	}
	for n, want := range []int64{0, 2, 2, 2, 5, 5} {
		got := int64(0)
		if j := Begun("ps5", jobs[:n+1]); j != nil {
			got = j.ID
		}
		if got != want {
			t.Errorf("of the first %d jobs it is #%d, want #%d", n+1, got, want)
		}
	}
}
