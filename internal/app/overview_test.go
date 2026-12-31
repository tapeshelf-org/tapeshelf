package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// TestTapeChanges has the jobs of a queue, in their order, and says when somebody has to go to
// the drive.
func TestTapeChanges(t *testing.T) {
	const hour = 3600 * 100 // bytes that the drive writes in an hour
	job1 := func(id int64, state job.State, hours int64, tapes ...string) job.Job {
		return job.Job{ID: id, Title: fmt.Sprint("Job ", id), State: state, Tapes: tapes, Progress: &job.Progress{Total: job.Amount{Bytes: hours * hour}}}
	}
	running := job1(1, job.Running, 2, "T001")
	running.Progress.Remaining, running.StartedAt, running.HoldsDrive = 30*time.Minute, new(time.Now()), true
	running.Steps = []job.Step{{Name: job.StepWrite, State: job.StepRunning}, {Name: job.StepVerify, State: job.StepPending}}
	waits := job1(2, job.Waiting, 1, "T002")
	waits.Wait = &job.Wait{Reason: job.ReasonBlankTape, Tape: "T002"}
	waits.StartedAt = new(time.Now())
	stuck := job1(3, job.Waiting, 1, "T001")
	stuck.Wait, stuck.HoldsDrive = &job.Wait{Reason: job.ReasonDecision, Problem: 1}, true
	unknown := running
	unknown.Progress = nil

	one := []drives.Drive{{}}
	loaded := []drives.Drive{{Loaded: &drives.Loaded{Tape: "T001"}}}
	volumes := []collection.Collection{{LabelName: "A", Volumes: []library.Volume{
		{Number: 1, State: library.VolumeOpen, Copies: []library.Copy{{Number: 1, Tape: "T001", State: library.CopyWritten}, {Number: 2, Tape: "T101", State: library.CopyQueued}}},
		{Number: 2, State: library.VolumePlanned, Copies: []library.Copy{{Number: 1, Tape: "T002", State: library.CopyQueued}}},
	}}}
	day := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	check := job1(4, job.Queued, 1, "T001")
	check.Steps = []job.Step{{Name: job.StepVerify}}
	copies := job1(6, job.Queued, 1, "T001", "T101")
	copies.Kind = copying.Name
	// A restore knows all of its tapes from the beginning, and takes one after the other.
	restore := job1(8, job.Queued, 1, "T001", "T002")
	restore.TapeIndex, restore.TapeCount, restore.Steps = 1, 2, []job.Step{{Name: job.StepRead}}
	resumed := restore
	resumed.TapeIndex, resumed.StartedAt = 2, new(time.Now())
	written := []collection.Collection{{LabelName: "A", Volumes: []library.Volume{
		{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, Tape: "T001", State: library.CopyWritten}}},
		{Number: 2, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, Tape: "T002", State: library.CopyWritten}}},
	}}}
	second := []drives.Drive{{Loaded: &drives.Loaded{Tape: "T002"}}}
	trips := []library.Trip{{State: library.TripPlanned, Date: day, Tapes: []library.TripTape{{Tape: "T101"}}}}

	for _, tt := range []struct {
		name   string
		drives []drives.Drive
		jobs   []job.Job
		want   string
		done   string // the jobs, and when each is done
	}{
		{"nothing", one, nil, "", ""},
		{"a scheduled one needs nobody yet", one, []job.Job{job1(1, job.Scheduled, 1, "T002")}, "", ""},
		{"waits", one, []job.Job{waits}, "2: now blank T002 A Vol. 2 copy 1", "2:2h0m0s"},
		{"waits, and another one is next", one, []job.Job{waits, job1(4, job.Queued, 1, "T001")}, "2: now blank T002 A Vol. 2 copy 1, 4: in 2h0m0s T001 A Vol. 1 copy 1", "2:2h0m0s 4:4h0m0s"},
		// 30 minutes to write, and the 2 hours of everything to read back.
		{"one writes", one, []job.Job{running, job1(4, job.Queued, 1, "T002"), job1(5, job.Queued, 1, "T001", "T101")},
			"4: in 2h30m0s blank T002 A Vol. 2 copy 1, 5: in 4h30m0s blank T101 A Vol. 1 copy 2 trip Dec 25", "1:2h30m0s 4:4h30m0s 5:6h30m0s"},
		// Half an hour is left, and a check only reads, so it takes one hour.
		{"a check comes between", one, []job.Job{running, check, job1(5, job.Queued, 1, "T002")}, "4: in 2h30m0s T001 A Vol. 1 copy 1, 5: in 3h30m0s blank T002 A Vol. 2 copy 1", "1:2h30m0s 4:3h30m0s 5:5h30m0s"},
		// It reads, writes and reads once more.
		{"a copy", one, []job.Job{copies, job1(7, job.Queued, 1, "T002")}, "6: from T001 blank T101 A Vol. 1 copy 2 trip Dec 25, 7: in 3h0m0s blank T002 A Vol. 2 copy 1", "6:3h0m0s 7:5h0m0s"},
		{"one writes, and nobody knows how long", one, []job.Job{unknown, job1(4, job.Queued, 1, "T002")}, "4: blank T002 A Vol. 2 copy 1", ""},
		{"nobody knows how long the next one takes", one, []job.Job{job1(4, job.Queued, 0, "T001"), job1(5, job.Queued, 1, "T002")}, "4: T001 A Vol. 1 copy 1, 5: blank T002 A Vol. 2 copy 1", ""},
		{"one asks something and holds the drive", one, []job.Job{stuck, job1(4, job.Queued, 1, "T002")}, "4: blank T002 A Vol. 2 copy 1", ""},
		{"two drives", append(one, one...), []job.Job{running, job1(4, job.Queued, 1, "T002")}, "4: blank T002 A Vol. 2 copy 1", ""},
		{"no drive", nil, []job.Job{job1(4, job.Queued, 1, "T002")}, "4: blank T002 A Vol. 2 copy 1", ""},
		{"its tape is in the drive", loaded, []job.Job{job1(4, job.Queued, 1, "T001"), job1(5, job.Queued, 1, "T002")}, "5: in 2h0m0s blank T002 A Vol. 2 copy 1", "4:2h0m0s 5:4h0m0s"},
		{"a restore from two tapes", one, []job.Job{restore}, "8: T001 A Vol. 1 copy 1", "8:1h0m0s"},
		{"a restore that goes on with the second one", one, []job.Job{resumed}, "8: T002 A Vol. 2 copy 1", "8:1h0m0s"},
		{"a restore whose second tape is in the drive", second, []job.Job{restore}, "", "8:1h0m0s"},
	} {
		volumes := volumes
		if tt.jobs != nil && tt.jobs[0].ID == restore.ID {
			volumes = written
		}
		var got []string
		all, done := (tapeQueue{volumes: volumes, drives: tt.drives, trips: trips, speeds: speeds{best: 100}}).times(tt.jobs)
		for _, c := range all {
			text := fmt.Sprintf("%d:", c.Job)
			if c.Due {
				text += " now"
			}
			if c.In != 0 {
				text += fmt.Sprint(" in ", c.In)
			}
			if c.From != "" {
				text += " from " + c.From
			}
			if c.Blank {
				text += " blank"
			}
			text += fmt.Sprintf(" %s %s copy %d", c.Tape, c.Name, c.Copy)
			if c.Trip != nil {
				text += " trip " + c.Trip.Format("Jan 2")
			}
			got = append(got, text)
		}
		if got := strings.Join(got, ", "); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", tt.name, got, tt.want)
		}
		if got := strings.Trim(fmt.Sprint(done), "map[]"); got != tt.done {
			t.Errorf("%s: the jobs are done in %s, want %s", tt.name, got, tt.done)
		}
	}
}

