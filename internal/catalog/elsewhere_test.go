package catalog_test

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
)

// elsewhere describes where the files of a tape are, such as "5 = 2 NAS + 1 tapes (T2:1) + 2
// nowhere (a:2)", and checks the list of those that are nowhere else.
func (l *library) elsewhere(tape int64) string {
	l.t.Helper()
	var text string
	l.read(func(tx catalog.Tx) error {
		e, err := tx.Elsewhere(tape)
		if err != nil {
			return err
		}
		var tapes, folders []string
		for _, o := range e.Tapes {
			tapes = append(tapes, fmt.Sprintf("T%d:%d", o.Tape, o.Files))
		}
		for _, f := range e.Folders {
			folders = append(folders, fmt.Sprintf("%s:%d", f.Path, f.Files))
		}
		text = fmt.Sprintf("%d = %d NAS + %d tapes (%s) + %d nowhere (%s)", e.Files.Files, e.OnNAS.Files, e.OnTapes.Files,
			strings.Join(tapes, " "), e.Nowhere.Files, strings.Join(folders, " "))

		onTapes, err := tx.FilesOnTapes()
		if err != nil {
			return err
		}
		if sum := e.OnNAS.Bytes + e.OnTapes.Bytes + e.Nowhere.Bytes; onTapes[tape] != e.Files.Files || sum != e.Files.Bytes {
			l.t.Errorf("%d files and %d bytes, but the tape has %d files, and the parts have %d bytes", e.Files.Files, e.Files.Bytes, onTapes[tape], sum)
		}
		if n, err := tx.NowhereBut(tape, nil); n != e.Nowhere.Files || err != nil {
			l.t.Errorf("NowhereBut without other tapes says %d, not %d: %v", n, e.Nowhere.Files, err)
		}
		list, err := tx.NowhereElse(tape)
		var listed catalog.Amount
		in := map[string]int64{}
		for i, f := range list {
			listed.Add(catalog.Amount{Files: 1, Bytes: f.Size})
			in[f.Path[:max(strings.LastIndexByte(f.Path, '/'), 0)]]++
			if i > 0 && list[i-1].Path > f.Path {
				l.t.Errorf("%s is after %s", f.Path, list[i-1].Path)
			}
		}
		if listed != e.Nowhere || len(in) != len(e.Folders) {
			l.t.Errorf("the list has %+v in %v, but the sum is %+v", listed, in, e.Nowhere)
		}
		for _, f := range e.Folders {
			if in[f.Path] != f.Files {
				l.t.Errorf("the list has %d files in %q, not %d", in[f.Path], f.Path, f.Files)
			}
		}
		return err
	})
	return text
}

func (l *library) wantElsewhere(tape int64, want string) {
	l.t.Helper()
	if got := l.elsewhere(tape); got != want {
		l.t.Errorf("of tape %d: %s\nwant %s", tape, got, want)
	}
}

func TestElsewhere(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/kept", "kept", 0), found("a/gone", "gone!", 0), found("b/copied", "copied", 0), found("b/changed", "before", 0), found("b/moved", "moved", 0))
	for path, text := range map[string]string{"a/kept": "kept", "a/gone": "gone!", "b/copied": "copied", "b/changed": "before", "b/moved": "moved"} {
		l.archive(1, path, text)
	}
	l.wantElsewhere(1, "5 = 5 NAS + 0 tapes () + 0 nowhere ()")
	l.wantElsewhere(2, "0 = 0 NAS + 0 tapes () + 0 nowhere ()")

	// A file that has other content now is not what the tape has. One with another path is.
	l.gone(l.at("a/gone").ID, l.at("b/copied").ID, l.at("b/moved").ID)
	l.record(found("b/changed", "after", 5), found("c/moved", "moved", 0))
	l.wantElsewhere(1, "5 = 2 NAS + 0 tapes () + 3 nowhere (b:2 a:1)")

	// Another tape has a file only when it was read back, and only as long as the tape counts.
	l.archive(3, "b/copied", "copied")
	unverified := l.write(2, "b/copied", "copied")
	l.wantElsewhere(1, "5 = 2 NAS + 1 tapes (T3:1) + 2 nowhere (a:1 b:1)")
	l.verified(unverified)
	l.wantElsewhere(1, "5 = 2 NAS + 1 tapes (T2:1) + 2 nowhere (a:1 b:1)")
	l.setReadable(2, false)
	l.setReadable(3, false)
	l.wantElsewhere(1, "5 = 2 NAS + 0 tapes () + 3 nowhere (b:2 a:1)")

	// It does not matter whether the tape itself counts.
	l.setReadable(3, true)
	l.setReadable(1, false)
	l.wantElsewhere(1, "5 = 2 NAS + 1 tapes (T3:1) + 2 nowhere (a:1 b:1)")
	l.wantElsewhere(3, "1 = 0 NAS + 0 tapes () + 1 nowhere (b:1)")
}

