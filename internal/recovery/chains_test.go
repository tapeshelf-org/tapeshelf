package recovery

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// papers makes the collection docs, whose chains of snapshots can have three tapes.
func (r *rig) papers() {
	r.Helper()
	r.must(os.MkdirAll(filepath.Join(r.nas, "docs"), 0o755))
	kind, name, three := collection.Snapshot, "docs", 3
	_, err := r.collections.Create(r.Context(), collection.Changes{Name: &name, Kind: &kind, Snapshot: &collection.SnapshotChanges{ChainTapes: &three}},
		[]collection.NewFolder{{Path: filepath.Join(r.nas, "docs"), IncludeSubfolders: true}})
	r.must(err)
}

// snapshot takes one on another day, and returns what the job says. The tapes are inserted one after the
// other whenever the job asks for one.
func (r *rig) snapshot(tapes ...*fake.Tape) string {
	r.Helper()
	r.wait(24 * time.Hour)
	r.insert(tapes[0])
	j, err := r.engine.Queue(r.Context(), archiving.SnapshotSpec("docs"))
	r.must(err)
	for _, next := range tapes[1:] {
		r.until(j.ID, job.Waiting)
		r.insert(next)
	}
	return r.until(j.ID, job.Done)
}

// chain writes a chain on three tapes, with two snapshots on the first one and one on each of the others.
func (r *rig) chain() (tapes [3]*fake.Tape) {
	r.Helper()
	large := func(what string, size int) string { return strings.Repeat(what, size/len(what)) }
	for i := range tapes {
		tapes[i] = r.blank()
	}
	r.papers()
	r.put(map[string]string{"docs/One/first.bin": large("the first one ", 11e6), "docs/One/a.txt": "a", "docs/One/b.txt": "b", "docs/One/none": ""})
	r.snapshot(tapes[0])
	r.put(map[string]string{"docs/One/a.txt": "another a"})
	r.snapshot(tapes[0])
	r.put(map[string]string{"docs/Two/second.bin": large("the second one ", 10e6), "docs/One/b.txt": "another b"})
	r.snapshot(tapes[1])
	r.must(os.Remove(filepath.Join(r.nas, "docs/One/a.txt")))
	r.put(map[string]string{"docs/Three/third.bin": large("the third one ", 11e6), "docs/One/b.txt": "b"})
	r.snapshot(tapes[2])
	if got := r.chains(); got != "T001 T002 T003" {
		r.Fatalf("the chains are %q", got)
	}
	return tapes
}

// chains returns the tapes of each chain, "/" between the chains.
func (r *rig) chains() string {
	r.Helper()
	var all []string
	last := ""
	for _, row := range r.rows("SELECT t.number, t.chain FROM tapes t JOIN volumes v ON v.id = t.volume_id WHERE t.chain IS NOT NULL ORDER BY t.chain, v.number") {
		number, chain, _ := strings.Cut(row, " ")
		if last != "" && last != chain {
			all = append(all, "/")
		}
		last, all = chain, append(all, fmt.Sprintf("T00%s", strings.TrimPrefix(number, "number=")))
	}
	return strings.Join(all, " ")
}

// addsOne takes another snapshot, which adds only one small file to the last tape of the chain.
func (r *rig) addsOne(last *fake.Tape) {
	r.Helper()
	r.goesOn()
	r.put(map[string]string{"docs/Four/new.txt": "new"})
	before := r.rows("SELECT count(*) AS n FROM tape_files")
	r.says(r.snapshot(last), "written, 1 new, 0 changed, 0 deleted.")
	if got := r.rows("SELECT count(*) - 1 AS n FROM tape_files"); !slices.Equal(got, before) {
		r.Errorf("the snapshot has written more than one thing: %s and %s", before, got)
	}
}