// The tape after a new LTO-9 one is needed later by the time that the drive measures the new one.
func TestTapeChangesWithCalibration(t *testing.T) {
	queued := func(id int64) job.Job {
		return job.Job{ID: id, State: job.Queued, Tapes: []string{"T002"}, Progress: &job.Progress{Total: job.Amount{Bytes: 3600 * 100}}}
	}
	volumes := []collection.Collection{{Volumes: []library.Volume{{Number: 2, Copies: []library.Copy{{Number: 1, Tape: "T002", State: library.CopyQueued}}}}}}
	all := tapeQueue{volumes: volumes, drives: []drives.Drive{{}}, speeds: speeds{best: 100}, calibration: calibrating(9, 1)}.changes([]job.Job{queued(1), queued(2)})
	if len(all) != 2 || !all[0].Blank || all[1].In != 2*time.Hour+40*time.Minute {
		t.Errorf("%+v", all)
	}
}

// The files of a replaced volume are in another one, so the old copy 2 counts for neither.
func TestReplacedVolumesDoNotCount(t *testing.T) {
	written := library.Copy{State: library.CopyWritten}
	got := totalsOf([]collection.Collection{{State: collection.Active, Volumes: []library.Volume{
		{Number: 1, State: library.VolumeReplaced, Copies: []library.Copy{{Number: 1, State: library.CopyPlanned}, written}},
		{Number: 2, State: library.VolumeClosed, Copies: []library.Copy{written, written}},
	}}})
	if got.Volumes != 1 || got.Copies != 1 || got.OneCopy != 0 {
		t.Errorf("%+v", got)
	}
}

