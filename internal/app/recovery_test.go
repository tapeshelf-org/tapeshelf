package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Nobody may read that the NAS has everything if a scan could not look.
func TestNotSeen(t *testing.T) {
	all := []collection.Collection{
		{ID: "ps5", Folders: []collection.Folder{{Path: "/storage/games/ps5"}, {Path: "/storage/more"}}},
		{ID: "games", Folders: []collection.Folder{{Path: "/storage/games"}}},
		{ID: "new", Folders: []collection.Folder{{Path: "/storage/new", Unseen: true}}},
	}
	problems := func(paths ...string) (r scan.Report) {
		for _, path := range paths {
			r.Problems = append(r.Problems, scan.Problem{Path: path})
		}
		return r
	}
	tooMany := problems("/storage/films")
	tooMany.MoreProblems = 3
	for _, tt := range []struct {
		name, collection string
		last             scan.Report
		want             []string
	}{
		{"all is well", "ps5", scan.Report{}, nil},
		{"one of its folders", "ps5", problems("/storage/games/ps5"), []string{"/storage/games/ps5"}},
		{"a folder in one of them", "ps5", problems("/storage/games/ps5/a", "/storage/games/ps5/b"), []string{"/storage/games/ps5/a", "/storage/games/ps5/b"}},
		{"in the folder of another one", "games", problems("/storage/games/ps5/a"), nil},
		{"the same beginning", "ps5", problems("/storage/games/ps5-old", "/storage/mor"), nil},
		{"all of the storage", "ps5", problems("/storage"), []string{"/storage/games/ps5", "/storage/more"}},
		{"the folder above", "ps5", problems("/storage/games"), []string{"/storage/games/ps5"}},
		{"not found since the recovery", "new", scan.Report{}, []string{"/storage/new"}},
		{"not found and a problem", "new", problems("/storage/new"), []string{"/storage/new"}},
		{"more than the list has", "ps5", tooMany, []string{"/storage/games/ps5", "/storage/more"}},
	} {
		if got := notSeen(all, tt.collection, tt.last); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// With one drive, a rebuild reads every source into the staging folder before it writes, so the
// plan counts that time too (tapeshelf-cqg.30).
func TestTimeReads(t *testing.T) {
	t.Parallel()
	old := library.Tape{ID: "T001", Generation: 5, Condition: library.Damaged, Usage: tape.Usage{Capacity: 1500e9, Free: 100e9}}
	copy2 := library.OtherTape{Tape: library.Tape{ID: "T101", Generation: 5}, Amount: catalog.Amount{Files: 9, Bytes: 14e9}}
	away := copy2
	away.Away = true
	older := library.OtherTape{Tape: library.Tape{ID: "T050", Generation: 4}, Amount: catalog.Amount{Files: 1, Bytes: 12e9}}
	speed := func(g tape.Generation) int64 { _, best := g.Native(); return best }
	plan := func(change func(p *RecoveryPlan)) RecoveryPlan {
		p := RecoveryPlan{Recovery: library.Recovery{Tape: old, OnNAS: catalog.Amount{Files: 10, Bytes: 220e9}, Others: []library.OtherTape{copy2}}}
		if change != nil {
			change(&p)
		}
		return p
	}
	for _, tt := range []struct {
		name     string
		plan     RecoveryPlan
		oldReads bool
		want     string
		read     time.Duration
	}{
		// 1.4 TB at 140 MB/s, 220 GB at 110 MB/s, 14 GB at 140 MB/s.
		{"every source", plan(nil), true, "[T001 1400000000000 2h46m40s] [ 220000000000 33m20s] [T101 14000000000 1m40s]", 3*time.Hour + 21*time.Minute + 40*time.Second},
		{"no drive reads the old tape", plan(nil), false, "[ 220000000000 33m20s] [T101 14000000000 1m40s]", 35 * time.Minute},
		{"lost", plan(func(p *RecoveryPlan) { p.Tape.Condition = library.Lost }), true, "[ 220000000000 33m20s] [T101 14000000000 1m40s]", 35 * time.Minute},
		{"destroyed", plan(func(p *RecoveryPlan) { p.Tape.Condition = library.Destroyed }), true, "[ 220000000000 33m20s] [T101 14000000000 1m40s]", 35 * time.Minute},
		// A copy that is away is read only by "Wait for T101".
		{"away", plan(func(p *RecoveryPlan) { p.Tape.Condition, p.Others = library.Lost, []library.OtherTape{away} }), true, "[ 220000000000 33m20s] [T101 14000000000 1m40s away]", 33*time.Minute + 20*time.Second},
		{"no drive reads the copy", plan(func(p *RecoveryPlan) { p.Tape.Condition, p.CannotRead = library.Lost, []string{"T101"} }), true, "[ 220000000000 33m20s]", 33*time.Minute + 20*time.Second},
		{"a generation that nobody knows", plan(func(p *RecoveryPlan) { p.Tape.Condition, p.Others = library.Lost, []library.OtherTape{older} }), true, "[ 220000000000 33m20s] [T050 12000000000 0s]", 0},
		// The last check says what the old tape still has, so the NAS gives only the rest.
		{"what a check has read", plan(func(p *RecoveryPlan) {
			p.Damage = &library.Damage{Reading: catalog.Reading{OnNAS: catalog.Amount{Files: 1, Bytes: 11e9}}}
		}), true, "[T001 1400000000000 2h46m40s] [ 11000000000 1m40s]", 2*time.Hour + 48*time.Minute + 20*time.Second},
		// Nothing else has 3 GB, and a check could not read 200 MB of them on the old tape.
		{"without an end of data", plan(func(p *RecoveryPlan) {
			p.Tape.NoEndAt, p.Nowhere = new(time.Now()), catalog.Amount{Files: 3, Bytes: 3e9}
			p.Damage = &library.Damage{Reading: catalog.Reading{OnNAS: catalog.Amount{Files: 1, Bytes: 11e9}, Nowhere: catalog.Amount{Files: 1, Bytes: 200e6}}}
		}), true, "[ 220000000000 33m20s] [T101 14000000000 1m40s] [T001 2800000000 20s]", 35*time.Minute + 20*time.Second},
		{"without an end of data, and other sources have everything", plan(func(p *RecoveryPlan) { p.Tape.NoEndAt = new(time.Now()) }), true, "[ 220000000000 33m20s] [T101 14000000000 1m40s]", 35 * time.Minute},
		{"the NAS has nothing", plan(func(p *RecoveryPlan) { p.Tape.Condition, p.OnNAS, p.Others = library.Lost, catalog.Amount{}, nil }), true, "", 0},
	} {
		p := tt.plan
		p.TimeReads(tt.oldReads, speed, 110e6)
		got := ""
		for _, r := range p.Read {
			one := fmt.Sprintf("[%s %d %s", r.Tape, r.Bytes, r.Takes)
			if r.Away {
				one += " away"
			}
			got += one + "] "
		}
		if got = strings.TrimSpace(got); got != tt.want || p.ReadTime() != tt.read {
			t.Errorf("%s: %s and %s, want %s and %s", tt.name, got, p.ReadTime(), tt.want, tt.read)
		}
	}
	if p := (RecoveryPlan{Read: []RebuildRead{{Tape: "T001", Bytes: 1, Takes: time.Hour}, {Bytes: 1}}}); p.ReadTime() != 0 {
		t.Errorf("a source that nobody can time: %s", p.ReadTime())
	}
}

// The NAS is as fast as the slowest mount of the collection that anybody has measured.
func TestSlowestOf(t *testing.T) {
	t.Parallel()
	sources := []buffer.Source{{Path: "/storage", Speed: 500e6}, {Path: "/storage/games", Speed: 80e6}, {Path: "/storage/photos"}, {Path: "/storage/games/ps5", Speed: 200e6}}
	folders := func(paths ...string) (all []collection.Folder) {
		for _, p := range paths {
			all = append(all, collection.Folder{Path: p})
		}
		return all
	}
	for _, tt := range []struct {
		folders []collection.Folder
		want    int64
	}{
		{folders("/storage/games/ps5"), 200e6},
		{folders("/storage/games/ps4"), 80e6},
		{folders("/storage/games-old"), 500e6},
		{folders("/storage/games/ps5", "/storage/games/ps4"), 80e6},
		{folders("/storage/photos/2024"), 0}, // its mount was never measured
		{folders("/elsewhere"), 0},
		{nil, 0},
	} {
		if got := slowestOf(tt.folders, sources); got != tt.want {
			t.Errorf("%v: %d, want %d", tt.folders, got, tt.want)
		}
	}
}

// A drive reads a tape as fast as it has read back tapes lately, but an older one no faster than its
// generation can.
func TestReadingSpeed(t *testing.T) {
	t.Parallel()
	measured := speeds{best: 160e6, measured: map[job.Pass]int64{{Kind: collection.WriteJob, Step: job.StepVerify}: 150e6}}
	for _, tt := range []struct {
		s    speeds
		g    tape.Generation
		want int64
	}{
		{speeds{best: 140e6}, 5, 140e6},
		{measured, 6, 150e6},
		{measured, 5, 140e6},
		{measured, 4, 150e6}, // nobody knows LTO-4, so the drive is the limit
		{speeds{}, 4, 0},
	} {
		if got := tt.s.reading(tt.g); got != tt.want {
			t.Errorf("%+v, LTO-%d: %d, want %d", tt.s, tt.g, got, tt.want)
		}
	}
}
