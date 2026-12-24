package catalog_test

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

func TestChains(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	cat := catalog.New(st)
	var ids []int64
	for _, c := range []catalog.Collection{{Slug: "docs", Kind: "snapshot"}, {Slug: "code", Kind: "snapshot"}, {Slug: "games", Kind: "archive"}} {
		c.Name, c.LabelName, c.CreatedAt = c.Slug, c.Slug, catalogtest.Now
		id, err := cat.AddCollection(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	docs, code, games := ids[0], ids[1], ids[2]
	want := func(when string, collection int64, copy int, want string) {
		t.Helper()
		chains, err := catalog.In(t.Context(), st.Read()).Chains(collection, copy)
		if got := fmt.Sprint(chains); err != nil || got != want {
			t.Errorf("%s, the chains of copy %d are %s, %v; want %s", when, copy, got, err, want)
		}
	}
	want("without a tape", docs, 1, "[]")

	// The tapes get the numbers from 1 on, in this order.
	first := catalogtest.ChainTape(t, st, docs, 1, 0)
	catalogtest.ChainTape(t, st, code, 1, 0)
	second := catalogtest.ChainTape(t, st, docs, 2, 0)
	catalogtest.ChainTape(t, st, docs, 1, first)
	catalogtest.ChainTape(t, st, docs, 2, second)
	catalogtest.ChainTape(t, st, docs, 1, first)
	next := catalogtest.ChainTape(t, st, docs, 1, 0)
	catalogtest.ChainTape(t, st, docs, 1, next)
	catalogtest.Tape(t, st, games)
	want("with all tapes", docs, 1, "[{[1 4 6]} {[7 8]}]")
	want("with all tapes", docs, 2, "[{[3 5]}]")
	want("with all tapes", docs, 3, "[]")
	want("with all tapes", code, 1, "[{[2]}]")
	want("with all tapes", games, 1, "[]") // no snapshots, no chains
}

// needs describes the tapes that a snapshot on a tape needs, such as "1: 3 files, 3021 bytes".
func (c *chain) needs(snapshot, tape int64) (text string) {
	c.t.Helper()
	c.read(func(tx catalog.Tx) error {
		needs, err := tx.SnapshotNeeds(snapshot, tape)
		var parts []string
		for _, n := range needs {
			parts = append(parts, fmt.Sprintf("%d: %d files, %d bytes", n.Tape, n.Files, n.Bytes))
		}
		if text = strings.Join(parts, "; "); err != nil {
			text = err.Error()
		}
		return nil
	})
	return text
}

func (c *chain) wantNeeds(when string, snapshot, tape int64, files ...then) {
	c.t.Helper()
	bytes := int64(0)
	for _, f := range files {
		bytes += f.size()
	}
	if got, want := c.needs(snapshot, tape), fmt.Sprintf("%d: %d files, %d bytes", tape, len(files), bytes); got != want {
		c.t.Errorf("%s, the snapshot %d on the tape %d needs %q, want %q", when, snapshot, tape, got, want)
	}
}

// wantNoNeeds is for a snapshot that is not on a tape. Nobody may take that for one that needs nothing.
func (c *chain) wantNoNeeds(when string, snapshot, tape int64) {
	c.t.Helper()
	if got := c.needs(snapshot, tape); !strings.Contains(got, "nothing says which tapes") {
		c.t.Errorf("%s, the snapshot %d on the tape %d needs %q, want an error", when, snapshot, tape, got)
	}
}

func TestSnapshotNeeds(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	a, b, long, gone := then{content: "a"}, then{content: "bb"}, then{content: "a long one"}, then{content: "never on a tape", leftOut: true}

	// The numbers are those of the whole snapshot, not of what was written for it.
	c.take(map[string]then{"a": a, "b": b, "c": gone}, true)
	c.take(map[string]then{"a": a, "b": long, "d": b, "e": b}, false)
	c.take(map[string]then{}, false)
	one, two, three := c.taken[0].ID, c.taken[1].ID, c.taken[2].ID
	c.wantNeeds("on the first tape", one, c.tape, a, b)
	c.wantNeeds("on the first tape", two, c.tape, a, long, b, b)
	c.wantNeeds("without a file", three, c.tape)

	// A snapshot in the making.
	id := c.freeze(map[string]then{"a": a})
	c.wantNoNeeds("before it is on its tape", id, c.tape)
	c.put(id, false)
	c.wantNeeds("on its tape", id, c.tape, a)
	c.write(func(tx catalog.Tx) error { return tx.TakeSnapshotOffTape(id) })
	c.wantNoNeeds("off its tape again", id, c.tape)
	c.put(id, false)
	c.write(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(1) })
	c.wantNoNeeds("after its job was cancelled", id, c.tape)
	c.wantNeeds("after the next one was cancelled", two, c.tape, a, long, b, b)

	// Copy 2 is another chain, whose tape does not have everything. The file d has the content of b.
	other := catalogtest.ChainTape(t, c.st, c.collection, 2, 0)
	c.now = maps.Clone(c.taken[1].files)
	ids := c.ids()
	record := func(block int64, name string, f then) {
		t.Helper()
		entries, err := c.cat.RecordWritten(t.Context(), other, 2, catalogtest.Now, []catalog.Written{{Partition: "b", Block: block, Size: f.size(),
			Content: &catalog.WrittenContent{File: ids[name].ID, Size: f.size(), ModTime: f.time(name), SHA256: *catalogtest.Hash(f.content)}}})
		if err == nil {
			err = c.cat.Verified(t.Context(), entries, catalogtest.Now)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	copied := func(snapshot, job, lacks int64) {
		t.Helper()
		c.write(func(tx catalog.Tx) error {
			got, err := tx.PutSnapshotCopy(snapshot, other, job, 1, false)
			if got != lacks {
				t.Errorf("the copy of %d lacks %d files, want %d", snapshot, got, lacks)
			}
			return err
		})
	}
	record(1, "a", a)
	copied(two, 2, 3)
	c.wantNeeds("on copy 2", two, other, a)
	c.write(func(tx catalog.Tx) error { return tx.SnapshotCopyDone(2) })
	record(2, "d", b)
	copied(three, 3, 0) // what was written for it is what the older one lacked
	c.wantNeeds("on copy 2, with more files", two, other, a, b, b)
	c.wantNeeds("on copy 2", three, other)
	c.write(func(tx catalog.Tx) error { return tx.ForgetSnapshotCopyOf(3) })
	c.wantNoNeeds("after the job for copy 2 was cancelled", three, other)
	c.wantNeeds("after the job for copy 2 was cancelled", two, other, a, b, b)
	c.wantNeeds("after the job for copy 2 was cancelled", three, c.tape)
	c.wantNeeds("with copy 2", two, c.tape, a, long, b, b)

	// A tape of a longer chain comes before the one that has the snapshot, whatever was noted first.
	last := catalogtest.ChainTape(t, c.st, c.collection, 1, c.tape)
	note := func(needs, files int64) {
		t.Helper()
		if err := c.st.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.SetSnapshotNeed(t.Context(), gen.SetSnapshotNeedParams{SnapshotID: one, TapeID: last, Needs: needs, Files: files, Bytes: 10 * files})
		}); err != nil {
			t.Fatal(err)
		}
	}
	note(c.tape, 5)
	c.wantNoNeeds("without a word about its own tape", one, last)
	note(last, 0)
	if got, want := c.needs(one, last), fmt.Sprintf("%d: 5 files, 50 bytes; %d: 0 files, 0 bytes", c.tape, last); got != want {
		t.Errorf("a snapshot on two tapes needs %q, want %q", got, want)
	}
}

// A chain on three tapes, with files that are changed, moved, deleted and come back. Every snapshot has
// exactly what was there, and all of it is on the tapes that it needs, none of which was written later.
func TestAChainOnThreeTapes(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	r := rand.New(rand.NewPCG(3, 3))
	tapes := []int64{c.tape}
	files, trash := map[string]then{}, map[string]then{}
	for i := range 40 {
		files[fmt.Sprintf("%c/%d", 'a'+i%5, i)] = then{content: fmt.Sprint("first ", i)}
	}
	on := map[int]int{}      // the snapshot to its tape in tapes
	at := map[string]int64{} // a content to the only tape that has it
	for n := range 12 {
		if n > 0 && n%4 == 0 {
			c.tape = catalogtest.ChainTape(t, c.st, c.collection, 1, tapes[0])
			tapes = append(tapes, c.tape)
		}
		names := slices.Sorted(maps.Keys(files))
		r.Shuffle(len(names), func(i, k int) { names[i], names[k] = names[k], names[i] })
		if n > 0 {
			files[names[0]] = then{content: fmt.Sprint("changed ", n)}
			files["m/"+strings.ReplaceAll(names[1], "/", " ")] = files[names[1]]
			trash[names[2]] = files[names[2]]
			files[fmt.Sprint("n/", n)] = then{content: fmt.Sprint("new ", n)}
			delete(files, names[1])
			delete(files, names[2])
			if back := slices.Sorted(maps.Keys(trash)); n%3 == 0 {
				files[back[0]] = trash[back[0]]
			}
		}
		for _, f := range files {
			if at[f.content] == 0 {
				at[f.content] = c.tape
			}
		}
		c.take(files, n == 0)
		on[n] = len(tapes) - 1
	}
	needed := map[int]bool{}
	for n, s := range c.taken {
		if s.LeftOut != 0 || s.Files != int64(len(s.files)) {
			t.Errorf("snapshot %d has %d files and leaves out %d, want all %d", n, s.Files, s.LeftOut, len(s.files))
		}
		// By hand: each file is on the only tape that has its content.
		want := map[int64]catalog.Amount{tapes[on[n]]: {}}
		for name, f := range c.ids() {
			had, there := s.files[name]
			var in []catalog.File
			c.read(func(tx catalog.Tx) (err error) { in, _, err = tx.AsOf(s.ID, []catalog.File{f}); return err })
			if !there && len(in) == 0 {
				continue
			}
			if !there || len(in) != 1 || *in[0].SHA256 != *catalogtest.Hash(had.content) {
				t.Fatalf("snapshot %d has %v of %s, want %q", n, in, name, had.content)
			}
			a := want[at[had.content]]
			a.Add(catalog.Amount{Files: 1, Bytes: had.size()})
			want[at[had.content]] = a
		}
		var parts []string
		for i, tape := range tapes {
			if a, there := want[tape]; there {
				parts = append(parts, fmt.Sprintf("%d: %d files, %d bytes", tape, a.Files, a.Bytes))
				needed[i] = needed[i] || i < on[n]
			}
		}
		if got, want := c.needs(s.ID, tapes[on[n]]), strings.Join(parts, "; "); got != want {
			t.Errorf("snapshot %d needs %q, want %q", n, got, want)
		}
	}
	if !needed[0] || !needed[1] {
		t.Errorf("only the tapes %v are needed by later ones", needed)
	}
	c.wantLosses(tapes, at)
}

// wantLosses compares what the snapshots lack without each tape, and after a check could not read some files,
// with a count of each file by hand. at has the only tape with each content. Half of the files are on
// another tape, too, which is not in the chain.
func (c *chain) wantLosses(tapes []int64, at map[string]int64) {
	c.t.Helper()
	ctx := c.t.Context()
	other, elsewhere, known := catalogtest.ChainTape(c.t, c.st, c.collection, 1, 0), map[string]bool{}, c.ids()
	for _, s := range c.taken {
		for name, f := range s.files {
			if _, done := elsewhere[f.content]; !done {
				elsewhere[f.content] = len(elsewhere)%2 == 0
				if elsewhere[f.content] {
					ids, err := c.cat.RecordWritten(ctx, other, 9, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(len(elsewhere)), Size: f.size(),
						Content: &catalog.WrittenContent{File: known[name].ID, Size: f.size(), ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(f.content)}}})
					if err == nil {
						err = c.cat.Verified(ctx, ids, catalogtest.Now)
					}
					if err != nil {
						c.t.Fatal(err)
					}
				}
			}
		}
	}
	var snapshots []int64
	for _, s := range c.taken {
		snapshots = append(snapshots, s.ID)
	}
	for _, tape := range tapes {
		c.read(func(tx catalog.Tx) error {
			each, all, err := tx.LacksWithout(c.collection, tape, snapshots)
			if err != nil {
				return err
			}
			runs := map[string]bool{} // a file with a content, and the snapshot in which it came
			var sum catalog.ChainLacks
			for i, s := range c.taken {
				var want catalog.ChainLacks
				for name, f := range s.files {
					if at[f.content] != tape {
						continue
					}
					n := catalog.Amount{Files: 1, Bytes: f.size()}
					first := i
					for first > 0 && c.taken[first-1].files[name] == f {
						first--
					}
					run := fmt.Sprint(name, " ", f.content, " ", first)
					want.Files.Add(n)
					if elsewhere[f.content] {
						want.Elsewhere.Add(n)
					}
					if !runs[run] {
						runs[run] = true
						sum.Files.Add(n)
						if elsewhere[f.content] {
							sum.Elsewhere.Add(n)
						}
					}
				}
				if each[i] != want {
					c.t.Errorf("without the tape %d, snapshot %d lacks %+v, want %+v", tape, i, each[i], want)
				}
			}
			if all != sum || sum.Files.Files == 0 || sum.Elsewhere.Files == 0 {
				c.t.Errorf("without the tape %d, the snapshots lack %+v together, want %+v", tape, all, sum)
			}
			return nil
		})
	}

	// A check finds every third file of the second tape, and the last snapshots need it.
	on, err := c.cat.ToCheck(ctx, tapes[1], catalog.Recorded{}, 1000)
	if err != nil {
		c.t.Fatal(err)
	}
	bad := map[catalog.SHA256]bool{}
	store := func(unreadable ...int64) {
		c.write(func(tx catalog.Tx) error {
			for i := 0; i < len(on); i += 3 {
				bad[on[i].SHA256] = len(unreadable) > 0
				if err := tx.Checked(on[i].ID, unreadable, true); err != nil {
					return err
				}
			}
			return tx.CountUnreadable(tapes[1])
		})
	}
	check := func(when string) {
		c.t.Helper()
		found := 0
		c.read(func(tx catalog.Tx) error {
			all, err := tx.AllNeeds()
			for i, s := range c.taken {
				for _, n := range all[catalog.SnapshotOn{Snapshot: s.ID, Tape: tapes[i/4]}] {
					want := int64(0)
					for _, f := range s.files {
						if n.Tape == tapes[1] && i/4 > 1 && bad[*catalogtest.Hash(f.content)] {
							want++
							found++
						}
					}
					if n.Unreadable != want {
						c.t.Errorf("%s, %d files of snapshot %d cannot be read on the tape %d, want %d", when, n.Unreadable, i, n.Tape, want)
					}
				}
			}
			return err
		})
		if (found > 0) != slices.Contains(slices.Collect(maps.Values(bad)), true) {
			c.t.Errorf("%s, the test has %d files that cannot be read", when, found)
		}
	}
	store(0)
	check("after a check")
	// A tape that does not count keeps what is known about it.
	c.write(func(tx catalog.Tx) error {
		return errors.Join(tx.SetReadable(tapes[1], false), tx.CountUnreadable(tapes[1]))
	})
	check("without the tape")
	c.write(func(tx catalog.Tx) error { return tx.SetReadable(tapes[1], true) })
	store()
	check("after a check without an error")

	// A newer tape has got every other one of these files again, so nobody needs the bad ones.
	store(0)
	for i := 0; i < len(on); i += 6 {
		again := on[i]
		ids, err := c.cat.RecordWritten(ctx, tapes[2], 9, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(1000 + i), Size: again.WholeSize,
			Content: &catalog.WrittenContent{File: again.File, Size: again.WholeSize, ModTime: catalogtest.Now, SHA256: again.SHA256}}})
		if err == nil {
			err = c.cat.Verified(ctx, ids, catalogtest.Now)
		}
		if err != nil {
			c.t.Fatal(err)
		}
		delete(bad, again.SHA256)
	}
	c.write(func(tx catalog.Tx) error { return tx.CountUnreadable(tapes[1]) })
	check("after it was written again")
}