// The snapshots, the chain and what each snapshot needs are in the copy of the catalog on the last tape. So the
// others are not asked for, and it does not matter in which order somebody reads them.
func TestRecoverAChain(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		order []int
		has   string
	}{
		{[]int{2}, "T001 known, T002 known, T003 source"},
		{[]int{0, 1, 2}, "T001 read, T002 read, T003 source"},
		{[]int{0, 2, 1}, "T001 read, T002 read, T003 source"},
		{[]int{1, 0, 2}, "T001 read, T002 read, T003 source"},
		{[]int{1, 2, 0}, "T001 read, T002 read, T003 source"},
		{[]int{2, 0, 1}, "T001 read, T002 read, T003 source"},
		{[]int{2, 1, 0}, "T001 read, T002 read, T003 source"},
	} {
		t.Run(fmt.Sprint(tt.order), func(t *testing.T) {
			with(t, func(r *rig) {
				tapes := r.chain()
				want := r.dump()
				if n := len(want["snapshot_needs"]); n != 1+1+2+3 {
					r.Fatalf("the snapshots need %d tapes together", n)
				}
				r.lose()
				for _, i := range tt.order {
					r.read(tapes[i])
				}
				r.has(true, tt.has)
				r.same(want, r.dump())
				if len(tt.order) == 1 {
					r.addsOne(tapes[2])
				}
			})
		})
	}
}

// A scan finds that a file has changed while its duplicate is written for the same snapshot. The catalog that comes back
// has the file as it was, and so has the list of the tape, with which somebody without tapeshelf works.
func TestRecoverAVersionThatOnlyADuplicateHas(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.blank()
		r.papers()
		content := strings.Repeat("the same ", 9)
		r.put(map[string]string{"docs/a.txt": content})
		r.put(map[string]string{"docs/b.txt": content})
		r.wait(time.Minute) // now the scanner has read both
		r.drive.onCreate = func() { r.put(map[string]string{"docs/b.txt": "something else"}) }
		r.says(r.snapshot(tp), "Took a snapshot with 2 files")
		if r.drive.onCreate != nil {
			r.Fatal("nothing was written")
		}
		want := r.dump()
		if n := len(want["past_versions"]); n != 1 {
			r.Errorf("%d files have a version from before", n)
		}
		r.lose()
		r.read(tp)
		r.same(want, r.dump())
		files, _, said := ontapetest.Snapshot(r, map[string]string{"T001": tp.FilesDir()}, "T001", 1)
		if said != "" || !maps.Equal(files, map[string]string{"docs/a.txt": content, "docs/b.txt": content}) {
			r.Errorf("with the README, the snapshot has %q, and the commands say %q", files, said)
		}
	})
}

// Without the last tape, the snapshots of the others come back, and the chain goes on behind them.
func TestRecoverTheBeginningOfAChain(t *testing.T) {
	with(t, func(r *rig) {
		tapes := r.chain()
		r.lose()
		for i, want := range []struct {
			has       string
			snapshots int
			full      string
		}{{"T001 source", 2, "T001 open"}, {"T001 read, T002 source", 3, "T001 full, T002 open"}} {
			r.read(tapes[i])
			r.has(true, want.has)
			if n := len(r.rows("SELECT id FROM snapshots")); n != want.snapshots {
				r.Errorf("after the tape %d, the catalog has %d snapshots, want %d", i+1, n, want.snapshots)
			}
			if got := r.filled(); got != want.full {
				r.Errorf("after the tape %d, the tapes are %s, want %s", i+1, got, want.full)
			}
		}
		// What only T003 has is in no snapshot that the catalog knows, so it goes on the tape once more.
		r.goesOn()
		r.put(nil)
		r.says(r.snapshot(tapes[1], r.blank()), "written, 1 new, 1 changed, 1 deleted.")
	})
}

// filled says which tapes get more.
func (r *rig) filled() string {
	r.Helper()
	tapes, err := r.library.Tapes(r.Context())
	r.must(err)
	var all []string
	for _, t := range tapes {
		all = append(all, t.ID+map[bool]string{true: " full", false: " open"}[t.Full])
	}
	return strings.Join(all, ", ")
}

