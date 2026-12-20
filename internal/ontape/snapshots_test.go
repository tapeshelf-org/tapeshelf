package ontape

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// snapshot takes a snapshot for which the files were written already.
func (w *written) snapshot(full bool) {
	w.h.Helper()
	w.record()
	w.h.ok(w.h.store.WriteTx(w.h.Context(), func(q *gen.Queries) error {
		tx := catalog.In(w.h.Context(), q)
		id, err := tx.Freeze("games", 1, noon)
		if err != nil {
			return err
		}
		if _, err := tx.PutSnapshotOnTape(id, w.made.Row, 1000, full); err != nil {
			return err
		}
		return tx.SnapshotDone(id)
	}))
}

// Every snapshot comes back from the tape alone, with the commands of its README.
func TestReadmeOfSnapshots(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.kind = "snapshot"
	w := h.newTape()
	odd := "src/a \"quoted\"\nname, with a \\0101 $(touch no).txt"
	var want []map[string]string
	take := func(full bool) {
		w.snapshot(full)
		want = append(want, maps.Clone(h.files))
	}

	h.scan(map[string]string{"big.bin": noise(1, 300_000), "src/a.go": "a 1", "src/b.go": "b 1", "src/same.go": "b 1", odd: "odd 1", "src/empty": empty, "src/gone.go": "gone"})
	w.add("big.bin", "src/empty")
	w.pack("src/a.go", "src/b.go", "src/gone.go")
	w.pack(odd)
	take(true)

	h.scan(map[string]string{"src/a.go": "a 2", odd: "odd 2", "src/gone.go": "", "src/new.go": "new", "src/moved.bin": h.files["big.bin"], "big.bin": ""})
	w.pack("src/a.go", odd, "src/new.go")
	take(false)

	h.scan(nil) // nothing has changed
	take(false)

	// What was there before comes back, and a file gets the content of another one.
	h.scan(map[string]string{"src/a.go": "a 1", "src/gone.go": "gone", "src/b.go": "new"})
	take(false)

	h.scan(map[string]string{"src/empty": "", "src/late.go": "late"})
	w.add("src/moved.bin", "src/late.go") // a full copy writes again what is there
	take(true)
	h.scan(map[string]string{"src/unsaved.go": "in no snapshot"})
	info := w.finish()

	if len(info.Snapshots) != len(want) || !info.Snapshots[0].Full || info.Snapshots[1].Full || info.Snapshots[2].Files != int64(len(want[2])) {
		t.Errorf("tape.json has %+v", info.Snapshots)
	}
	if s := info.Snapshots[1]; s.New != 2 || s.Changed != 2 || s.Deleted != 2 || s.Number != 2 || !s.TakenAt.Equal(noon) {
		t.Errorf("the second one is %+v", s)
	}

	lines := w.lines()
	text, err := w.tape.ReadFile("_tapeshelf/README.txt")
	h.ok(err)
	// The check of the next step is for everything, and says that one file was changed back.
	steps, _, _ := strings.Cut(string(text), "\n5. CHECK")
	t.Logf("%s", text)
	for n, files := range want {
		// The reader puts the number of the snapshot into the first line.
		number := string(rune('1' + n))
		changed := strings.Replace(steps, "\n    N=5\n", "\n    N="+number+"\n", 1)
		if n < 4 && changed == steps {
			t.Fatalf("there is no line with the number\n%s", text)
		}
		h.ok(os.WriteFile(filepath.Join(w.tape.FilesDir(), "_tapeshelf", "README.txt"), []byte(changed), 0o644))
		out := t.TempDir()
		steps := follow(t, w, out)
		if got := readTree(t, filepath.Join(out, "snapshot"+number)); !maps.Equal(got, files) {
			t.Errorf("snapshot %s comes back as\n%q\nwant\n%q", number, got, files)
		}
		if steps["4"] != "" {
			t.Errorf("step 4 finds something wrong with snapshot %s: %s", number, steps["4"])
		}

		// A program does it with the manifest.
		got := map[string]string{}
		for _, l := range lines {
			if l.Snapshots.Has(n + 1) {
				content, err := w.tape.ReadFile(l.Name)
				h.ok(err)
				got[l.Path] = string(content[l.Offset:][:l.Length])
			}
		}
		if !maps.Equal(got, files) {
			t.Errorf("the manifest has for snapshot %s\n%q\nwant\n%q", number, got, files)
		}
	}
}