func TestWhatAChainLacks(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	files := map[string]then{"a": {content: "a"}, "b": {content: "bb"}, "c": {content: "ccc"}}
	c.take(files, true)
	first := c.tape
	files["d"], files["e"] = then{content: "dddd"}, then{content: "eeeee"}
	id := c.freeze(files)
	ids := c.ids()
	entries, err := c.cat.RecordWritten(t.Context(), first, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: 99, Size: files["d"].size(),
		Content: &catalog.WrittenContent{File: ids["d"].ID, Size: files["d"].size(), ModTime: files["d"].time("d"), SHA256: *catalogtest.Hash("dddd")}}})
	if err != nil {
		t.Fatal(err)
	}
	lacks := func(when string, want int64, items func(catalog.Tx) ([]catalog.SnapshotItem, error)) {
		t.Helper()
		c.read(func(tx catalog.Tx) error {
			all, err := items(tx)
			var got catalog.Amount
			for _, i := range all {
				got.Add(i.Amount)
			}
			if got.Files != want {
				t.Errorf("%s, %d files have to be written, want %d", when, got.Files, want)
			}
			return err
		})
	}
	on := func(tape, job int64) func(catalog.Tx) ([]catalog.SnapshotItem, error) {
		return func(tx catalog.Tx) ([]catalog.SnapshotItem, error) { return tx.SnapshotItems(id, tape, job) }
	}
	after := func(tx catalog.Tx) ([]catalog.SnapshotItem, error) { return tx.SnapshotItemsAfter(id, first, 0) }
	lacks("to the same tape", 1, on(first, 0))
	lacks("to a new chain", 5, on(0, 0))
	// Nobody reads back what is on a tape that the chain has left.
	lacks("to the next tape", 2, after)
	second := catalogtest.ChainTape(t, c.st, c.collection, 1, first)
	lacks("to the next tape, when it is there", 2, on(second, 0))
	lacks("for a full copy there", 5, on(second, 77))
	if err := c.cat.Verified(t.Context(), entries, catalogtest.Now); err != nil {
		t.Fatal(err)
	}
	lacks("to the next tape, after the file was read back", 1, on(second, 0))
	c.write(func(tx catalog.Tx) error { return tx.Checked(entries[0], []int64{0}, true) })
	lacks("to the next tape, after a check could not read the file", 2, on(second, 0))

	c.write(func(tx catalog.Tx) error {
		if _, err := tx.PutSnapshotOnTape(id, first, 1, false); err == nil || !strings.Contains(err.Error(), "has gone on") {
			t.Errorf("a snapshot on a tape that the chain has left: %v", err)
		}
		if _, err := tx.PutSnapshotCopy(id, first, 5, 1, false); err == nil || !strings.Contains(err.Error(), "has gone on") {
			t.Errorf("a copy on a tape that the chain has left: %v", err)
		}
		return nil
	})
	differs := func(when string, snapshot int64, want bool) {
		t.Helper()
		c.read(func(tx catalog.Tx) error {
			got, err := tx.SnapshotDiffers(snapshot)
			if got != want {
				t.Errorf("%s: a snapshot differs from the one before: %v", when, got)
			}
			return err
		})
	}
	differs("with new files", id, true)
	c.tape = second
	c.put(id, false)
	c.write(func(tx catalog.Tx) error { return tx.SnapshotDone(id) })
	c.write(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(1) })
	differs("with the same files", c.freeze(files), false)
	c.write(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(1) })
	delete(files, "a")
	differs("without a file", c.freeze(files), true)
}

