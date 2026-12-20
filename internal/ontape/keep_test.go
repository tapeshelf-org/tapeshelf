package ontape

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestKeep(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/same": "1", "A/two": noise(1, 5000), "B/big": noise(2, 9000), "B/empty": empty})
	w := h.newTape()
	w.pack("A/one", "A/two")
	w.add("B/empty")
	w.part("B/big", 0, 4000)
	info := w.finish()
	want := w.lines()

	keep := func(limit int64) (*Folder, []Line, error) {
		dir := t.TempDir()
		f, err := Open(t.Context(), w.volume)
		h.ok(err)
		keepErr := f.Keep(t.Context(), dir, limit)
		if keepErr != nil && !errors.Is(keepErr, ErrDamaged) {
			return nil, nil, keepErr
		}
		kept, err := Kept(t.Context(), dir)
		h.ok(err)
		var lines []Line
		h.ok(kept.Manifest(t.Context(), func(l Line) error { lines = append(lines, l); return nil }))
		h.ok(kept.Check(t.Context()))
		if files, err := os.ReadDir(filepath.Join(dir, folder)); err != nil || len(files) != 2 {
			t.Errorf("the folder has %v, %v", files, err)
		}
		return kept, lines, keepErr
	}
	kept, got, err := keep(1 << 20)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the list is\n%+v\nwant\n%+v\n%v", got, want, err)
	}
	if kept.VolumeUUID != info.VolumeUUID || kept.Tape != info.Tape || kept.ManifestLines != int64(len(want)) || !kept.WrittenAt.Equal(info.WrittenAt) {
		t.Errorf("the description is %+v, want %+v", kept.Info, info)
	}
	if _, _, err := keep(100); !errors.Is(err, ErrTooLarge) {
		t.Errorf("with little room: %v", err)
	}

	// What was read before the damage is a list that is whole.
	h.ok(w.tape.MakeUnreadable(folder+manifestFile, 0))
	if _, got, err := keep(1 << 20); !errors.Is(err, ErrDamaged) || len(got) != 0 {
		t.Errorf("of a list that cannot be read, there are %d lines, %v", len(got), err)
	}
}