// A restore selects what only a tape has by the version that is there. What has moved is under its new path.
func TestVersionsNowhereElse(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/gone", "gone!", 0), found("b/changed", "before", 0), found("b/moved", "moved", 0), found("b/kept", "kept", 0))
	for path, text := range map[string]string{"a/gone": "gone!", "b/changed": "before", "b/moved": "moved", "b/kept": "kept"} {
		l.archive(1, path, text)
	}
	to := found("c/moved", "moved", 0)
	to.MovedFrom = l.at("b/moved").ID
	l.record(found("b/changed", "after", 5), to)
	gone, changed, moved := l.at("a/gone").ID, l.at("b/changed").ID, l.at("c/moved").ID
	l.gone(gone, moved)
	var got []catalog.FileVersion
	l.read(func(tx catalog.Tx) (err error) {
		got, err = tx.VersionsNowhereElse(1)
		return err
	})
	slices.SortFunc(got, func(a, b catalog.FileVersion) int { return cmp.Compare(a.File, b.File) })
	want := []catalog.FileVersion{{File: gone, Version: 1}, {File: changed, Version: 1}, {File: moved, Version: 1}}
	slices.SortFunc(want, func(a, b catalog.FileVersion) int { return cmp.Compare(a.File, b.File) })
	if !slices.Equal(got, want) {
		t.Errorf("only the tape has %+v, want %+v", got, want)
	}
}

// Small files are in packs, and a file that is larger than a tape is in parts.
func TestElsewhereOfPacksAndParts(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	texts := map[string]string{"game/a": "one", "game/b": "two", "game/big": "three"}
	for path, text := range texts {
		f := unread(found(path, text, 0))
		f.Item = "game"
		l.record(f)
	}
	pack := func(paths ...string) *catalog.WrittenPack {
		p := catalog.WrittenPack{Item: l.at("game/big").Item}
		for i, path := range paths {
			p.Members = append(p.Members, catalog.PackMember{WrittenContent: content(l.at(path), texts[path]), Offset: int64(512 + 1024*i)})
		}
		return &p
	}
	packed := l.put(1, catalog.Written{Size: 10240, Pack: pack("game/a", "game/b")})
	whole := content(l.at("game/big"), "three")
	l.verified(packed, l.put(1, catalog.Written{Size: 3, Content: &whole}), l.put(2, catalog.Written{Size: 2, PartOffset: 3, Content: &whole}))
	l.gone(l.at("game/a").ID, l.at("game/b").ID, l.at("game/big").ID)
	l.wantElsewhere(1, "3 = 0 NAS + 0 tapes () + 3 nowhere (game:3)")
	l.wantOnly("no other tape has any of them", 1, catalog.Doubts{}, "3 files, 0 unsure")

	// In the same pack, in another pack, and as a file of its own.
	l.verified(l.put(4, catalog.Written{CopyOf: packed}))
	l.wantElsewhere(1, "3 = 0 NAS + 2 tapes (T4:2) + 1 nowhere (game:1)")
	l.wantOnly("another tape has the pack", 1, catalog.Doubts{}, "1 files, 0 unsure")
	l.state(4, "ok", new(catalogtest.Now.Unix()))
	l.wantOnly("and is suspect", 1, catalog.Doubts{}, "3 files, 2 unsure")
	l.state(4, "ok", nil)
	l.setReadable(4, false)
	l.verified(l.put(3, catalog.Written{Size: 5120, Pack: pack("game/b")}))
	l.archive(2, "game/a", "one")
	l.wantElsewhere(1, "3 = 0 NAS + 2 tapes (T2:1 T3:1) + 1 nowhere (game:1)")
	l.wantOnly("other tapes have the small files", 1, catalog.Doubts{}, "1 files, 0 unsure")

	// The other part of a file is no copy of this one. A larger part is.
	l.verified(l.put(3, catalog.Written{Size: 4, Content: &whole}))
	l.wantElsewhere(1, "3 = 0 NAS + 3 tapes (T2:1 T3:2) + 0 nowhere ()")
	l.wantElsewhere(2, "2 = 0 NAS + 1 tapes (T1:1) + 1 nowhere (game:1)")
	l.wantOnly("another tape has more of the large file", 1, catalog.Doubts{}, "0 files, 0 unsure")
	l.wantOnly("another tape has less of it", 2, catalog.Doubts{}, "1 files, 0 unsure")
	l.state(3, "ok", new(catalogtest.Now.Unix()))
	l.wantOnly("the one with more of it is suspect", 1, catalog.Doubts{}, "2 files, 2 unsure")
}