// A scan finds another content at two paths before the tape of the snapshot is written. It gets the content of
// "a" from the duplicate "b", so the tape has to say that "a" had it too. No tape gets that of "c".
func TestVersionThatOnlyADuplicateHas(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	was, other := then{content: "as it was"}, then{content: "something else"}
	id := c.freeze(map[string]then{"a": was, "b": was, "c": {content: "alone"}})
	known, batch := c.ids(), catalog.Batch{Collection: c.collection}
	var err error
	if batch.Scan, err = c.cat.StartScan(t.Context(), catalogtest.Now); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "c"} {
		batch.Found = append(batch.Found, catalog.Found{Path: name, Item: name, Size: other.size(), ModTime: other.time(name)})
	}
	if _, err := c.cat.RecordScan(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	c.now = map[string]then{"b": was}
	paths := func() (list []string) {
		t.Helper()
		if err := c.cat.TapePaths(t.Context(), c.tape, func(p catalog.TapePath) error {
			list = append(list, fmt.Sprintf("%s version %d of %d in %s", p.File.Path, p.N, len(p.File.Versions), p.Snapshots))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		slices.Sort(list)
		return list
	}
	changed := func(when string, want ...string) {
		t.Helper()
		files, err := c.cat.ChangedInSnapshot(t.Context(), id, c.tape, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range files {
			got = append(got, f.Path)
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("%s, the tape lacks %q because of a change, want %q", when, got, want)
		}
	}
	changed("before the tape has anything", "a", "c")
	s := c.put(id, true)
	want := []string{"a version 1 of 2 in 1", "b version 1 of 1 in 1"}
	if got := paths(); s.Files != 2 || s.LeftOut != 1 || !slices.Equal(got, want) {
		t.Errorf("the snapshot is %+v, and the tape has %q, want %q", s, got, want)
	}
	if a := c.ids()["a"]; a.N != 2 || a.Size != other.size() || known["a"].N != 1 {
		t.Errorf("the file is %+v now", a.Version)
	}

	// The same once more changes nothing, as after a power cut.
	c.write(func(tx catalog.Tx) error {
		if err := tx.TakeSnapshotOffTape(id); err != nil {
			return err
		}
		_, err := tx.PutSnapshotOnTape(id, c.tape, 1, true)
		return err
	})
	if got := paths(); !slices.Equal(got, want) {
		t.Errorf("after the second time, the tape has %q, want %q", got, want)
	}
}
