package jobs

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

const (
	written, planned, lost, inQueue = library.CopyWritten, library.CopyPlanned, library.CopyLost, library.CopyQueued
	full, open                      = library.VolumeClosed, library.VolumeOpen
)

// volumeOf has copy 1 on T001, copy 2 on T101 and so on. Only a planned copy has no tape.
func volumeOf(number int, state library.VolumeState, copies ...library.CopyState) library.Volume {
	v := library.Volume{Number: number, State: state, Usage: tape.Usage{Capacity: 1500e9, Free: 40e9}}
	for i, s := range copies {
		one := library.Copy{Number: i + 1, State: s}
		if s != planned {
			one.Tape = fmt.Sprintf("T%d%02d", i, number)
		}
		v.Copies = append(v.Copies, one)
	}
	return v
}

func due(from string, copy int, why collection.WhyNot) []app.CopyDue {
	return []app.CopyDue{{NotQueued: copying.NotQueued{Collection: "c", From: library.Tape{ID: from}, Copy: copy, Reason: why, Job: 7, Plan: &copying.Plan{}}}}
}

func TestVolumeState(t *testing.T) {
	with := func(v library.Volume, copy int, change func(*library.Copy)) library.Volume {
		change(&v.Copies[copy-1])
		return v
	}
	works := func(c *library.Copy) { c.Incomplete, c.Job, c.Works = true, 58, true }
	rests := func(c *library.Copy) { c.Incomplete, c.Job = true, 58 }
	given := func(c *library.Copy) { c.Incomplete = true }
	first := func(works bool) library.Volume {
		return with(volumeOf(1, open, written, planned), 1, func(c *library.Copy) { c.Incomplete, c.Empty, c.Works = true, true, works })
	}
	left := volumeOf(1, full, lost)
	left.OnlyOlder, left.Older = true, []library.OlderCopy{{Copy: library.Copy{Number: 1, State: written, Tape: "T090"}}}
	older := volumeOf(1, full, written, planned)
	older.OlderSets = 1

	const vol1 = "T001|1.46 TB|full|full · closed|"
	for _, tt := range []struct {
		name   string
		copies int // that the collection keeps
		volume library.Volume
		due    []app.CopyDue
		links  bool   // to the button that adds the job
		want   string // tape|size|how it is|the same with more room|copies|tone|what it lacks
	}{
		{"the only copy", 1, volumeOf(1, full, written), nil, false, vol1 + "1/1|muted|"},
		{"both copies", 2, volumeOf(1, full, written, written), nil, false, vol1 + "2/2|ok|"},
		{"fewer are kept now", 1, volumeOf(1, full, written, written), nil, false, vol1 + "2/2|ok|"},
		{"fewer are kept, and one was never made", 1, volumeOf(1, full, written, planned), nil, false, vol1 + "1/2|muted|"},
		{"the old tapes are a copy", 2, older, nil, false, vol1 + "2/3|ok|"},
		{"open", 2, volumeOf(3, open, written, planned), nil, false, "T003|1.46 TB|open|open|1/2|muted|copy 2 when full"},
		{"open, three copies", 3, volumeOf(3, open, written, planned, planned), nil, false, "T003|1.46 TB|open|open|1/3|muted|copy 2 when full · copy 3 when full"},
		{"in the queue", 2, volumeOf(1, full, written, inQueue), nil, false, vol1 + "1/2|warn|copy 2 queued · T101"},
		{"in the queue, although only one is kept", 1, volumeOf(1, full, written, inQueue), nil, false, vol1 + "1/2|warn|copy 2 queued · T101"},
		{"being made", 2, with(volumeOf(1, full, written, written), 2, works), nil, false, vol1 + "1/2|warn|copy 2 being made"},
		{"its job is paused", 2, with(volumeOf(1, full, written, written), 2, rests), nil, false, vol1 + "1/2|warn|copy 2 not finished (its job waits)"},
		{"nobody knows why", 2, volumeOf(1, full, written, planned), nil, false, vol1 + "1/2|bad|copy 2 missing"},
		{"without a blank tape", 2, volumeOf(1, full, written, planned), due("T001", 2, collection.NotBlank), true, vol1 + "1/2|bad|copy 2 needs a blank tape"},
		{"the reason of another tape", 2, volumeOf(1, full, written, planned), due("T002", 2, collection.NotBlank), false, vol1 + "1/2|bad|copy 2 missing"},
		{"the reason of another copy", 2, volumeOf(1, full, written, planned), due("T001", 3, collection.NotBlank), false, vol1 + "1/2|bad|copy 2 missing"},
		{"in a moment", 2, volumeOf(1, full, written, planned), due("T001", 2, collection.NotYet), true, vol1 + "1/2|warn|copy 2 queued in a moment"},
		{"suspect", 2, volumeOf(1, full, written, planned), due("T001", 2, copying.NotChecked), true, vol1 + "1/2|bad|copy 2 waits for a check of the first one"},
		{"the job has failed", 2, volumeOf(1, full, written, planned), due("T001", 2, collection.NotFailed), true, vol1 + "1/2|bad|copy 2 missing (job failed)"},
		{"the most urgent first", 3, volumeOf(1, full, written, inQueue, planned), nil, false, vol1 + "1/3|bad|copy 3 missing · copy 2 queued · T101"},
		{"copy 2 is lost", 2, volumeOf(1, full, written, lost), due("T001", 2, collection.NotBlank), true, vol1 + "1/2|bad|copy 2 lost (needs a blank tape)"},
		{"copy 1 is lost", 2, volumeOf(1, full, lost, written), nil, false, "T101|1.46 TB|full|full · closed|1/2|bad|copy 1 lost"},
		{"everything is lost", 2, volumeOf(1, full, lost, planned), nil, false, "T001||lost|lost|0/2|bad|copy 1 lost"},
		{"left on an old tape", 1, left, nil, false, "T090|1.46 TB|left on an old tape|left on an old tape|0/1|bad|copy 1 lost"},
		{"the first files", 2, first(true), nil, false, "T001||being written|the first files are being written|0/2|muted|"},
		{"the first files, and no job", 2, first(false), nil, false, "T001||nothing on it yet|nothing on it yet|0/2|muted|"},
		{"replaced", 2, volumeOf(1, library.VolumeReplaced, written, planned), nil, false, "T001|1.46 TB|replaced by another tape|replaced by another tape|1/2|muted|"},
		{"planned", 1, volumeOf(1, library.VolumePlanned, inQueue), nil, false, "||queued · T001|queued · new tape T001|0/0|muted|"},
		{"planned without a number", 1, volumeOf(1, library.VolumePlanned, planned), nil, false, "||queued|queued|0/0|muted|"},

		// tapeshelf-gho.53
		{"cancelled halfway", 2, with(volumeOf(1, full, written, written), 2, given), due("T001", 2, collection.NotCancelled), true, vol1 + "1/2|bad|copy 2 not finished (job cancelled)"},
		{"cancelled halfway in place of a lost one", 2, with(volumeOf(1, full, written, inQueue), 2, given), nil, false, vol1 + "1/2|bad|copy 2 not finished"},
		{"copy 3 needs a tape", 3, volumeOf(1, full, written, written, planned), due("T001", 3, collection.NotBlank), true, vol1 + "2/3|bad|copy 3 needs a blank tape"},
	} {
		s := Known{Copies: tt.due}.Volume(collection.Collection{ID: "c", Copies: tt.copies}, tt.volume)
		if got := fmt.Sprintf("%s|%s|%s|%s|%d/%d|%s|%s", s.Tape, s.Used, s.Is, s.Long, s.Have, s.Want, s.CopyTone(), s.CopyText()); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
		if got := s.CopyURL() == "/jobs#jobs-not-queued"; got != tt.links {
			t.Errorf("%s: the link is %q", tt.name, s.CopyURL())
		}
	}
}