// Only old tapes are left of a volume. It counts as one with a single copy, however many there are, because
// nobody knows whether two of them have the same.
func TestVolumesWithOnlyOldTapesCount(t *testing.T) {
	lost := library.Copy{Number: 1, State: library.CopyLost}
	got := totalsOf([]collection.Collection{{State: collection.Active, Copies: 2, Volumes: []library.Volume{
		{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{lost}, OnlyOlder: true, Older: make([]library.OlderCopy, 2)},
		{Number: 2, State: library.VolumeClosed, Copies: []library.Copy{lost}},
	}}})
	if got.Volumes != 1 || got.Copies != 0 || got.OneCopy != 1 || got.ShouldHaveMore != 1 {
		t.Errorf("%+v", got)
	}
}

// A tape that a job has only formatted is nothing on tape yet.
func TestEmptyTapesDoNotCount(t *testing.T) {
	empty := library.Copy{Number: 1, State: library.CopyWritten, Incomplete: true, Empty: true}
	got := totalsOf([]collection.Collection{{State: collection.Active, Copies: 2, Volumes: []library.Volume{{Number: 1, State: library.VolumeOpen, Copies: []library.Copy{empty}}}}})
	if got != (Totals{Begun: 1}) {
		t.Errorf("%+v", got)
	}
}

// A copy of snapshots that is not finished is none, like any other. The other tape of the chain has them.
func TestUnfinishedCopiesDoNotCount(t *testing.T) {
	first := library.Copy{Number: 1, Tape: "T001", State: library.CopyWritten}
	second := library.Copy{Number: 2, Tape: "T101", State: library.CopyWritten, Incomplete: true}
	for _, chains := range []bool{false, true} {
		v := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{first, second}, Chains: chains}
		if chains {
			v.Holders = []library.Copy{first}
		}
		all := []collection.Collection{{State: collection.Active, Copies: 2, LabelName: "Docs", Volumes: []library.Volume{v}}}
		if got := totalsOf(all); got.Volumes != 1 || got.Copies != 0 || got.OneCopy != 1 {
			t.Errorf("with chains %t: %+v", chains, got)
		}
		// The next job goes on with T101, so nobody has to buy a tape for it.
		want := []MissingCopy{{Name: "Docs Vol. 1", Copy: 2, From: "T001"}}
		if chains {
			want = nil // see ChainsNotQueued
		}
		if got := unfinishedCopies(all); !slices.Equal(got, want) || len(missingCopies(all)) != 0 {
			t.Errorf("with chains %t, nobody finishes %+v, want %+v", chains, got, want)
		}
		all[0].Copies = 1
		if got := unfinishedCopies(all); len(got) != 0 {
			t.Errorf("a collection that keeps one copy lacks %+v", got)
		}
	}
}

