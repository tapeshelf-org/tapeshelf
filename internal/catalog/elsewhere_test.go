package catalog_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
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

	// In the same pack, in another pack, and as a file of its own.
	l.verified(l.put(4, catalog.Written{CopyOf: packed}))
	l.wantElsewhere(1, "3 = 0 NAS + 2 tapes (T4:2) + 1 nowhere (game:1)")
	l.setReadable(4, false)
	l.verified(l.put(3, catalog.Written{Size: 5120, Pack: pack("game/b")}))
	l.archive(2, "game/a", "one")
	l.wantElsewhere(1, "3 = 0 NAS + 2 tapes (T2:1 T3:1) + 1 nowhere (game:1)")

	// The other part of a file is no copy of this one. A larger part is.
	l.verified(l.put(3, catalog.Written{Size: 4, Content: &whole}))
	l.wantElsewhere(1, "3 = 0 NAS + 3 tapes (T2:1 T3:2) + 0 nowhere ()")
	l.wantElsewhere(2, "2 = 0 NAS + 1 tapes (T1:1) + 1 nowhere (game:1)")
}
