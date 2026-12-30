package fixture

import (
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
)

// The scenario of design/screens/SnapshotsChain.html and TapeLostChain.html: everyday, but the
// snapshots of Projects & docs are taken every month, each of them has much more that is new, and
// their chain may take three tapes. So T010 and T011 belong to it, and the jobs that write
// new tapes have the numbers after them.
//
// What a tape has is what its snapshots have written, and longChainFolders says which files the
// NAS still has as they are there. pastOfLongChain finds a history of the single files with exactly these
// numbers, and what a restore needs and what is missing without a tape follow from it.

// The folders with the large files, which change all the time.
const (
	dumps       = storageDir + "/projects/homelab/dumps"
	holidayFilm = storageDir + "/projects/holiday-film"
)

func longChain() *household {
	h := aYear(snapshotsOfLongChain(), [2]string{"T012", "T013"})
	c := h.collection(docs)
	c.Settings.Snapshot.EveryMonths, c.Settings.Snapshot.ChainTapes = 1, 3
	c.waiting = contents{240 * gb, 0, 1_404}
	c.onNAS = contents{1_271 * gb, 0, 23_593}
	*c.Folders[0].Size, *c.Folders[1].Size = 1_269*gb, 2*gb

	h.contents["T009"] = contents{files: 24_550}
	h.contents["T010"] = contents{files: 6_575}
	h.contents["T011"] = contents{files: 1_426}
	h.gone = maps.Clone(h.gone)
	h.gone["T009"] = []run{{dumps, "dump-%04d.tar.zst", 7_099, 1684e5}, {storageDir + "/projects/old", "draft-%02d.odt", 19, 684e5}}
	h.gone["T010"] = []run{{dumps, "dump-%04d.tar.zst", 2_833, 1793e5}}
	h.gone["T011"] = []run{{dumps, "dump-%04d.tar.zst", 411, 1710e5}}
	h.details = maps.Clone(h.details)
	h.details["T009"] = onTape{oldest: at(2012, 4, 1, 0, 0), newest: at(2026, 5, 29, 0, 0), loads: 4, snapshots: 3}
	h.details["T010"] = onTape{oldest: at(2026, 5, 30, 0, 0), newest: at(2026, 10, 29, 0, 0), loads: 6, snapshots: 5}
	h.details["T011"] = onTape{oldest: at(2026, 10, 30, 0, 0), newest: at(2026, 11, 29, 0, 0), loads: 1, snapshots: 1}

	// The last snapshot is among the last jobs.
	j := h.findJob(54)
	end := at(2026, time.November, 30, 5, 10)
	j.Kind, j.Title, j.Collection, j.Tapes = collection.SnapshotJob, "Projects & docs · snapshot", docs, []string{"T011"}
	j.CreatedAt, j.StartedAt, j.FinishedAt = at(2026, time.November, 30, 2, 0), new(at(2026, time.November, 30, 2, 0)), &end
	j.Steps[1] = job.Step{Name: job.StepWrite, State: job.StepDone, Detail: "1,426 files, 244 GB, the first snapshot on T011"}
	h.collectFiles()
	return h.finish()
}

// collectFiles is job 57 a few minutes after its start, from a slow folder: its files wait in the staging
// folder, and the tape has not begun. When it does comes from the rule of the real buffer. See the first
// state of design/screens/JobsBars.html.
func (h *household) collectFiles() {
	const fromNAS = 62e6
	j := h.findJob(57)
	arrived, room := 28*gb, 100*gb
	took := time.Duration(arrived/fromNAS) * time.Second
	total := j.Progress.Total
	j.CreatedAt, j.StartedAt = Now.Add(-took-2*time.Minute), new(Now.Add(-took-time.Minute))
	j.Progress = &job.Progress{Total: total}
	j.Steps[1].Detail = "Copying slow files to the staging folder first, item 1 of 2"
	j.Buffer = &job.Buffer{Arrived: arrived, Waiting: arrived, Room: room, Rate: fromNAS, Starts: pipeline.Filling{
		Waiting: arrived, Room: room, Left: total.Bytes - arrived, Guess: true, Collected: arrived, Took: took, Fastest: 140e6,
	}.StartsAt()}
}