// The list of a tape is only about what is on it. It names files on earlier tapes, but nobody has read those.
func TestRecoverATapeOfAChainFromItsList(t *testing.T) {
	with(t, func(r *rig) {
		tapes := r.chain()
		r.must(tapes[1].Corrupt(copied, 100))
		r.must(tapes[2].Corrupt(copied, 100))
		r.lose()
		r.says(r.read(tapes[1]), "The copy of the catalog on T002 is damaged, so only the list of its own files is used.")
		r.has(true, "T002 read")
		if got := r.onTape("T002"); got != "/docs/One/b.txt  /docs/Two/second.bin " {
			r.Errorf("the catalog has on T002: %s", got)
		}
		if n := len(r.rows("SELECT id FROM files")); n != 2 {
			r.Errorf("the catalog has %d files", n)
		}
		if got := r.rows("SELECT id FROM snapshots"); len(got) != 0 || r.chains() != "T002" {
			r.Errorf("the catalog has the snapshots %v and the chains %s", got, r.chains())
		}

		// With the copy on T001, the lists of the others say that they go on with its chain.
		r.read(tapes[2])
		r.read(tapes[0])
		r.has(true, "T001 source, T002 read, T003 read")
		if got := r.chains(); got != "T001 T002 T003" {
			r.Errorf("the chains are %s", got)
		}
		if got := r.filled(); got != "T001 full, T002 full, T003 open" {
			r.Errorf("the tapes are %s", got)
		}
		r.goesOn()
		r.put(map[string]string{"docs/Four/new.txt": "new"})
		before := r.rows("SELECT count(*) AS n FROM tape_files")
		r.snapshot(tapes[2])
		if got := r.rows("SELECT count(*) - 1 AS n FROM tape_files"); !slices.Equal(got, before) {
			r.Errorf("the snapshot has written more than one thing: %s and %s", before, got)
		}
	})
}

// onTape returns the paths of what the catalog has on a tape.
func (r *rig) onTape(id string) string {
	r.Helper()
	tapes, err := r.library.Tapes(r.Context())
	r.must(err)
	row := tapes[slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == id })].Row
	var all []string
	for _, one := range r.rows(fmt.Sprintf(`WITH RECURSIVE at (id, path) AS (
			SELECT id, name FROM dirs WHERE parent_id IS NULL UNION ALL
			SELECT d.id, at.path || '/' || d.name FROM dirs d JOIN at ON d.parent_id = at.id
		) SELECT at.path || '/' || f.name AS path FROM files f JOIN at ON at.id = f.dir_id WHERE f.id IN (
			SELECT file_id FROM tape_files WHERE tape_id = %d UNION ALL
			SELECT m.file_id FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id WHERE t.tape_id = %[1]d) ORDER BY 1`, row)) {
		all = append(all, strings.TrimPrefix(one, "path="))
	}
	return strings.Join(all, " ")
}