// Every reason why no job makes a copy has words.
func TestEveryReasonHasWordsForACopy(t *testing.T) {
	c, v := collection.Collection{ID: "c", Copies: 2}, volumeOf(1, full, written, planned)
	for _, reason := range copying.WhyNots {
		if got := (Known{Copies: due("T001", 2, reason)}).Volume(c, v).CopyText(); got == "copy 2 missing" || strings.Contains(got, "()") || !strings.HasPrefix(got, "copy 2 ") {
			t.Errorf("%s: %q", reason, got)
		}
	}
	v = volumeOf(1, open, written)
	v.Chains = true
	for _, reason := range collection.ChainWhyNots {
		k := Known{Chains: []app.ChainDue{{ChainDue: collection.ChainDue{Collection: "c", Copy: 2, Reason: reason}}}}
		if got := k.Volume(c, v).CopyText(); strings.Contains(got, "next snapshot") || strings.Contains(got, "()") || !strings.HasPrefix(got, "copy 2 ") {
			t.Errorf("a snapshot, %s: %q", reason, got)
		}
	}
}

func notes(k Known, c collection.Collection, news bool) string {
	var all []string
	for _, n := range k.CopyNotes(c, news) {
		all = append(all, string(n.Tone)+" "+n.Volumes+": "+n.Copy)
	}
	return strings.Join(all, "\n")
}