func snapshotsOfLongChain() []app.Snapshot {
	first, second, third := app.InChain{Chain: "T009"}, app.InChain{Chain: "T009", Needs: []string{"T009"}}, app.InChain{Chain: "T009", Needs: []string{"T009", "T010"}}
	taken := func(month time.Month, day int) time.Time { return at(2026, month, day, 2, 0) }
	return []app.Snapshot{
		{ID: 9, Tape: "T011", InChain: third, TakenAt: taken(time.November, 30), SizeBytes: 244 * gb, Files: 23_593, Changed: 1096, New: 330, Deleted: 85},
		{ID: 8, Tape: "T010", InChain: second, TakenAt: taken(time.October, 30), SizeBytes: 235 * gb, Files: 23_348, Changed: 1007, New: 298, Deleted: 73},
		{ID: 7, Tape: "T010", InChain: second, TakenAt: taken(time.September, 30), SizeBytes: 241 * gb, Files: 23_123, Changed: 1122, New: 305, Deleted: 97},
		{ID: 6, Tape: "T010", InChain: second, TakenAt: taken(time.August, 30), SizeBytes: 229 * gb, Files: 22_915, Changed: 893, New: 274, Deleted: 52},
		{ID: 5, Tape: "T010", InChain: second, TakenAt: taken(time.July, 30), SizeBytes: 243 * gb, Files: 22_693, Changed: 988, New: 351, Deleted: 120},
		{ID: 4, Tape: "T010", InChain: second, TakenAt: taken(time.June, 30), SizeBytes: 238 * gb, Files: 22_462, Changed: 1051, New: 286, Deleted: 64},
		{ID: 3, Tape: "T009", InChain: first, TakenAt: taken(time.May, 30), SizeBytes: 236 * gb, Files: 22_240, Changed: 1204, New: 312, Deleted: 88},
		{ID: 2, Tape: "T009", InChain: first, TakenAt: taken(time.April, 30), SizeBytes: 240 * gb, Files: 22_016, Changed: 977, New: 410, Deleted: 41},
		{ID: 1, Tape: "T009", InChain: first, TakenAt: taken(time.March, 31), Full: true, SizeBytes: 900 * gb, Files: 21_647},
	}
}

var foldersLongChain = sync.OnceValue(func() map[string]map[string]node {
	all := maps.Clone(foldersToday())
	all[docs] = longChainFolders()
	return all
})

func longChainFolders() map[string]node {
	const draft, note = "draft-%04d.odt", "note-%04d.md"
	on := func(tape string, bytes, files int64) share { return share{tape, contents{bytes, 0, files}} }
	return map[string]node{
		storageDir + "/docs": contains(node{inside: []node{
			{name: "2025", rest: note, facts: onto("T009", 12*gb/10, 0, 1_213)},
			{name: "2026", rest: draft, facts: onto("T009", 86*gb/100, 0, 800)},
		}}),
		storageDir + "/projects": contains(node{inside: []node{
			{name: "holiday-film", rest: "clip-%04d.mov", facts: facts{on: []share{on("T009", 21*gb, 122), on("T011", 64*gb, 375)}}},
			contains(node{name: "homelab", inside: []node{
				{name: "dumps", rest: "dump-%04d.tar.zst", facts: facts{
					on:      []share{on("T009", 98*gb, 600), on("T010", 67804*gb/100, 3_742), on("T011", 10972*gb/100, 640)},
					old:     []share{on("T009", 119664*gb/100, 7_099), on("T010", 50796*gb/100, 2_833), on("T011", 7028*gb/100, 411)},
					waiting: contents{240 * gb, 0, 1_404},
				}},
				{name: "notes", rest: note, facts: onto("T009", 12*gb, 0, 11_300)},
			}}),
			{name: "mesa-ps4", rest: draft, facts: onto("T009", 40*gb, 0, 1_397), inside: []node{
				contains(node{name: "build", files: []leaf{
					{name: "config.log", facts: onto("T009", 310*kb, 0, 1)}, {name: "radv.tar", facts: onto("T009", 1200*mb, 0, 1)},
				}}),
			}},
			oldProject(),
			{name: "tapeshelf", rest: draft, facts: onto("T009", 5*gb, 0, 2_000)},
		}}),
	}
}