// readUpTo stores how far a check has come that began some hours after the files were written.
func (l *library) readUpTo(tape, file int64, hours int) {
	l.t.Helper()
	files, err := l.ToCheck(l.t.Context(), tape, catalog.Recorded{}, 100)
	l.must(err)
	for _, f := range files {
		if f.ID == file {
			l.change(func(tx catalog.Tx) error { return tx.ReadUpTo(tape, f.Recorded, after(hours)) })
			return
		}
	}
	l.t.Fatalf("%d is not on tape %d", file, tape)
}

func after(hours int) time.Time { return catalogtest.Now.Add(time.Duration(hours) * time.Hour) }

// wantReading compares what a tape still has, such as "2 read from 33% at 5h, 1 wrong, 1 not
// read: 1 NAS + 1 tapes (T2:1) + 0 only here + 0 nowhere", or "" if nobody knows.
func (l *library) wantReading(tape int64, want string) {
	l.t.Helper()
	l.read(func(tx catalog.Tx) error {
		e, err := tx.Elsewhere(tape)
		if err != nil {
			return err
		}
		got := ""
		if r := e.Reading; r != nil {
			var tapes []string
			var onTapes, all, missing, sources catalog.Amount
			for _, o := range r.Tapes {
				tapes = append(tapes, fmt.Sprintf("T%d:%d", o.Tape, o.Files))
				onTapes.Add(o.Amount)
			}
			got = fmt.Sprintf("%d read until %d%% at %vh, %d wrong, %d not read: %d NAS + %d tapes (%s) + %d only here + %d nowhere", r.Readable.Files, r.Percent,
				r.At.Sub(catalogtest.Now).Hours(), r.Unreadable.Files, r.NotRead.Files, r.OnNAS.Files, r.OnTapes.Files, strings.Join(tapes, " "), r.OnlyHere.Files, r.Nowhere.Files)
			for _, n := range []catalog.Amount{r.Unreadable, r.NotRead} {
				missing.Add(n)
			}
			for _, n := range []catalog.Amount{r.OnNAS, r.OnTapes, r.OnlyHere, r.Nowhere} {
				sources.Add(n)
			}
			all = missing
			all.Add(r.Readable)
			if all != e.Files || missing != sources || onTapes != r.OnTapes {
				l.t.Errorf("%+v does not add up to %+v", *r, e.Files)
			}
		}
		if got != want {
			l.t.Errorf("tape %d: %s\nwant %s", tape, got, want)
		}
		// The list of all readings says the same without the files.
		all, err := tx.Readings()
		if began, ok := all[tape]; err != nil || ok != (e.Reading != nil) {
			l.t.Errorf("the readings are %v, %v", all, err)
		} else if r := e.Reading; ok && (!began.At.Equal(r.At) || began.Unreadable != (r.Percent < 100)) {
			l.t.Errorf("the reading of tape %d is %+v, but it began at %v and has read until %d%%", tape, began, r.At, r.Percent)
		}
		return nil
	})
}

