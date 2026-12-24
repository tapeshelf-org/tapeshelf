package collection_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	registry "github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// chains takes snapshots of the collection docs on tapes that exist only in the catalog, each as the
// plan says. The sizes are in GB.
type chains struct {
	*library
	registry *registry.Library
	files    map[string]docFile
	copy     int
	// full is SnapshotWork.Full.
	full bool
	// nameless writes without a note of the names, as before the catalog had them.
	nameless bool
	job      int64
	block    int64
	changes  int
}

type docFile struct {
	content string
	size    int
}

// newDocs returns a collection of 1,300 GB, of which one chain may take so many tapes.
func newDocs(t *testing.T, chainTapes int) *chains {
	c := &chains{library: newLibrary(t, "docs"), files: map[string]docFile{}, copy: 1}
	c.create("Docs", collection.Snapshot, "docs")
	c.registry = c.tapes()
	c.chainTapes(chainTapes)
	for i := range 13 {
		c.files[fmt.Sprintf("docs/%02d/f", i)] = docFile{fmt.Sprint("first ", i), 100}
	}
	return c
}

func (c *chains) chainTapes(n int) {
	c.t.Helper()
	_, err := c.Update(c.t.Context(), "docs", c.get("docs").Version, collection.Changes{Snapshot: &collection.SnapshotChanges{ChainTapes: &n}})
	c.must(err)
}

// change gives the NAS a new file of 30 GB.
func (c *chains) change() {
	c.changes++
	name := fmt.Sprintf("docs/new %02d/f", c.changes)
	c.files[name] = docFile{name, 30}
}

// freeze scans the files and freezes a snapshot.
func (c *chains) freeze() (id int64) {
	c.t.Helper()
	ctx := c.t.Context()
	scan, err := c.catalog.StartScan(ctx, catalogtest.Now)
	c.must(err)
	batch := catalog.Batch{Scan: scan, Collection: c.number("docs"), Belongs: collection.Owns(c.number("docs"))}
	for _, name := range slices.Sorted(maps.Keys(c.files)) {
		f := c.files[name]
		batch.Found = append(batch.Found, catalog.Found{Path: name, Item: strings.TrimSuffix(name, "/f"), Size: int64(f.size) * gb, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(f.content)})
	}
	for name, f := range c.library.files("docs") {
		if _, there := c.files[name]; !there && f.NAS == catalog.Present {
			batch.Gone = append(batch.Gone, f.ID)
		}
	}
	_, err = c.catalog.RecordScan(ctx, batch)
	c.must(err)
	c.must(c.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		tx := catalog.In(ctx, q)
		if err := tx.ForgetSnapshotOf(c.job); err != nil { // one that was only planned
			return err
		}
		c.job++
		id, err = tx.Freeze("docs", c.job, catalogtest.Now)
		return err
	}))
	return id
}

func (c *chains) work(id int64) collection.Tapes {
	on := lto5
	on.Snapshot = &collection.SnapshotWork{ID: id, Copy: c.copy, Full: c.full, Job: c.job}
	return on
}

// planned describes where a snapshot goes, such as "Vol. 2, tape 2 of 2, 30 GB".
func (c *chains) planned(tapes collection.Tapes) string {
	c.t.Helper()
	p, err := c.Plan(c.t.Context(), "docs", tapes, false)
	c.must(err)
	i := slices.IndexFunc(p.Plan.Volumes, func(v plan.Volume) bool { return v.Used() })
	if i < 0 {
		return string(p.Plan.Reason)
	}
	v, s := p.Plan.Volumes[i], p.Snapshot
	text := fmt.Sprintf("Vol. %d, tape %d of %d, %d GB", v.Number, s.Place, s.May, s.Bytes/gb)
	if v.New {
		text += ", new"
	}
	if s.First {
		text += ", full copy"
	}
	if v.Bytes != s.Bytes || (s.Chain != 0) != (v.New && s.Place > 1) {
		c.t.Errorf("the plan does not agree with itself: %+v, %+v", v, s)
	}
	for _, before := range p.Plan.Volumes[:i] {
		if v.New && !before.Closes {
			c.t.Errorf("Vol. %d begins, and Vol. %d stays open", v.Number, before.Number)
		}
	}
	return text
}