// A second copy is for what was written and has none, also if the first tape is not the only one.
func TestSecondCopiesOf(t *testing.T) {
	first := library.Copy{Number: 1, Tape: "T001", State: library.CopyWritten}
	used := tape.Usage{Capacity: 10, Free: 3}
	volume := func(state library.VolumeState, copies ...library.Copy) library.Volume {
		return library.Volume{State: state, Copies: copies, Usage: used}
	}
	got := SecondCopiesOf(collection.Collection{Volumes: []library.Volume{
		volume(library.VolumeClosed, first), volume(library.VolumeClosed, first),
		volume(library.VolumeClosed, first, library.Copy{Number: 2, Tape: "T103", State: library.CopyWritten}),
		volume(library.VolumeClosed, first, library.Copy{Number: 2, Tape: "T104", State: library.CopyQueued}),
		// Somebody has cancelled one halfway, and a job still works on the other one.
		volume(library.VolumeClosed, first, library.Copy{Number: 2, Tape: "T105", State: library.CopyWritten, Incomplete: true}),
		volume(library.VolumeClosed, first, library.Copy{Number: 2, Tape: "T106", State: library.CopyWritten, Incomplete: true, Job: 9}),
		volume(library.VolumeReplaced, first), volume(library.VolumeOpen, first),
		volume(library.VolumeClosed, library.Copy{Number: 1, State: library.CopyLost}),
		volume(library.VolumePlanned, library.Copy{Number: 1, Tape: "T008", State: library.CopyQueued}),
	}})
	if got.Full != 3 || got.Open != 1 || got.Bytes != 21 || got.GoesOn != 1 || got.Tapes() != 2 {
		t.Errorf("%+v", got)
	}
}

// Nobody is told to buy what is not needed, or what nobody can know.
func TestBuyingAdvice(t *testing.T) {
	for _, tt := range []struct {
		name       string
		blank      BlankTapes
		buy, spare int
	}{
		{"nothing to write", BlankTapes{}, 0, 0},
		{"enough, and one is left over", BlankTapes{Blank: 4, Planned: 1, ForWaiting: 1, ForCopies: 1}, 0, 0},
		{"just enough", BlankTapes{Blank: 3, Planned: 1, ForWaiting: 1, ForCopies: 1}, 1, 1},
		{"too few", BlankTapes{Blank: 1, Planned: 1, ForWaiting: 1, ForCopies: 1}, 3, 1},
		{"there are more than somebody has counted", BlankTapes{InDrives: 2, Planned: 1}, 0, 0},
		{"nobody has counted", BlankTapes{NotCounted: true, Planned: 9}, 0, 0},
	} {
		b := tt.blank
		b.advise()
		if b.ToBuy != tt.buy || b.Spare != tt.spare {
			t.Errorf("%s: buy %d, %d to spare, want %d and %d", tt.name, b.ToBuy, b.Spare, tt.buy, tt.spare)
		}
	}
}

// Nobody knows what is in a folder that no scan has gone through, also on a cloud mount, which every scan of
// a collection lists. A collection that is stopped writes nothing whatever is in there.
func TestUnscannedFolders(t *testing.T) {
	known := collection.Folder{Size: new(int64(0))}
	one := func(state collection.State, folders ...collection.Folder) collection.Collection {
		return collection.Collection{State: state, Folders: folders}
	}
	got := totalsOf([]collection.Collection{
		one(collection.Active, known), one(collection.Active), one(collection.Stopped, collection.Folder{}),
		one(collection.Active, known, collection.Folder{}), one(collection.Later, collection.Folder{MountKind: storage.Cloud}),
	})
	if got != (Totals{Unscanned: 2}) {
		t.Errorf("%+v", got)
	}
}

func TestWeeklyWaiting(t *testing.T) {
	for want, totals := range map[string]Totals{
		"Nothing waits to be written.": {},
		"Some folders were not scanned yet, so nobody knows whether anything waits to be written.":   {Unscanned: 1},
		"Waiting to be written: 5.0 GB in 1 collection.":                                             {Waiting: 5e9, WaitingIn: 1},
		"Waiting to be written: at least 5.0 GB in 1 collection. Some folders were not scanned yet.": {Waiting: 5e9, WaitingIn: 1, Unscanned: 1},
	} {
		if got := weeklyWaiting(totals); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