// A tape of snapshots is a copy of its own. Only the newest snapshot still goes on another one.
func TestCopiesOfSnapshots(t *testing.T) {
	chain := func(number int, copies ...library.CopyState) library.Volume {
		v := volumeOf(number, open, copies...)
		v.Chains = true
		return v
	}
	away := []app.ChainDue{{ChainDue: collection.ChainDue{Collection: "c", Copy: 2, Reason: collection.NotHere}}}
	for _, tt := range []struct {
		name    string
		copies  int
		volumes []library.Volume
		chains  []app.ChainDue
		want    string
	}{
		{"one is enough", 1, []library.Volume{chain(1, written)}, nil, ""},
		{"both", 2, []library.Volume{chain(1, written, written)}, nil, ""},
		{"since then two are kept", 2, []library.Volume{chain(1, written)}, nil, "muted Vol. 1: copy 2 comes with the next snapshot"},
		{"the other tape is away", 2, []library.Volume{chain(1, written)}, away, "warn Vol. 1: copy 2 missing (tape is away)"},
		{"three, and one reason", 3, []library.Volume{chain(1, written)}, away, "warn Vol. 1: copy 2 missing (tape is away)\nmuted Vol. 1: copy 3 comes with the next snapshot"},
		{"an older volume stays as it is", 2, []library.Volume{chain(1, written), chain(2, written, written)}, away, ""},
		{"the first tape is lost", 2, []library.Volume{chain(1, lost, written)}, nil, "muted Vol. 1: copy 1 comes with the next snapshot"},
		{"both tapes are lost", 2, []library.Volume{chain(1, lost, lost)}, nil, "bad Vol. 1: copy 1 lost\nbad Vol. 1: copy 2 lost"},
		{"in the queue", 2, []library.Volume{chain(1, written, inQueue)}, away, "warn Vol. 1: copy 2 queued"},
	} {
		if got := notes(Known{Chains: tt.chains}, collection.Collection{ID: "c", Copies: tt.copies, Volumes: tt.volumes}, false); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// What volumes lack is said once for all of which the same is true. Overview leaves out what is
// no news beside its chips.
func TestCopyNotes(t *testing.T) {
	making := volumeOf(6, full, written, written)
	making.Copies[1].Incomplete, making.Copies[1].Job, making.Copies[1].Works = true, 58, true
	missing := func(numbers ...int) (all []library.Volume) {
		for _, n := range numbers {
			all = append(all, volumeOf(n, full, written, planned))
		}
		return all
	}
	k := Known{Copies: due("T002", 2, collection.NotBlank)}
	for _, tt := range []struct {
		name    string
		copies  int
		volumes []library.Volume
		want    string
	}{
		{"one copy is kept", 1, missing(1, 2), ""},
		{"no volume", 2, nil, ""},
		{"all copies", 2, []library.Volume{volumeOf(1, full, written, written)}, ""},
		{"two reasons", 2, missing(1, 2, 3), "bad Vol. 1, Vol. 3: copy 2 missing\nbad Vol. 2: copy 2 needs a blank tape"},
		{"four", 2, missing(1, 3, 4, 5), "bad Vol. 1, Vol. 3, Vol. 4, Vol. 5: copy 2 missing"},
		{"more than it names", 2, missing(1, 3, 4, 5, 6), "bad 5 volumes: copy 2 missing"},
		{"the third copy", 3, []library.Volume{volumeOf(1, full, written, written, planned)}, "bad Vol. 1: copy 3 missing"}, // tapeshelf-gho.53
	} {
		if got := notes(k, collection.Collection{ID: "c", Copies: tt.copies, Volumes: tt.volumes}, true); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}
	c := collection.Collection{ID: "c", Copies: 2, Volumes: []library.Volume{
		volumeOf(1, full, written, inQueue), volumeOf(2, full, written, planned), volumeOf(4, library.VolumeReplaced, written, planned),
		volumeOf(5, open, written, planned), making, volumeOf(7, library.VolumePlanned, planned, planned),
	}}
	const news = "bad Vol. 2: copy 2 needs a blank tape\nwarn Vol. 1: copy 2 queued"
	if got := notes(k, c, true); got != news {
		t.Errorf("only news:\n%s", got)
	}
	if got := notes(k, c, false); got != news+"\nwarn Vol. 6: copy 2 being made\nmuted Vol. 5: copy 2 when full" {
		t.Errorf("all:\n%s", got)
	}
}

func TestNextVolume(t *testing.T) {
	suspect := volumeOf(1, open, written)
	suspect.Suspect = true
	for _, tt := range []struct {
		name             string
		volumes          []library.Volume
		waiting, startAt int64
		state            collection.State
		items            string
		want             string // "" for none, and whether it is by the amount
	}{
		{"the first", nil, 0, 50e9, collection.Active, "", "Vol. 1 starts at 50 GB false"},
		{"something waits", []library.Volume{volumeOf(1, full)}, 49e9, 50e9, collection.Active, "", "Vol. 2 starts at 50 GB true"},
		{"after an open one", []library.Volume{volumeOf(1, full), volumeOf(2, open)}, 60e9, 50e9, collection.Active, "", "Vol. 3 starts when Vol. 2 is full false"},
		{"after a suspect one", []library.Volume{suspect}, 49e9, 50e9, collection.Active, "", "Vol. 2 starts at 50 GB true"},
		{"in the queue", []library.Volume{volumeOf(1, library.VolumePlanned)}, 60e9, 50e9, collection.Active, "", ""},
		{"enough", nil, 50e9, 50e9, collection.Active, "", "Vol. 1 enough is waiting false"},
		{"any amount", nil, 0, 0, collection.Active, "", "Vol. 1 starts with the next new item false"},
		{"nothing is ticked", nil, 0, 50e9, collection.Active, collection.ItemsLater, "Vol. 1 starts with the next item you tick false"},
		{"something is ticked", nil, 5e9, 50e9, collection.Active, collection.ItemsLater, "Vol. 1 starts at 50 GB true"},
		{"stopped", nil, 60e9, 50e9, collection.Stopped, "", ""},
		{"later", nil, 60e9, 50e9, collection.Later, "", ""},
	} {
		c := collection.Collection{State: tt.state, Volumes: tt.volumes, Folders: make([]collection.Folder, 1)}
		c.Settings.Archive = &collection.ArchiveSettings{StartVolumeAt: tt.startAt, NewItems: tt.items}
		c.Statistics.WaitingBytes = tt.waiting
		got := ""
		if next, ok := (Known{}).NextVolume(c); ok {
			got = fmt.Sprint(next.Title, " ", next.Note, " ", next.ByAmount)
		}
		if got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	if _, ok := (Known{}).NextVolume(collection.Collection{State: collection.Active, Folders: make([]collection.Folder, 1)}); ok {
		t.Error("a snapshot has a next volume, but no setting says when it begins")
	}
}