// chainOf returns the numbers of the tapes in the newest chain.
func (c *chains) chainOf() []int64 {
	c.t.Helper()
	all, err := catalog.In(c.t.Context(), c.store.Read()).Chains(c.number("docs"), c.copy)
	c.must(err)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1].Tapes
}

// begins formats the next tape of the copy. It goes on with the chain that begins with first, unless
// that is 0.
func (c *chains) begins(volume int, first int64) (row int64) {
	c.t.Helper()
	ctx := c.t.Context()
	full := tape.Usage{Capacity: plan.Capacity(5), Free: plan.Capacity(5)}
	var uuid string
	c.must(c.registry.Change(ctx, func(tx *registry.Tx) error {
		reserved, err1 := tx.Reserve(c.job, registry.Target{Collection: "docs", Copy: c.copy, Volume: volume})
		uuid = "u" + reserved.ID
		begun, err2 := tx.Begin(c.job, tape.Tape{Cartridge: "C" + reserved.ID, Generation: 5})
		made, err3 := tx.Formatted(c.job, tape.VolumeInfo{UUID: uuid, Barcode: begun.Barcode}, full)
		row = made.Row
		return errors.Join(err1, err2, err3)
	}))
	if first != 0 {
		c.must(c.store.WriteTx(ctx, func(q *gen.Queries) error {
			return q.FormatTape(ctx, gen.FormatTapeParams{ID: row, VolumeUuid: &uuid, FormattedAt: new(catalogtest.Now.Unix()), CapacityBytes: full.Capacity, Chain: &first})
		}))
	}
	return row
}

// puts writes what the plan says for a snapshot, and puts it on its tape.
func (c *chains) puts(id int64) (row int64, put catalog.Snapshot) {
	c.t.Helper()
	ctx := c.t.Context()
	p, err := c.Plan(ctx, "docs", c.work(id), false)
	c.must(err)
	v := p.Plan.Volumes[slices.IndexFunc(p.Plan.Volumes, func(v plan.Volume) bool { return v.Used() })]
	if v.New {
		before := c.chainOf()
		row = c.begins(v.Number, p.Snapshot.Chain)
		if len(before) > 0 {
			last := c.byRow(before[len(before)-1])
			if last.Condition == registry.OK {
				c.must(c.registry.Change(ctx, func(tx *registry.Tx) error { return tx.Fill(last.ID) }))
			}
		}
	} else {
		on := c.chainOf()
		row = on[len(on)-1]
	}
	bytes := c.records(row, func(f catalog.File) bool { return slices.Contains(p.Snapshot.Items, f.Item) })
	if bytes != p.Snapshot.Bytes {
		c.t.Errorf("%d GB are written, and the plan has %d GB", bytes/gb, p.Snapshot.Bytes/gb)
	}
	c.must(c.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		tx := catalog.In(ctx, q)
		if c.copy > 1 {
			_, err := tx.PutSnapshotCopy(id, row, c.job, bytes, p.Snapshot.First)
			return errors.Join(err, tx.SnapshotCopyDone(c.job))
		}
		put, err = tx.PutSnapshotOnTape(id, row, bytes, p.Snapshot.First)
		return errors.Join(err, tx.SnapshotDone(id))
	}))
	last := c.byRow(row)
	c.must(c.registry.Change(ctx, func(tx *registry.Tx) error {
		return tx.Written(last.ID, tape.Usage{Capacity: last.Usage.Capacity, Free: last.Usage.Free - bytes})
	}))
	return row, put
}

