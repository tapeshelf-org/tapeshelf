package buffer

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

const (
	gb = 1e9
	mb = 1e6
)

var today = time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)

// usual is an LTO-5 drive, a share of the NAS and a staging folder on a disk with enough room.
func usual() Now {
	return Now{
		At: today, Generation: 5, Size: 100 * gb, StageBelow: 47 * mb, Answers: map[string]Given{},
		Folder: storage.OwnFolder{Path: "/staging", State: storage.Available, FreeBytes: 900 * gb, Disk: "device sdb", Kind: storage.Local},
		Mounts: []storage.Mount{{Path: "/storage/movies", Kind: storage.Network, Disk: "server nas"}},
	}
}

// wrote is a job that has written 300 GB, a fifth of a tape, from the share.
func wrote(f pipeline.Flow) Record {
	if f.Bytes == 0 {
		f.Bytes = 300 * gb
	}
	if f.ReadTime == 0 {
		f.Read, f.ReadTime = 38*gb, 1000*time.Second // 38 MB/s
	}
	f.Took = 3 * time.Hour
	return Record{Job: 57, Source: "/storage/movies", At: today, Tape: TapeFor(5), Disk: "device sdb", Flow: f}
}

func fast(f pipeline.Flow) Record {
	f.Read, f.ReadTime = 100*gb, 1000*time.Second // 100 MB/s
	return wrote(f)
}

func adviceOf(t *testing.T, now Now, records ...Record) Source {
	t.Helper()
	all := Advise(records, now)
	if len(all) != 1 {
		t.Fatalf("%d sources: %+v", len(all), all)
	}
	return all[0]
}

// Every reason why a tape stops too often, and what to do about it, when the job is over.
func TestReasons(t *testing.T) {
	refused := func(o pipeline.Obstacle) Record {
		return wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: o, Largest: 40 * gb})
	}
	for _, tt := range []struct {
		name   string
		job    Record
		now    func(*Now)
		reason Reason
		want   string // the remedies
	}{
		{"no folder", refused(pipeline.NoFolder), func(n *Now) { n.Folder = storage.OwnFolder{Path: "/staging", State: storage.Missing} }, NoFolder, "[mount_folder]"},
		{"not writable", refused(pipeline.Unusable), func(n *Now) { n.Folder.State = storage.ReadOnly }, Unusable, "[repair_folder]"},
		{"no room", refused(pipeline.NoRoom), func(n *Now) { n.Folder.FreeBytes = 10 * gb }, TooSmall, "[make_room]"},
		{"too small for the largest file", refused(pipeline.NoRoom), func(n *Now) { n.Folder.FreeBytes = 35 * gb }, TooSmall, "[make_room]"},
		{"always full", wrote(pipeline.Flow{Staged: 300 * gb, Refills: 60, Cramped: 60}), func(n *Now) { n.Folder.FreeBytes = 6 * gb }, TooSmall, "[make_room]"},
		{"the setting is too small", wrote(pipeline.Flow{Staged: 300 * gb, Refills: 30}), func(n *Now) { n.Size = 10 * gb }, TooSmall, "[raise_size]"},
		{"the disk of the source", refused(pipeline.SameDisk), func(n *Now) { n.Mounts[0].Kind, n.Mounts[0].Disk = storage.Local, "device sdb" }, SameDisk, "[other_disk]"},
		{"a disk that is too slow", refused(pipeline.SlowDisk), nil, SlowDisk, "[other_disk]"},
		{"a disk that was too slow from there", wrote(pipeline.Flow{Staged: 300 * gb, Stops: 220, Spooled: 30 * gb, SpoolTime: 1000 * time.Second}), nil, SlowDisk, "[other_disk]"},
		{"switched off", wrote(pipeline.Flow{Stops: 220}), func(n *Now) { n.StageBelow = 0 }, SwitchedOff, "[stage_below]"},
		{"switched off, and no folder", wrote(pipeline.Flow{Stops: 220}), func(n *Now) { n.StageBelow, n.Folder.State = 0, storage.Missing }, SwitchedOff, "[mount_folder stage_below]"},
		{"fast, with gaps", fast(pipeline.Flow{Stops: 220, Idle: time.Hour}), nil, Gaps, "[stage_source]"},
		{"fast, with gaps, and no folder", fast(pipeline.Flow{Stops: 220}), func(n *Now) { n.Folder.State = storage.Missing }, Gaps, "[mount_folder stage_source]"},
		{"found out late", refused(pipeline.FoundLate), nil, FoundLate, "[stage_source]"},

		// Somebody has changed something since, so the next job has to show it.
		{"a folder is there now", refused(pipeline.NoFolder), nil, NoFolder, "[]"},
		{"another disk is there now", refused(pipeline.SlowDisk), func(n *Now) { n.Folder.Disk = "device nvme0n1" }, SlowDisk, "[]"},
		{"it goes there always now", fast(pipeline.Flow{Stops: 220}), func(n *Now) { n.Always = []string{"/storage"} }, Gaps, "[]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := usual()
			if tt.now != nil {
				tt.now(&now)
			}
			s := adviceOf(t, now, tt.job)
			if s.State != Stops || s.Reason != tt.reason || fmt.Sprint(s.Remedies) != tt.want {
				t.Errorf("%s, %s, %v, want %s, %s", s.State, s.Reason, s.Remedies, tt.reason, tt.want)
			}
			if s.Proposal == nil || !s.Proposal.Worth || s.Ask != (tt.want != "[]") {
				t.Errorf("ask = %t, the proposal is %+v", s.Ask, s.Proposal)
			}
		})
	}
}