func TestReading(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	texts := map[string]string{"a/nas": "nas!", "a/copy": "copy", "a/only": "only", "p/nas": "1111", "p/copy": "2222", "p/only": "3333", "b/late": "late"}
	for path, text := range texts {
		f := found(path, text, 0)
		f.Item = path[:1]
		l.record(f)
	}
	nas, copied, only := l.write(1, "a/nas", "nas!"), l.write(1, "a/copy", "copy"), l.write(1, "a/only", "only")
	var members []catalog.PackMember
	for i, path := range []string{"p/nas", "p/copy", "p/only"} {
		members = append(members, catalog.PackMember{WrittenContent: content(l.at(path), texts[path]), Offset: int64(1 + 3*i)})
	}
	pack := l.put(1, catalog.Written{Size: 10, Pack: &catalog.WrittenPack{Item: l.at("p/nas").Item, Members: members}})
	l.verified(nas, copied, only, pack)
	l.archive(2, "a/copy", "copy")
	l.archive(3, "p/copy", "2222")
	l.gone(l.at("a/copy").ID, l.at("a/only").ID, l.at("p/copy").ID, l.at("p/only").ID)

	// Nobody has read it, also if something in the list says otherwise.
	l.checked(only, true, 0)
	l.wantReading(1, "")

	// What is behind the place was not read, whatever an older check has said about it.
	l.readUpTo(1, copied, 2)
	l.wantReading(1, "2 read until 100% at 2h, 0 wrong, 4 not read: 1 NAS + 1 tapes (T3:1) + 2 only here + 0 nowhere")
	l.readUpTo(1, only, 2)
	l.wantReading(1, "2 read until 36% at 2h, 1 wrong, 3 not read: 1 NAS + 1 tapes (T3:1) + 1 only here + 1 nowhere")

	// A bad place in a pack does not take the files around it.
	l.checked(pack, true, 4)
	l.checked(only, true)
	l.readUpTo(1, pack, 2)
	l.wantReading(1, "5 read until 72% at 2h, 1 wrong, 0 not read: 0 NAS + 1 tapes (T3:1) + 0 only here + 0 nowhere")
	l.checked(pack, true, 1, 4, 7)
	l.checked(nas, true, 0)
	l.checked(copied, true, 0)
	l.wantReading(1, "1 read until 0% at 2h, 5 wrong, 0 not read: 2 NAS + 2 tapes (T2:1 T3:1) + 0 only here + 1 nowhere")

	// The next check was cancelled. It is newer for what it has read, and the other one still
	// counts for the rest, so the plan has the older time.
	l.checked(nas, true)
	l.readUpTo(1, nas, 9)
	l.wantReading(1, "2 read until 18% at 2h, 4 wrong, 0 not read: 1 NAS + 2 tapes (T2:1 T3:1) + 0 only here + 1 nowhere")
	l.checked(copied, true)
	l.checked(pack, true)
	l.readUpTo(1, pack, 9)
	l.wantReading(1, "6 read until 100% at 9h, 0 wrong, 0 not read: 0 NAS + 0 tapes () + 0 only here + 0 nowhere")

	// Files that came later were not read, and those that were never read back neither.
	l.write(1, "b/late", "late")
	l.wantReading(1, "6 read until 100% at 9h, 0 wrong, 1 not read: 1 NAS + 0 tapes () + 0 only here + 0 nowhere")
	again := l.put(1, catalog.Written{Size: 10, Pack: &catalog.WrittenPack{Item: l.at("b/late").Item, Members: []catalog.PackMember{{WrittenContent: content(l.at("b/late"), "late"), Offset: 1}}}})
	l.readUpTo(1, again, 12)
	l.wantReading(1, "6 read until 100% at 12h, 0 wrong, 2 not read: 2 NAS + 0 tapes () + 0 only here + 0 nowhere")

	l.change(func(tx catalog.Tx) error { return tx.ForgetReading(1) })
	l.wantReading(1, "")
	l.wantReading(2, "")
}

// A part of a file that is larger than a tape is a file with its own size.
func TestReadingOfParts(t *testing.T) {
	t.Parallel()
	l := newLarge(t)
	ids := l.large("g/huge", "012345", "01@1", "23@1", "45@2")
	l.verified(ids...)
	l.gone(l.at("g/huge").ID)
	l.checked(ids[1], true, 0)
	l.readUpTo(1, ids[1], 2)
	l.wantReading(1, "1 read until 50% at 2h, 1 wrong, 0 not read: 0 NAS + 0 tapes () + 0 only here + 1 nowhere")
}