// records writes some files to a tape and reads them back.
func (c *chains) records(row int64, which func(catalog.File) bool) (bytes int64) {
	c.t.Helper()
	var written []catalog.Written
	for name, f := range c.library.files("docs") {
		if f.NAS != catalog.Present || !which(f) {
			continue
		}
		c.block++
		w := catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(c.files[name].content)}
		one := catalog.Written{Partition: "b", Block: c.block, Size: f.Size, Content: &w}
		if !c.nameless {
			one.Name = catalog.NameOnTape("", "")
		}
		written, bytes = append(written, one), bytes+f.Size
	}
	entries, err := c.catalog.RecordWritten(c.t.Context(), row, c.job, catalogtest.Now, written)
	c.must(errors.Join(err, c.catalog.Verified(c.t.Context(), entries, catalogtest.Now)))
	return bytes
}

func (c *chains) byRow(row int64) registry.Tape {
	c.t.Helper()
	all, err := c.registry.Tapes(c.t.Context())
	c.must(err)
	return all[slices.IndexFunc(all, func(t registry.Tape) bool { return t.Row == row })]
}

// takes takes a snapshot and wants the plan for it, and that it has all files.
func (c *chains) takes(want string) (row int64) {
	c.t.Helper()
	id := c.freeze()
	if got := c.planned(c.work(id)); got != want {
		c.t.Errorf("snapshot %d goes to %s; want %s", id, got, want)
	}
	row, put := c.puts(id)
	if put.Files != int64(len(c.files)) || put.LeftOut != 0 {
		c.t.Errorf("snapshot %d has %d files and leaves out %d, want all %d", id, put.Files, put.LeftOut, len(c.files))
	}
	return row
}

func (c *chains) needs(snapshot, tape int64) string {
	c.t.Helper()
	needs, err := catalog.In(c.t.Context(), c.store.Read()).SnapshotNeeds(snapshot, tape)
	c.must(err)
	var all []string
	for _, n := range needs {
		all = append(all, fmt.Sprintf("%d: %d files, %d GB", n.Tape, n.Files, n.Bytes/gb))
	}
	return strings.Join(all, "; ")
}

// A tape names its files on earlier tapes, so all of these names must be known. The catalog of a tape that was
// written before the names were noted lacks them, and then a full copy begins a new chain. The old one still
// takes snapshots as long as it has room.
func TestAChainWithoutNamesDoesNotGoOn(t *testing.T) {
	t.Parallel()
	c := newDocs(t, 3)
	c.nameless = true
	c.takes("Vol. 1, tape 1 of 3, 1300 GB, new, full copy")
	c.nameless = false
	for range 3 {
		c.change()
		c.takes("Vol. 1, tape 1 of 3, 30 GB")
	}
	delete(c.files, "docs/00/f")
	c.change()
	c.takes("Vol. 2, tape 1 of 3, 1320 GB, new, full copy")
}

// The case for which there are chains on several tapes: 1,300 GB on LTO-5 with changes of 30 GB. A tape has
// room for a full copy and three of them.
func TestAChainGoesOnOnANewTape(t *testing.T) {
	t.Parallel()
	for tapes, want := range map[int][]string{
		1: {"Vol. 2, tape 1 of 1, 1420 GB, new, full copy"},
		2: {"Vol. 2, tape 2 of 2, 30 GB, new", "Vol. 2, tape 2 of 2, 30 GB"},
		3: {"Vol. 2, tape 2 of 3, 30 GB, new", "Vol. 2, tape 2 of 3, 30 GB"},
	} {
		t.Run(fmt.Sprint(tapes), func(t *testing.T) {
			t.Parallel()
			c := newDocs(t, tapes)
			first := c.takes(fmt.Sprintf("Vol. 1, tape 1 of %d, 1300 GB, new, full copy", tapes))
			for range 3 {
				c.change()
				c.takes(fmt.Sprintf("Vol. 1, tape 1 of %d, 30 GB", tapes))
			}
			c.change()
			if tapes == 1 { // the full copy is larger than what a tape has room for
				if got, want := c.planned(c.work(c.freeze())), "nothing"; got != want {
					t.Errorf("a snapshot that is larger than a tape goes to %s", got)
				}
				delete(c.files, "docs/00/f")
				want = []string{"Vol. 2, tape 1 of 1, 1320 GB, new, full copy"}
			}
			var last int64
			for _, one := range want {
				last = c.takes(one)
				c.change()
			}
			if tapes == 1 {
				return
			}
			if got, want := c.needs(6, last), fmt.Sprintf("%d: 16 files, 1390 GB; %d: 2 files, 60 GB", first, last); got != want {
				t.Errorf("the snapshot needs %s; want %s", got, want)
			}
			// The second tape becomes full as well.
			for name := range c.files {
				if strings.HasPrefix(name, "docs/new") {
					delete(c.files, name)
				}
			}
			c.must(c.registry.Change(t.Context(), func(tx *registry.Tx) error {
				return tx.Written(c.byRow(last).ID, tape.Usage{Capacity: plan.Capacity(5), Free: 20 * gb})
			}))
			c.change()
			c.takes(map[int]string{2: "Vol. 3, tape 1 of 2, 1330 GB, new, full copy", 3: "Vol. 3, tape 3 of 3, 30 GB, new"}[tapes])
		})
	}
}

