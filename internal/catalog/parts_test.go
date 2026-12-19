package catalog_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
)

// large puts pieces of a file on tapes, such as "01@1 23@1 45@2", without reading them back.
func (l *library) large(path, text string, pieces ...string) (ids []int64) {
	l.t.Helper()
	c := content(l.at(path), text)
	at := int64(0)
	for _, piece := range pieces {
		part := piece[:len(piece)-2]
		ids = append(ids, l.put(int64(piece[len(piece)-1]-'0'), catalog.Written{
			Size: int64(len(part)), PartOffset: at, PartSHA256: catalogtest.Hash(part), HashState: []byte("until " + part), Content: &c,
		}))
		at += int64(len(part))
	}
	return ids
}

// begun says how far the tapes have an item. What is not read back counts on one of them.
func (l *library) begun(path string, tape int64) catalog.Part {
	l.t.Helper()
	part, err := l.Begun(l.t.Context(), l.at(path).Item, tape)
	l.must(err)
	return part
}

func newLarge(t *testing.T) *library {
	l := newLibrary(t)
	f := found("g/huge", "012345", 0)
	f.Item = f.Path
	l.record(f)
	return l
}

// A part is in pieces, and each of them has its own hash. The file counts when the pieces are
// all there.
func TestPieces(t *testing.T) {
	t.Parallel()
	l := newLarge(t)
	if got := l.begun("g/huge", 1); got.Bytes != 0 {
		t.Errorf("nothing is written, but the tapes have %+v", got)
	}
	ids := l.large("g/huge", "012345", "01@1", "23@1")
	if here, there := l.begun("g/huge", 1), l.begun("g/huge", 2); here.Bytes != 4 || !here.Unread || here.Tape != 1 || string(here.HashState) != "until 23" || there.Bytes != 0 {
		t.Errorf("before it was read back, the tape has %+v, and another one sees %+v", here, there)
	}
	l.verified(ids...)
	if got := l.begun("g/huge", 2); got.Bytes != 4 || got.Unread {
		t.Errorf("the other tape goes on at %+v", got)
	}

	last := l.put(2, catalog.Written{Size: 2, PartOffset: 4, PartSHA256: catalogtest.Hash("45"), Content: new(content(l.at("g/huge"), "012345"))})
	unread, err := l.Unverified(t.Context(), 2, catalog.Recorded{}, 10)
	l.must(err)
	if len(unread) != 1 || !unread[0].Part() || unread[0].PartSHA256 == nil || *unread[0].PartSHA256 != *catalogtest.Hash("45") {
		t.Errorf("to read back: %+v", unread)
	}
	f := l.at("g/huge")
	if !f.HeldBy(2) || f.HeldBy(1) || f.HeldBy(3) || f.TapeStatus(false) != catalog.Waiting {
		t.Errorf("with the last piece on tape 2, the file is %+v", f)
	}
	l.verified(last)
	if f := l.at("g/huge"); f.TapeStatus(false) != catalog.OnTape || !f.HeldBy(1) {
		t.Errorf("the file is %s", f.TapeStatus(false))
	}

	// Two pieces on a tape are one file there.
	want := []catalog.FolderOnTape{{Tape: 1, Amount: catalog.Amount{Files: 1, Bytes: 4}}, {Tape: 2, Amount: catalog.Amount{Files: 1, Bytes: 2}}}
	l.read(func(tx catalog.Tx) error {
		tapes, err := tx.ItemTapes([]int64{f.Item})
		if got := tapes[f.Item]; !slices.Equal(got, want) {
			t.Errorf("the item is on %+v", got)
		}
		return err
	})
	onTapes := func() []catalog.FolderOnTape {
		folders, err := l.store.Read().ListTapesIn(t.Context(), []int64{l.root()})
		l.must(err)
		var got []catalog.FolderOnTape
		for _, f := range folders {
			got = append(got, catalog.FolderOnTape{Tape: f.TapeID, Amount: catalog.Amount{Files: f.Files, Bytes: f.Bytes}})
		}
		return got
	}
	if got := onTapes(); !slices.Equal(got, want) {
		t.Errorf("the folder is on %+v", got)
	}
	l.must(l.Forget(t.Context(), ids[:1]))
	want[0].Bytes = 2
	if got := onTapes(); !slices.Equal(got, want) {
		t.Errorf("after a piece was forgotten, the folder is on %+v", got)
	}
	l.must(l.Forget(t.Context(), ids[1:]))
	if got := onTapes(); !slices.Equal(got, want[1:]) {
		t.Errorf("after both were, the folder is on %+v", got)
	}
}

// A gap ends what counts, and so does a tape that does not count any more.
func TestBegunEndsAtAGap(t *testing.T) {
	t.Parallel()
	l := newLarge(t)
	ids := l.large("g/huge", "012345", "01@1", "23@2", "45@2")
	l.verified(ids[0], ids[2])
	if got := l.begun("g/huge", 3); got.Bytes != 2 || got.Tape != 1 {
		t.Errorf("without the second piece: %+v", got)
	}
	l.verified(ids[1])
	l.setReadable(1, false)
	if got := l.begun("g/huge", 3); got.Bytes != 0 {
		t.Errorf("the beginning is on a lost tape: %+v", got)
	}
	// Another content of the same file begins again.
	l.setReadable(1, true)
	f := found("g/huge", "543210", 1)
	f.Item = f.Path
	l.record(f)
	if got := l.begun("g/huge", 3); got.Bytes != 0 {
		t.Errorf("the file has changed: %+v", got)
	}
}

// If the pieces are not what the catalog says, neither they nor the hash count.
func TestDoubt(t *testing.T) {
	t.Parallel()
	l := newLarge(t)
	l.verified(l.large("g/huge", "012345", "01@1", "23@1")...)
	id := l.at("g/huge").ID
	l.change(func(tx catalog.Tx) error { return tx.Doubt(id) })
	f := l.at("g/huge")
	if f.SHA256 != nil || f.N != 2 || f.TapeStatus(false) != catalog.Waiting || l.begun("g/huge", 1).Bytes != 0 {
		t.Errorf("the file is %+v", f)
	}
	l.change(func(tx catalog.Tx) error { return tx.Doubt(id) }) // without a hash, there is none
	l.checkTotals(true)

	// Somebody reads it, and it is what it was after all.
	read := content(f, "012345")
	l.change(func(tx catalog.Tx) error { return tx.Read(read) })
	if f := l.at("g/huge"); f.SHA256 == nil || *f.SHA256 != read.SHA256 || f.TapeStatus(false) != catalog.Waiting || l.begun("g/huge", 1).Bytes != 0 {
		t.Errorf("after it was read, the file is %+v", f)
	}
	l.checkTotals(true)
	l.change(func(tx catalog.Tx) error {
		return errors.Join(tx.Doubt(id+100), tx.Read(catalog.WrittenContent{File: id + 100}))
	})
}

// What a job reads is the same as what a scan reads.
func TestRead(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("g/huge", "012345", 0)))
	read := content(l.at("g/huge"), "012345")
	l.change(func(tx catalog.Tx) error { return tx.Read(read) })
	if f := l.at("g/huge"); f.SHA256 == nil || !bytes.Equal(f.SHA256[:], read.SHA256[:]) || f.N != 1 {
		t.Errorf("the file is %+v", f)
	}
	if c := l.record(unread(found("g/huge", "012345", 0))); c != (catalog.Changes{Unchanged: 1}) {
		t.Errorf("the next scan finds %+v", c)
	}
	l.checkTotals(true)
}