// Nothing is proposed for a source that keeps the tape running, for a few stops, and for what is
// meant.
func TestNoReason(t *testing.T) {
	for _, tt := range []struct {
		name string
		job  Record
		want State
	}{
		{"no stop", fast(pipeline.Flow{}), Steady},
		{"fast and slow, and no stop", wrote(pipeline.Flow{}), Steady},
		{"a few stops", fast(pipeline.Flow{Stops: 9}), Steady},
		{"a few stops in a short job", fast(pipeline.Flow{Stops: 9, Bytes: 60 * gb}), Steady},
		{"less than a hundred for a full tape", fast(pipeline.Flow{Stops: 20}), Steady},
		{"many stops, but the job was short", fast(pipeline.Flow{Stops: 400, Bytes: 49 * gb}), Unknown},
		{"one stop for each buffer", wrote(pipeline.Flow{Staged: 300 * gb, Refills: 2}), Buffered},
		{"a buffer, and a stop now and then", wrote(pipeline.Flow{Staged: 300 * gb, Refills: 2, Stops: 5}), Buffered},
		{"not staged, but it did no harm", wrote(pipeline.Flow{Refused: 300 * gb, Obstacle: pipeline.NoFolder, Stops: 3}), Steady},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := usual()
			now.Mounts[0].Speed.BytesPerSecond = 0
			s := adviceOf(t, now, tt.job)
			if s.State != tt.want || s.Reason != "" || s.Proposal != nil || s.Ask || s.Remedies != nil {
				t.Errorf("%+v, want %s", s, tt.want)
			}
		})
	}
}

// The same number of stops is a lot for a job that has written little, and nothing for a tape
// of LTO-9.
func TestTheLimitIsForAFullTape(t *testing.T) {
	long := fast(pipeline.Flow{Stops: 60, Bytes: 4e12})
	long.Tape = TapeFor(9)
	now := usual()
	now.Generation = 9
	if s := adviceOf(t, now, long); s.State != Stops {
		t.Errorf("60 stops for 4 of 18 TB: %+v", s)
	}
	long.Stops = 20
	if s := adviceOf(t, now, long); s.State != Steady {
		t.Errorf("20 stops for 4 of 18 TB: %+v", s)
	}
}

// Before the first job, the test of the mounts says it.
func TestBeforeTheFirstTape(t *testing.T) {
	missing := func(n *Now) { n.Folder = storage.OwnFolder{Path: "/staging", State: storage.Missing} }
	for _, tt := range []struct {
		name  string
		speed int64
		now   func(*Now)
		want  string
	}{
		{"fast", 110 * mb, missing, "steady "},
		{"slow, with a folder", 38 * mb, nil, "buffered "},
		{"slow, without one", 38 * mb, missing, "expected no_folder [mount_folder] ask"},
		{"slow, with a small one", 38 * mb, func(n *Now) { n.Folder.FreeBytes = 5 * gb }, "expected too_small [make_room] ask"},
		{"slow, and switched off", 38 * mb, func(n *Now) { n.StageBelow = 0 }, "expected switched_off [stage_below] ask"},
		{"nearly fast enough, without one", 46_800_000, missing, "steady "},
		{"the same for LTO-9", 110 * mb, func(n *Now) { n.Generation, n.StageBelow = 9, 177*mb; missing(n) }, "expected no_folder [mount_folder raise_size] ask"},
		{"not measured", 0, missing, "unknown "},
		{"no drive", 38 * mb, func(n *Now) { n.Generation, n.StageBelow = 0, 0; missing(n) }, "unknown "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := usual()
			now.Mounts[0].Speed.BytesPerSecond = tt.speed
			if tt.now != nil {
				tt.now(&now)
			}
			s := adviceOf(t, now)
			got := fmt.Sprintf("%s %s", s.State, s.Reason)
			if s.Proposal != nil {
				got += fmt.Sprintf(" %v", s.Remedies)
				if s.Proposal.Measured {
					t.Error("nothing was measured")
				}
			}
			if s.Ask {
				got += " ask"
			}
			if got != tt.want {
				t.Errorf("%q, want %q", got, tt.want)
			}
		})
	}
}