// onTwo returns a collection whose newest chain has two tapes, with room for more changes on the second.
func onTwo(t *testing.T, chainTapes int) (c *chains, first, second registry.Tape) {
	c = newDocs(t, chainTapes)
	row := c.takes(fmt.Sprintf("Vol. 1, tape 1 of %d, 1300 GB, new, full copy", chainTapes))
	c.uses(row, 1400)
	c.change()
	next := c.takes(fmt.Sprintf("Vol. 2, tape 2 of %d, 30 GB, new", chainTapes))
	c.change()
	return c, c.byRow(row), c.byRow(next)
}

// uses says how full a tape is, in GB.
func (c *chains) uses(row int64, used int64) {
	c.t.Helper()
	c.does(func(tx *registry.Tx) error {
		return tx.Written(c.byRow(row).ID, tape.Usage{Capacity: plan.Capacity(5), Free: plan.Capacity(5) - used*gb})
	})
}

func (c *chains) does(f func(*registry.Tx) error) {
	c.t.Helper()
	c.must(c.registry.Change(c.t.Context(), f))
}

func (c *chains) wantPlan(when, want string) {
	c.t.Helper()
	if got := c.planned(c.work(c.freeze())); got != want {
		c.t.Errorf("%s, the next snapshot goes to %s; want %s", when, got, want)
	}
}

// All files are written again as soon as a tape does not count that has some of them.
func TestAChainEndsWithItsTapes(t *testing.T) {
	t.Parallel()
	c, one, two := onTwo(t, 3)
	first, second := one.ID, two.ID
	const goesOn, ends, next = "Vol. 2, tape 2 of 3, 30 GB", "Vol. 3, tape 1 of 3, 1360 GB, new, full copy", "Vol. 3, tape 3 of 3, 30 GB, new"
	elsewhere := func(tx *registry.Tx) error {
		place, err1 := tx.AddPlace(registry.PlaceChanges{Name: new("Family house")})
		_, err2 := tx.Arrive(first, place.ID)
		return errors.Join(err1, err2)
	}
	for _, tt := range []struct {
		when     string
		do, undo func(*registry.Tx) error
		want     string
	}{
		{"at first", nil, nil, goesOn},
		{"with the first tape at another place", elsewhere, nil, goesOn},
		{"with a lost first tape", func(tx *registry.Tx) error { return tx.Lose(first) }, func(tx *registry.Tx) error { return tx.Find(first) }, ends},
		{"with the first tape found again", nil, nil, goesOn},
		{"with a damaged first tape", func(tx *registry.Tx) error { return tx.Damage(first) }, func(tx *registry.Tx) error { return tx.Repair(first) }, ends},
		{"with a suspect first tape", func(tx *registry.Tx) error { return tx.Suspect(first) }, func(tx *registry.Tx) error { return tx.Checked(first) }, ends},
		{"with a lost second tape", func(tx *registry.Tx) error { return tx.Lose(second) }, func(tx *registry.Tx) error { return tx.Find(second) }, ends},
		{"with a suspect second tape", func(tx *registry.Tx) error { return tx.Suspect(second) }, func(tx *registry.Tx) error { return tx.Checked(second) }, ends},
		{"by choice", func(tx *registry.Tx) error { return tx.Leave(second, true) }, func(tx *registry.Tx) error { return tx.Leave(second, false) }, ends},
		{"with a full second tape", func(tx *registry.Tx) error { return tx.Fill(second) }, nil, next},
		{"with a retired first tape", func(tx *registry.Tx) error { return tx.Retire(first) }, nil, ends},
	} {
		if tt.do != nil {
			c.does(tt.do)
		}
		c.wantPlan(tt.when, tt.want)
		// The number of blank tapes that are missing says the same.
		needed := 0
		if tt.want != goesOn {
			needed = 1
		}
		if got, _, err := c.TapesForWaiting(t.Context(), lto5); err != nil || got != needed {
			t.Errorf("%s, what waits needs %d new tapes, %v; want %d", tt.when, got, err, needed)
		}
		if tt.undo != nil {
			c.does(tt.undo)
		}
	}
}

