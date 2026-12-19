package catalog_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// What a job needs to compare a tape with the catalog and to read it back.
func TestRecorded(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for path, text := range map[string]string{"a/x": "xx", "a/y": "yyy", "b/large": "0123456789", "b/empty": ""} {
		f := found(path, text, 0)
		f.Item = path[:1]
		l.record(f)
	}
	tape := l.tapes
	l.archive(tape, "b/empty", "")
	x, y := content(l.at("a/x"), "xx"), content(l.at("a/y"), "yyy")
	pack := l.put(tape, catalog.Written{Size: 4096, Pack: &catalog.WrittenPack{Item: l.at("a/x").Item, Members: []catalog.PackMember{
		{WrittenContent: x, Offset: 512}, {WrittenContent: y, Offset: 1536},
	}}})
	large := content(l.at("b/large"), "0123456789")
	part := l.put(tape, catalog.Written{Size: 4, Content: &large, PartOffset: 6})
	l.write(tape-1, "b/large", "0123456789") // on another tape

	all := ""
	l.must(l.Recorded(t.Context(), tape, func(r catalog.Recorded) error {
		all += fmt.Sprintf("%d:%d:%t:%t ", r.Block, r.Size, r.Pack != 0, r.Verified)
		return nil
	}))
	if want := "1:0:false:true 2:4096:true:false 3:4:false:false "; all != want {
		t.Errorf("the tape has %q, want %q", all, want)
	}

	// One at a time, so that a page ends after each entry.
	var after catalog.Recorded
	var got []catalog.Unverified
	for {
		page, err := l.Unverified(t.Context(), tape, after, 1)
		l.must(err)
		if len(page) == 0 {
			break
		}
		got, after = append(got, page...), page[0].Recorded
	}
	if len(got) != 2 || got[0].ID != pack || got[1].ID != part {
		t.Fatalf("not read back: %+v", got)
	}
	if u := got[1]; u.Path != "b/large" || u.SHA256 != *catalogtest.Hash("0123456789") || u.WholeSize != 10 || u.PartOffset != 6 || u.Item != l.at("b/large").Item {
		t.Errorf("the part is %+v", u)
	}
	if got[0].Item != l.at("a/x").Item {
		t.Errorf("the pack is %+v", got[0])
	}
	members, err := l.PackMembers(t.Context(), got[0].Pack)
	l.must(err)
	if len(members) != 2 || members[1] != (catalog.PackedFile{File: y.File, Path: "a/y", Offset: 1536, Size: 3, SHA256: y.SHA256}) {
		t.Errorf("the pack has %+v", members)
	}

	held := func(path string, tape int64) bool {
		v := l.at(path).Versions
		return v[len(v)-1].HeldBy(tape)
	}
	if !held("a/x", tape) || held("a/x", tape-1) || held("b/large", tape) || !held("b/large", tape-1) {
		t.Error("HeldBy is wrong before the files were read back")
	}
	l.verified(pack)
	if !held("a/y", tape) {
		t.Error("the file that was read back is not held")
	}
	l.setReadable(tape, false)
	if held("a/y", tape) {
		t.Error("a lost tape holds a file")
	}
}

// The methods of a transaction do nothing if it fails.
func TestWrittenInATransaction(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/x", "xx", 0))
	c := content(l.at("a/x"), "xx")
	write := func(end error) error {
		return l.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			ids, err := tx.RecordWritten(l.tapes, 31, catalogtest.Now, []catalog.Written{{Partition: "b", Block: 1, Size: 2, Content: &c}})
			if err != nil {
				return err
			}
			if err := tx.Verified(ids, catalogtest.Now.Add(time.Hour)); err != nil {
				return err
			}
			return end
		})
	}
	if err := write(context.Canceled); err == nil {
		t.Error("the transaction was committed")
	}
	if n := len(l.at("a/x").Versions[0].Locations); n > 0 {
		t.Error("the file counts after a rollback")
	}
	l.must(write(nil))
	if v := l.at("a/x").Versions; len(v[0].Locations) != 1 || !v[0].Locations[0].Readable {
		t.Errorf("the file is %+v", v)
	}
}