// pastOfLongChain are all files that any snapshot of the chain has. The tape that has a file as it is
// today says which snapshots can have written it last. The changes before that go to files that
// have changed again since.
var pastOfLongChain = sync.OnceValue(func() []past {
	a := Open(LongChain)
	taken := a.home.collection(docs).snapshots
	all, before := a.pastToday()
	newest := taken[0].ID
	take := func(count int64, fits func(past) bool, set func(*past)) (left int64) {
		for i := range all {
			if p := &all[i]; count > 0 && p.last == newest && fits(*p) {
				set(p)
				count--
			}
		}
		return count
	}
	enough := func(left int64, of app.Snapshot) {
		if left > 0 {
			panic(fmt.Sprintf("fixture: the snapshot %d needs %d more files", of.ID, left))
		}
	}
	untouched := func(tape string) func(past) bool {
		return func(p past) bool {
			return p.leaf.tapeOf() == tape && p.first == 1 && p.changed == nil && (within(p.path, dumps) || within(p.path, holidayFilm))
		}
	}
	for _, s := range taken[:len(taken)-1] {
		enough(take(s.New, untouched(s.Tape), func(p *past) { p.first = s.ID }), s)
	}
	for _, s := range taken[:len(taken)-1] {
		change := func(p *past) { p.changed = append(p.changed, s.ID) }
		left := s.Changed
		if s.Tape != s.Chain {
			left = take(left, untouched(s.Tape), change)
		}
		enough(take(left, func(p past) bool {
			return p.first == 1 && !slices.Contains(p.changed, s.ID) && (p.changed != nil || p.leaf.waiting.files > 0)
		}, change), s)
	}

	number, gone := before+firstDeleted, a.home.collection(docs).gone
	for i, s := range taken[:len(taken)-1] {
		count := s.Deleted
		if s.ID == 2 {
			count -= gone // they are in a folder of today
		}
		for n := range count {
			name := fmt.Sprintf("%s/projects/homelab/tmp/note-%d-%04d.md", storageDir, s.ID, n+1)
			all = append(all, deletedFile(number, "T009", name, 12*kb, taken[i+1].ID, ""))
			number++
		}
	}
	for i := range all {
		all[i].shrunk = 18_180 * kb
	}
	return byFolder(all)
})

// tapeOf returns the tape of the snapshot that has written a file as another one has it.
func (h *household) tapeOf(p past, snapshot int64) string {
	for _, s := range h.collection(docs).snapshots {
		if s.ID == p.writtenBy(snapshot) {
			return s.Tape
		}
	}
	panic("fixture: no snapshot has written " + p.path)
}

// filesFrom is how many files of each snapshot of the long chain are on each tape.
var filesFrom = sync.OnceValue(func() map[int64]map[string]int64 {
	h, all := Open(LongChain).home, map[int64]map[string]int64{}
	for _, s := range h.collection(docs).snapshots {
		all[s.ID] = map[string]int64{}
		for _, p := range pastOfLongChain() {
			if p.in(s.ID) {
				all[s.ID][h.tapeOf(p, s.ID)]++
			}
		}
	}
	return all
})

// chainWithout is library.Recovery.Snapshots.Chain. The household keeps one copy, so no other chain has
// anything.
func (h *household) chainWithout(t library.Tape) *library.ChainWithout {
	c := &library.ChainWithout{Lacks: catalog.Amount{Files: h.contents[t.ID].files, Bytes: t.Usage.Used()}}
	for _, one := range h.tapes {
		if one.Chain == t.Chain {
			c.Tapes = append(c.Tapes, one)
			if one.ID == t.ID {
				c.Place = len(c.Tapes)
			} else if c.Place > 0 {
				c.NeededBy = append(c.NeededBy, one)
			}
		}
	}
	if len(c.Tapes) < 2 {
		return nil
	}
	for _, s := range slices.Backward(h.collection(docs).snapshots) {
		c.Snapshots = append(c.Snapshots, library.SnapshotWithout{TakenAt: s.TakenAt, Tape: s.Tape, Files: s.Files, Lacks: filesFrom()[s.ID][t.ID]})
	}
	return c
}
