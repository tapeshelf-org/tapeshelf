package catalog_test

import (
	"fmt"
	"maps"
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