func TestTheSettingOfAChainChanges(t *testing.T) {
	t.Parallel()
	c, _, second := onTwo(t, 3)
	c.chainTapes(1)
	c.wantPlan("lowered to 1", "Vol. 3, tape 1 of 1, 1360 GB, new, full copy")
	c.chainTapes(2)
	c.wantPlan("lowered to 2", "Vol. 2, tape 2 of 2, 30 GB")
	c.does(func(tx *registry.Tx) error { return tx.Fill(second.ID) })
	c.wantPlan("lowered to 2 and full", "Vol. 3, tape 1 of 2, 1360 GB, new, full copy")
	c.chainTapes(3)
	c.wantPlan("raised again", "Vol. 3, tape 3 of 3, 30 GB, new")

	// The next chain is the only one that goes on, also after it has lost its tape.
	c.chainTapes(1)
	third := c.takes("Vol. 3, tape 1 of 1, 1360 GB, new, full copy")
	c.chainTapes(32)
	c.change()
	c.wantPlan("raised after a new chain has begun", "Vol. 3, tape 1 of 32, 30 GB")
	c.does(func(tx *registry.Tx) error { return tx.Lose(c.byRow(third).ID) })
	c.wantPlan("after the new chain is lost", "Vol. 4, tape 1 of 32, 1390 GB, new, full copy")

	// Another drive writes other tapes, and a chain is never on tapes of two generations.
	c, _, _ = onTwo(t, 3)
	c.does(func(tx *registry.Tx) error { return tx.Fill(second.ID) })
	next := c.work(c.freeze())
	next.New, next.Append = 6, tape.Generation(6).Writes
	if got, want := c.planned(next), "Vol. 3, tape 1 of 3, 1360 GB, new, full copy"; got != want {
		t.Errorf("with a newer drive, the next snapshot goes to %s; want %s", got, want)
	}
	next = c.work(0)
	if got, want := c.planned(next), "Vol. 3, tape 3 of 3, 30 GB, new"; got != want {
		t.Errorf("before the files are frozen, the next snapshot goes to %s; want %s", got, want)
	}
}

// An LTO-7 drive has come, and the LTO-5 one only adds to open tapes. A chain on two tapes goes on on the second one
// as long as that has room, if somebody keeps the chain, and it never gets an LTO-7 tape.
func TestAChainOnTwoTapesAndANewGeneration(t *testing.T) {
	t.Parallel()
	both := func(c *chains) string {
		c.t.Helper()
		next := c.work(c.freeze())
		next.New, next.Append = 7, func(g tape.Generation) bool { return g == 5 || g == 7 }
		return c.planned(next)
	}
	c, _, second := onTwo(t, 3)
	if got, want := both(c), "Vol. 2, tape 2 of 3, 30 GB"; got != want {
		t.Errorf("a chain that somebody keeps goes to %s; want %s", got, want)
	}
	full := "Vol. 3, tape 1 of 3, 1360 GB, new, full copy"
	c.does(func(tx *registry.Tx) error { return tx.Leave(second.ID, true) })
	if got := both(c); got != full {
		t.Errorf("with a new chain, the snapshot goes to %s; want %s", got, full)
	}
	c.does(func(tx *registry.Tx) error { return errors.Join(tx.Leave(second.ID, false), tx.Fill(second.ID)) })
	if got := both(c); got != full {
		t.Errorf("a chain that somebody keeps and whose tape is full goes to %s; want %s", got, full)
	}
}

