package ontape

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// movedTo writes a tape from which files move, and returns another one that has them, and the manifest
// of the first one on a disk.
func movedTo(t *testing.T) (h *household, w *written, old Manifests, manifest string) {
	h = newHousehold(t)
	h.scan(map[string]string{"A/one": "1", "A/two": "2"})
	from := h.newTape()
	from.add("A/one")
	from.finish()
	content, err := from.tape.ReadFile(folder + manifestFile)
	h.ok(err)
	f, err := Open(t.Context(), from.volume)
	h.ok(err)
	old = Manifests{"T001": filepath.Join(t.TempDir(), "new", "T001.csv.zst")}
	h.ok(f.KeepManifest(t.Context(), old["T001"]))
	w = h.newTape()
	w.add("A/one")
	return h, w, old, string(content)
}

func (w *written) describeMoved(v tape.Volume, old Manifests) (Info, error) {
	made := w.made
	made.FirstVolume = 1
	return w.h.writer.WriteMoved(w.h.Context(), v, made, Collection{ID: "games", Name: "Games", Kind: w.h.kind}, old)
}

// The manifests of the old tapes are on the new one byte for byte, and they stay there when the tape
// is described again.
func TestHistory(t *testing.T) {
	t.Parallel()
	h, w, old, manifest := movedTo(t)
	w.record()
	info, err := w.describeMoved(w.volume, old)
	h.ok(err)
	if info.Incomplete || info.FirstVolume != 1 {
		t.Errorf("tape.json has %+v", info)
	}
	has := func(when string, lines int) {
		t.Helper()
		w.remount()
		f, err := Open(t.Context(), w.volume)
		h.ok(err)
		if err := f.Check(t.Context()); err != nil || !slices.Contains(namesOf(f.Files), "history/T001.csv.zst") {
			t.Errorf("%s: the folder lists %q, %v", when, namesOf(f.Files), err)
		}
		if got, err := w.tape.ReadFile(folder + "history/T001.csv.zst"); err != nil || string(got) != manifest {
			t.Errorf("%s: the old manifest has %d bytes and not %d, %v", when, len(got), len(manifest), err)
		}
		if got := w.lines(); len(got) != lines {
			t.Errorf("%s: the manifest has %d lines, want %d", when, len(got), lines)
		}
	}
	has("after the move", 1)
	w.add("A/two")
	w.finish()
	has("after more files", 2)
}

// Wherever a write was interrupted, the description is whole, and the next one puts everything in order.
func TestAnInterruptedWriteOfHistory(t *testing.T) {
	t.Parallel()
	h, w, old, manifest := movedTo(t)
	w.finish()
	changes := 0
	whole := func(when string) {
		t.Helper()
		f, err := Open(t.Context(), w.volume)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if err := f.Check(t.Context()); err != nil {
			t.Errorf("%s: %v", when, err)
		}
	}
	_, err := w.describeMoved(&watched{Volume: w.volume, left: -1, after: func(what string) { changes++; whole(what) }}, old)
	h.ok(err)
	if changes < 11 {
		t.Fatalf("there were only %d changes", changes)
	}
	for stop := range changes {
		h.ok(w.volume.Remove(folder + "history/T001.csv.zst"))
		_, err := w.describe(t.Context(), w.volume) // without the old manifest
		if err == nil {
			_, err = w.describeMoved(&watched{Volume: w.volume, left: stop}, old)
		}
		if err != nil && !errors.Is(err, errStopped) {
			t.Fatal(err)
		}
		whole(fmt.Sprint("stopped after ", stop))
		_, err = w.describeMoved(w.volume, old)
		h.ok(err)
		whole(fmt.Sprint("stopped after ", stop, " and done again"))
		if got, err := w.tape.ReadFile(folder + "history/T001.csv.zst"); err != nil || string(got) != manifest {
			t.Errorf("stopped after %d: the old manifest is wrong, %v", stop, err)
		}
		for _, name := range w.folderFiles() {
			if strings.HasSuffix(name, unfinished) {
				t.Errorf("stopped after %d: %s is left", stop, name)
			}
		}
	}
}

// A tape that is described before everything has moved to it says so.
func TestAnIncompleteTapeSaysSo(t *testing.T) {
	t.Parallel()
	h, w, _, _ := movedTo(t)
	w.made.Condition = "standby"
	if info := w.finish(); !info.Incomplete {
		t.Errorf("tape.json has %+v", info)
	}
	f, err := Open(t.Context(), w.volume)
	h.ok(err)
	if !f.Incomplete {
		t.Errorf("the tape says %+v", f.Info)
	}
}
