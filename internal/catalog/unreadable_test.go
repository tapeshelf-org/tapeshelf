package catalog_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// checked stores what a check has found out about one file on a tape.
func (l *library) checked(id int64, counts bool, unreadable ...int64) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) error { return tx.Checked(id, unreadable, counts) })
}

// unreadable describes what could not be read on a tape, such as "a/x:nas,T2 b/y:lost".
func (l *library) unreadable(tape int64, lost bool, limit int) string {
	l.t.Helper()
	var all []string
	for _, u := range catalogtest.All(l.t, limit, func(p paging.Request) (paging.Page[catalog.Unreadable], error) {
		return l.Unreadable(l.t.Context(), tape, lost, p)
	}) {
		var where []string
		if u.OnNAS {
			where = append(where, "nas")
		}
		for _, o := range u.Others {
			where = append(where, fmt.Sprintf("T%d", o.Tape))
		}
		if u.Lost() != (where == nil) {
			l.t.Errorf("%s is at %v, and Lost says %t", u.Path, where, u.Lost())
		}
		if u.Lost() {
			where = []string{"lost"}
		}
		name := u.Path
		if u.PartSize != u.Size {
			name = fmt.Sprintf("%s(%d+%d)", u.Path, u.PartOffset, u.PartSize)
		}
		all = append(all, name+":"+strings.Join(where, ","))
	}
	return strings.Join(all, " ")
}

func (l *library) wantUnreadable(tape int64, want string) {
	l.t.Helper()
	var lost []string
	for f := range strings.FieldsSeq(want) {
		if strings.HasSuffix(f, ":lost") {
			lost = append(lost, f)
		}
	}
	for _, limit := range []int{1, 2, paging.MaxLimit} {
		if got := l.unreadable(tape, false, limit); got != want {
			l.t.Errorf("tape %d, %d at a time: %q, want %q", tape, limit, got, want)
		}
		if got, want := l.unreadable(tape, true, limit), strings.Join(lost, " "); got != want {
			l.t.Errorf("tape %d, %d at a time, lost: %q, want %q", tape, limit, got, want)
		}
	}

	// The numbers are those of the list.
	var now, list catalog.Elsewhere
	l.change(func(tx catalog.Tx) (err error) { now, err = tx.UnreadableNow(tape); return err })
	for f := range strings.FieldsSeq(want) {
		_, where, _ := strings.Cut(f, ":")
		amount := &list.OnTapes
		switch {
		case strings.HasPrefix(where, "nas"):
			amount = &list.OnNAS
		case where == "lost":
			amount = &list.Nowhere
		}
		amount.Files++
		list.Files.Files++
	}
	if now.Files != list.Files || now.OnNAS != list.OnNAS || now.OnTapes != list.OnTapes || now.Nowhere != list.Nowhere {
		l.t.Errorf("tape %d: the numbers are %+v, want %+v", tape, now, list)
	}
}

func TestUnreadable(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for path, text := range map[string]string{"a/x": "xx", "a/y": "yyy", "a/z": "zzzz", "b/one": "one"} {
		f := found(path, text, 0)
		f.Item = path[:1]
		l.record(f)
	}
	one := l.write(1, "b/one", "one")
	pack := l.put(1, catalog.Written{Size: 4096, Pack: &catalog.WrittenPack{Item: l.at("a/x").Item, Members: []catalog.PackMember{
		{WrittenContent: content(l.at("a/x"), "xx"), Offset: 512}, {WrittenContent: content(l.at("a/y"), "yyy"), Offset: 1536}, {WrittenContent: content(l.at("a/z"), "zzzz"), Offset: 2560},
	}}})
	l.verified(one, pack)
	l.archive(2, "b/one", "one")
	l.archive(3, "a/y", "yyy")
	waits := func(path string) bool { f := l.at(path); return f.TapeStatus(false) == catalog.Waiting }

	if sum, err := l.SumToCheck(t.Context(), 1); err != nil || sum != (catalog.Amount{Files: 4, Bytes: 4099}) {
		t.Errorf("to check are %+v, %v", sum, err)
	}
	files, err := l.ToCheck(t.Context(), 1, catalog.Recorded{}, 10)
	l.must(err)
	if len(files) != 2 || files[0].ID != one || files[0].Path != "b/one" || files[0].SHA256 != *catalogtest.Hash("one") || files[1].ID != pack || files[1].Pack == 0 || files[0].Failed || files[1].Failed {
		t.Errorf("to check are %+v", files)
	}
	if next, err := l.ToCheck(t.Context(), 1, files[0].Recorded, 1); err != nil || len(next) != 1 || next[0].ID != pack {
		t.Errorf("after the first file comes %+v, %v", next, err)
	}

	// One file is enough for its pack not to count, but only that file is in the list.
	l.checked(pack, true, 512)
	l.checked(one, true, 0)
	l.wantUnreadable(1, "b/one:nas,T2 a/x:nas")
	if !waits("a/x") || !waits("a/z") || waits("a/y") || waits("b/one") {
		t.Error("the files in the pack do not wait, or others do")
	}
	if files, err = l.ToCheck(t.Context(), 1, catalog.Recorded{}, 10); err != nil || !files[0].Failed || !files[1].Failed {
		t.Errorf("to check are %+v, %v", files, err)
	}

	// A tape that is lost and found again does not make it count.
	l.setReadable(1, false)
	l.setReadable(1, true)
	if !waits("a/x") {
		t.Error("what cannot be read counts again after the tape was found")
	}
	l.gone(l.at("a/x").ID, l.at("b/one").ID)
	l.wantUnreadable(1, "b/one:T2 a/x:lost")
	l.setReadable(2, false)
	l.wantUnreadable(1, "b/one:lost a/x:lost")

	// The next check finds something else, and then nothing.
	l.checked(pack, true, 1536, 2560)
	l.checked(one, true)
	l.wantUnreadable(1, "a/y:nas,T3 a/z:nas")
	l.checked(pack, true)
	l.wantUnreadable(1, "")
	if waits("a/x") || waits("a/z") {
		t.Error("the pack does not count again")
	}
	l.checkTotals(true)
}

// A tape that does not count gets nothing back from a check that finds it right.
func TestCheckedWithoutCounting(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/x", "xx", 0))
	id := l.write(1, "a/x", "xx")
	l.verified(id)
	l.checked(id, true, 0)
	l.setReadable(1, false)
	l.checked(id, false)
	if l.at("a/x").Versions[0].Locations[0].Readable {
		t.Error("the file counts on a tape that does not")
	}
	l.setReadable(1, true)
	if !l.at("a/x").Versions[0].Locations[0].Readable {
		t.Error("the file does not count on a tape that does")
	}
	l.checked(id, true, 0)
	l.must(l.Forget(t.Context(), []int64{id}))
	l.wantUnreadable(1, "")
}

// Of a part, only the bytes that it has must be somewhere else.
func TestUnreadablePart(t *testing.T) {
	t.Parallel()
	l := newLarge(t)
	ids := l.large("g/huge", "012345", "01@1", "23@1", "45@2")
	l.verified(ids...)
	l.gone(l.at("g/huge").ID)
	l.checked(ids[1], true, 0)
	l.wantUnreadable(1, "g/huge(2+2):lost")

	// Another tape with other borders has it, but one of them alone does not.
	others := l.large("g/huge", "012345", "012@3", "345@4")
	l.verified(others[0])
	l.wantUnreadable(1, "g/huge(2+2):lost")
	l.verified(others[1])
	l.wantUnreadable(1, "g/huge(2+2):T3,T4")
}