// A check has not been able to read a file on the first tape, so the next one gets it again.
func TestAChainLacksWhatCannotBeRead(t *testing.T) {
	t.Parallel()
	c, _, second := onTwo(t, 3)
	c.must(c.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).Checked(1, []int64{0}, true) }))
	c.wantPlan("on the last tape", "Vol. 2, tape 2 of 3, 130 GB")
	c.does(func(tx *registry.Tx) error { return tx.Fill(second.ID) })
	last := c.takes("Vol. 3, tape 3 of 3, 130 GB, new")
	if got, want := c.needs(3, last), "1: 12 files, 1200 GB; 2: 1 files, 30 GB; 3: 2 files, 130 GB"; got != want {
		t.Errorf("the snapshot needs %s; want %s", got, want)
	}
}

// Every snapshot stands for itself in this mode, so a new tape never goes on with a chain only to write
// everything again. It does so only for the rest of a snapshot for which the tape before was too small.
func TestFullCopiesOnSeveralTapes(t *testing.T) {
	t.Parallel()
	c := newDocs(t, 3)
	c.full = true
	c.takes("Vol. 1, tape 1 of 3, 1300 GB, new, full copy")
	c.change()
	second := c.takes("Vol. 2, tape 1 of 3, 1330 GB, new, full copy")

	next := c.work(c.freeze())
	next.Snapshot.Not = 2
	if got, want := c.planned(next), "Vol. 3, tape 1 of 3, 1330 GB, new, full copy"; got != want {
		t.Errorf("without anything from the job, the third snapshot goes to %s; want %s", got, want)
	}
	c.records(second, func(f catalog.File) bool { return f.Path == "docs/00/f" })
	if got, want := c.planned(next), "Vol. 3, tape 2 of 3, 1230 GB, new"; got != want {
		t.Errorf("after the job has written a file, the rest goes to %s; want %s", got, want)
	}
}

// Copy 2 follows its own chain, and nothing on a tape of copy 1 counts for it.
func TestChainsOfTheSecondCopy(t *testing.T) {
	t.Parallel()
	c, _, _ := onTwo(t, 2)
	id := c.freeze()
	c.puts(id)
	c.copy = 2
	if got, want := c.planned(c.work(id)), "Vol. 2, tape 1 of 2, 1360 GB, new, full copy"; got != want {
		t.Errorf("the first snapshot of copy 2 goes to %s; want %s", got, want)
	}
	first, _ := c.puts(id)
	c.uses(first, 1420)
	c.copy = 1
	c.change()
	id = c.freeze()
	if got, want := c.planned(c.work(id)), "Vol. 2, tape 2 of 2, 30 GB"; got != want {
		t.Errorf("the next snapshot of copy 1 goes to %s; want %s", got, want)
	}
	c.puts(id)
	c.copy = 2
	if got, want := c.planned(c.work(id)), "Vol. 3, tape 2 of 2, 30 GB, new"; got != want {
		t.Errorf("the next snapshot of copy 2 goes to %s; want %s", got, want)
	}
	second, _ := c.puts(id)
	if got, want := c.needs(id, second), fmt.Sprintf("%d: 15 files, 1360 GB; %d: 1 files, 30 GB", first, second); got != want {
		t.Errorf("on copy 2, the snapshot needs %s; want %s", got, want)
	}
	all, err := c.Snapshots(t.Context(), "docs")
	c.must(err)
	for _, on := range all[0].Tapes {
		if on.Lacks != 0 {
			t.Errorf("the tape %d lacks %d files", on.Tape, on.Lacks)
		}
	}
}