func TestProposal(t *testing.T) {
	now := usual()
	now.Folder.State = storage.Missing
	p := adviceOf(t, now, wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: pipeline.NoFolder, Largest: 140 * gb})).Proposal
	// 220 stops for 300 GB, and three hours. A buffer adds 1.5 TB at 140 MB/s, which is 3 hours.
	if p.Size != 100*gb || p.Room != 141*gb || p.DiskSpeed != 47*mb || !p.Measured || p.Without.Stops != 1100 || p.With.Stops != 14 ||
		p.Without.Time != 15*time.Hour || p.With.Time.Round(time.Minute) != 17*time.Hour+59*time.Minute {
		t.Errorf("%+v", p)
	}

	// Half of the room is enough as well, but with a tenth, the tape stops 149 times.
	job := wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: pipeline.NoFolder, Largest: 5 * gb})
	for free, want := range map[int64]string{56 * gb: "50 GB, 29 stops, []", 16 * gb: "100 GB, 14 stops, [make_room]"} {
		now := usual()
		now.Folder.FreeBytes = free
		s := adviceOf(t, now, job)
		if got := fmt.Sprintf("%d GB, %d stops, %v", s.Proposal.Size/gb, s.Proposal.With.Stops, s.Remedies); got != want {
			t.Errorf("%d GB free: %s, want %s", free/gb, got, want)
		}
	}
}

// A buffer that brings little is not worth a question, and the proposal says so.
func TestNotWorthIt(t *testing.T) {
	now := usual()
	now.Generation, now.StageBelow = 8, 112*mb
	job := fast(pipeline.Flow{Stops: 110, Bytes: 12e12, Largest: gb})
	job.Tape = TapeFor(8)
	s := adviceOf(t, now, job)
	if s.State != Stops || s.Proposal.Size != 150*gb || s.Proposal.Without.Stops != 110 || s.Proposal.With.Stops != 79 || s.Proposal.Worth || s.Ask {
		t.Errorf("%+v, %+v", s, s.Proposal)
	}
}

func TestAnswers(t *testing.T) {
	now := usual()
	now.Folder.State = storage.Missing
	job := wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: pipeline.NoFolder})
	for _, tt := range []struct {
		given Given
		ask   bool
	}{
		{Given{}, true},
		{Given{NotNow, today.Add(-29 * 24 * time.Hour)}, false},
		{Given{NotNow, today.Add(-31 * 24 * time.Hour)}, true},
		{Given{Never, today.Add(-900 * 24 * time.Hour)}, false},
	} {
		now.Answers = map[string]Given{"/storage/movies": tt.given}
		if s := adviceOf(t, now, job); s.Ask != tt.ask || s.Given != tt.given || s.State != Stops {
			t.Errorf("%+v: %+v", tt.given, s)
		}
		now.Answers = map[string]Given{"/storage/photos": tt.given}
		if s := adviceOf(t, now, job); !s.Ask {
			t.Errorf("the answer for another source counts: %+v", s)
		}
	}
}

// The newest job that has written enough decides, and an earlier one shows what has changed.
func TestWhetherItHelped(t *testing.T) {
	bad := wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: pipeline.NoFolder})
	good := wrote(pipeline.Flow{Staged: 300 * gb, Refills: 2})
	good.Job, good.At = 60, today.Add(time.Hour)
	short := wrote(pipeline.Flow{Stops: 5, Bytes: gb})
	short.Job = 61
	s := adviceOf(t, usual(), short, good, bad)
	if s.State != Buffered || s.Last == nil || s.Last.Job != 60 || s.Before == nil || s.Before.Job != 57 || s.Ask {
		t.Errorf("%+v", s)
	}
	if s := adviceOf(t, usual(), bad, good); s.State != Stops || s.Last.Job != 57 || s.Before != nil {
		t.Errorf("%+v", s)
	}
	// Another drive needs something else.
	now := usual()
	now.Generation, now.StageBelow = 9, 177*mb
	if s := adviceOf(t, now, bad); s.Last != nil {
		t.Errorf("a job on LTO-5 counts for a drive of LTO-9: %+v", s)
	}
}