// A tape that was full before the job could describe it anew has an old list. Nobody may take that for all of it.
func TestAListFromBeforeTheTapeWasFull(t *testing.T) {
	t.Parallel()
	for _, room := range []bool{false, true} {
		t.Run(map[bool]string{false: "no room for a new list", true: "a new list"}[room], func(t *testing.T) {
			with(t, func(r *rig) {
				one, two := r.blank(), r.blank()
				r.papers()
				r.put(map[string]string{"docs/One/a.bin": strings.Repeat("a", 1e6)})
				r.snapshot(one)
				r.put(map[string]string{"docs/Five/b.bin": strings.Repeat("b", 1e6), "docs/Three/c.bin": strings.Repeat("c", 3e6)})
				r.must(one.EndAt(4e6))
				if room {
					// A real tape has some room behind its early end, which is enough for a description.
					r.drive.onMount = func() { r.drive.onMount = func() { r.must(one.EndAt(20e6)) } }
				}
				r.snapshot(one, two)
				want := r.dump()

				r.lose()
				told := r.read(one)
				if room {
					r.says(told, "While a snapshot was written, T001 was full. The next tape of the chain has that snapshot, if it was finished.")
					r.has(true, "T001 source")
				} else {
					r.says(told, "T001 has 1 file that the list on it does not have, and the catalog does not know it.")
					r.says(told, "with a warning: true")
					r.has(true, "T001 damaged")
					if got := r.filled(); got != "T001 full" {
						r.Errorf("the tapes are %s", got)
					}
				}
				if n := len(r.rows("SELECT id FROM snapshots")); n != 1 {
					r.Errorf("the catalog has %d snapshots", n)
				}

				// The copy on T002 knows them, so nothing is missing any more, whatever was read before.
				if told := r.read(two); strings.Contains(told, "warning: true") {
					r.Errorf("the job says %s", told)
				}
				r.has(true, "T001 read, T002 source")
				r.same(want, r.dump())
				r.lose()
				r.read(two)
				if told := r.read(one); strings.Contains(told, "warning: true") || strings.Contains(told, "was full") {
					r.Errorf("the job says %s", told)
				}
				r.has(true, "T001 read, T002 source")
				r.same(want, r.dump())

				// Reading the old tape once more after the setup changes nothing either.
				r.goesOn()
				if told := r.read(one); strings.Contains(told, "warning: true") {
					r.Errorf("after the setup, the job says %s", told)
				}
				r.has(false, "")
			})
		})
	}
}

// After the setup, a tape can also be one that an old backup knows only from before.
func TestAnOldListAfterTheSetup(t *testing.T) {
	with(t, func(r *rig) {
		one, two := r.blank(), r.blank()
		r.papers()
		r.put(map[string]string{"docs/One/a.bin": strings.Repeat("a", 1e6)})
		r.snapshot(one)
		backup := r.TempDir()
		r.must(r.store.CopyTo(r.Context(), filepath.Join(backup, store.FileName)))
		r.put(map[string]string{"docs/Five/b.bin": strings.Repeat("b", 1e6), "docs/Three/c.bin": strings.Repeat("c", 3e6)})
		r.must(one.EndAt(4e6))
		r.snapshot(one, two)
		r.close()
		r.insert(nil)
		r.open(backup)

		told := r.read(one)
		r.says(told, "T001 has 1 file that the list on it does not have, and the catalog does not know it.")
		r.says(told, "Otherwise, a check of T001 finds it.")
		r.has(false, "T001 damaged")
		r.read(two)
		if r.has(false, "T001 damaged"); r.filled() != "T001 full, T002 open" || r.chains() != "T001 T002" {
			r.Errorf("the tapes are %s, and the chains %s", r.filled(), r.chains())
		}
	})
}

// The newest copy of the catalog asks for a tape that was still open then, and the list on that is older than
// its newest files.
func TestAnOldListOfATapeThatIsAskedFor(t *testing.T) {
	with(t, func(r *rig) {
		one, games, two := r.blank(), r.blank(), r.blank()
		r.papers()
		r.put(map[string]string{"docs/One/a.bin": strings.Repeat("a", 1e6)})
		r.snapshot(one)
		r.put(things("games"))
		r.archive("games", games)
		r.put(map[string]string{"docs/Five/b.bin": strings.Repeat("b", 1e6), "docs/Three/c.bin": strings.Repeat("c", 3e6)})
		r.must(one.EndAt(4e6))
		r.snapshot(one, two)
		r.lose()
		r.read(games)
		r.has(true, "T001 wanted, T002 source")
		r.says(r.read(one), "T001 has 1 file that the list on it does not have")
		if s := r.has(true, "T001 damaged, T002 source"); !s.Tapes[0].OldList || s.Tapes[1].OldList {
			r.Errorf("the page has to say that the list of T001 is old, and not that it is damaged: %+v", s.Tapes)
		}
		if r.filled() != "T001 full, T002 open" {
			r.Errorf("the tapes are %s", r.filled())
		}
	})
}