// The first large file of a job is on its way before anybody knows how slow its folder is. A
// longer job does not have more of that, so it is no share of a tape.
func TestTheFirstFileDoesNotCount(t *testing.T) {
	f := pipeline.Flow{Bytes: 66 * gb, Staged: 49 * gb, Refused: 17 * gb, Obstacle: pipeline.FoundLate, Stops: 14}
	if s := adviceOf(t, usual(), wrote(f)); s.State != Buffered || s.Ask {
		t.Errorf("%+v", s)
	}
	f.Bytes, f.Staged, f.Refused, f.Stops = 400*gb, 100*gb, 300*gb, 220 // a very large file
	if s := adviceOf(t, usual(), wrote(f)); s.Reason != FoundLate || !s.Ask {
		t.Errorf("%+v", s)
	}
}

// What is worth a card and a message: a tape that has stopped, and one that does not any more.
func TestNews(t *testing.T) {
	now := usual()
	now.Folder.State = storage.Missing
	bad := wrote(pipeline.Flow{Stops: 220, Refused: 300 * gb, Obstacle: pipeline.NoFolder})
	now.Mounts = append(now.Mounts, storage.Mount{Path: "/storage/cloud", Speed: storage.Speed{State: storage.Measured, BytesPerSecond: 18 * mb}})
	paths := func(records ...Record) (list []string) {
		for _, s := range News(Advise(records, now), now.At) {
			list = append(list, s.Path)
		}
		return list
	}
	if got := paths(bad); !slices.Equal(got, []string{"/storage/movies"}) { // nobody has written from the cloud
		t.Errorf("%q", got)
	}
	now.Answers["/storage/movies"] = Given{Never, today}
	if got := paths(bad); len(got) > 0 {
		t.Errorf("%q", got)
	}

	now = usual() // the folder is there
	good := wrote(pipeline.Flow{Staged: 300 * gb, Refills: 2})
	good.Job, good.At = 60, today.Add(time.Hour)
	later := good
	later.Job, later.At = 61, today.Add(48*time.Hour)
	for after, want := range map[time.Duration]int{time.Hour: 1, 72 * time.Hour: 1, 73 * time.Hour: 0} {
		now.At = today.Add(after)
		if got := paths(later, good, bad); len(got) != want {
			t.Errorf("after %s: %q, want %d", after, got, want)
		}
	}
	if got := paths(later, good); len(got) > 0 {
		t.Errorf("it was never bad: %q", got)
	}
}

// As long as no job has needed a buffer, nobody looks at the mounts for it.
func TestNeeded(t *testing.T) {
	for _, tt := range []struct {
		flow pipeline.Flow
		want bool
	}{
		{pipeline.Flow{}, false},
		{pipeline.Flow{Stops: 9}, false},
		{pipeline.Flow{Stops: 220}, true},
		{pipeline.Flow{Staged: 300 * gb, Refills: 2}, true},
		{pipeline.Flow{Bytes: gb, Stops: 220}, false},
	} {
		if got := Needed([]Record{wrote(tt.flow)}); got != tt.want {
			t.Errorf("%+v: %t", tt.flow, got)
		}
	}
}

// Copies and rebuilt tapes come from the staging folder, so only its disk can be too slow.
func TestTheStagingFolderItself(t *testing.T) {
	copied := Record{Job: 62, Source: "/staging", At: today, Tape: TapeFor(5), Disk: "device sdb", Flow: pipeline.Flow{
		Bytes: 1400 * gb, Stops: 900, Read: 40 * gb, ReadTime: 1000 * time.Second, Took: 10 * time.Hour,
	}}
	list := Advise([]Record{copied}, usual())
	i := slices.IndexFunc(list, func(s Source) bool { return s.Path == "/staging" })
	if len(list) != 2 || i < 0 {
		t.Fatalf("%+v", list)
	}
	s := list[i]
	if s.Reason != SlowDisk || fmt.Sprint(s.Remedies) != "[other_disk]" || !s.Ask || s.Proposal.Size != 0 || s.Proposal.With.Stops != 0 || s.Proposal.DiskSpeed != 47*mb {
		t.Errorf("%+v, %+v", s, s.Proposal)
	}
	now := usual()
	now.Folder.Disk = "device nvme0n1"
	for _, s := range Advise([]Record{copied}, now) {
		if s.Ask {
			t.Errorf("another disk is there: %+v", s)
		}
	}
}

func TestWithin(t *testing.T) {
	for _, tt := range []struct {
		path, folder string
		want         bool
	}{{"/storage/a", "/storage/a", true}, {"/storage/a/b", "/storage/a", true}, {"/storage/ab", "/storage/a", false}, {"/storage", "/storage/a", false}, {"/storage", "/", true}} {
		if Within(tt.path, tt.folder) != tt.want {
			t.Errorf("Within(%q, %q) is not %t", tt.path, tt.folder, tt.want)
		}
	}
}
