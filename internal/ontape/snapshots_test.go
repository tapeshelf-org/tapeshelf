package ontape

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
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
	w.want = append(w.want, maps.Clone(w.h.files))
}

// Every snapshot comes back from the tape alone, with the commands of its README.
func TestReadmeOfSnapshots(t *testing.T) {
	t.Parallel()
	h := newHouseholdOf(t, "snapshot")
	h.chainTapes = 1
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

// onThree is a chain of six snapshots on three tapes. The tapes after the first one get only what the ones before
// them do not have.
func onThree(t *testing.T) (*household, [3]*written) {
	t.Helper()
	h := newHouseholdOf(t, "snapshot")
	h.chainTapes = 4
	odd := "src/a \"quoted\"\nname, with a \\0101 $(touch no).txt"
	var on [3]*written

	h.scan(map[string]string{
		"big.bin": noise(1, 300_000), "plain.txt": "plain 1", "src/a.go": "a 1", "src/b.go": "b 1", "src/same.go": "b 1", odd: "odd 1",
		"src/empty": empty, "src/gone.go": "gone", "src/often.go": "often 1",
	})
	on[0] = h.newTape()
	on[0].add("big.bin", "plain.txt", "src/empty")
	on[0].pack("src/a.go", "src/b.go", "src/gone.go", "src/often.go")
	on[0].pack(odd)
	on[0].snapshot(true)
	h.scan(map[string]string{"plain.txt": "plain 2", odd: "odd 2"})
	on[0].add("plain.txt") // which is in _tapeshelf/versions
	on[0].pack(odd)
	on[0].snapshot(false)
	on[0].unfinished = true
	on[0].finish()

	h.scan(map[string]string{"src/moved.bin": h.files["big.bin"], "big.bin": "", "src/new.go": "new", "src/often.go": "often 2", "src/gone.go": "", "src/also empty": empty})
	on[1] = h.tapeAfter(on[0])
	on[1].pack("src/new.go", "src/often.go")
	on[1].snapshot(false)
	h.scan(map[string]string{"src/a.go": "a 2", "src/two.bin": noise(2, 40_000)})
	on[1].add("src/a.go", "src/two.bin")
	on[1].snapshot(false)
	on[1].finish()

	// What was there before comes back, and a file gets a content that the second tape has under another name.
	h.scan(map[string]string{"src/a.go": "a 1", "src/gone.go": "gone", "src/b.go": "new", "src/often.go": "often 3", "src/three.go": "three", "src/two again.bin": h.files["src/two.bin"]})
	on[2] = h.tapeAfter(on[0])
	on[2].pack("src/often.go", "src/three.go")
	on[2].snapshot(false)
	h.scan(map[string]string{"src/three.go": ""})
	on[2].snapshot(false)
	on[2].finish()
	return h, on
}

func dirsOf(on [3]*written) map[string]string {
	dirs := map[string]string{}
	for _, w := range on {
		dirs[w.made.ID] = w.tape.FilesDir()
	}
	return dirs
}

// Every snapshot of a chain comes back from the tapes that its own tape names, with the commands of the README there.
func TestReadmeOfAChain(t *testing.T) {
	t.Parallel()
	_, on := onThree(t)
	dirs := dirsOf(on)
	for i, w := range on {
		var asks []string
		for _, before := range on[:i] {
			asks = append(asks, before.made.ID)
		}
		for n, want := range w.want {
			var files map[string]string
			var inserted []string
			var said string
			if i == 0 {
				files, inserted, said = ontapetest.Snapshot(t, map[string]string{w.made.ID: dirs[w.made.ID]}, w.made.ID, n+1)
			} else {
				files, inserted, said = ontapetest.Snapshot(t, dirs, w.made.ID, n+1)
			}
			if !maps.Equal(files, want) {
				t.Errorf("snapshot %d of %s comes back as\n%q\nwant\n%q", n+1, w.made.ID, files, want)
			}
			if said != "" {
				t.Errorf("the commands for snapshot %d of %s say %s", n+1, w.made.ID, said)
			}
			if !slices.Equal(inserted, append([]string{w.made.ID}, asks...)) {
				t.Errorf("the README of %s asks for %q", w.made.ID, inserted)
			}
		}
	}

	// The rest of the README is about the tape itself, and is as good as that of any other one.
	out := t.TempDir()
	script := ontapetest.Commands(t, readmeOf(t, on[2]), dirs["T003"], out)
	script = strings.NewReplacer("\nget T001\n", "\n", "\nget T002\n", "\n").Replace(script)
	steps, _ := ontapetest.Run(t, script) // the snapshot is not complete, and step 4 says so
	if got, want := readTree(t, filepath.Join(out, "files")), map[string]string{"src/often.go": "often 3", "src/three.go": "three"}; !maps.Equal(got, want) || steps["5"] != "" {
		t.Errorf("everything on the third tape is %q, and step 5 prints %q", got, steps["5"])
	}

	// With another tape in the drive, nothing is written that would be wrong.
	out = t.TempDir()
	steps, _ = ontapetest.Run(t, strings.Split(ontapetest.Commands(t, readmeOf(t, on[2]), dirs["T003"], out), "\nawk -F'\"' '{ split($1, n")[0])
	if got := steps["4"]; !strings.Contains(got, "is not T001.") || !strings.Contains(got, "is not T002.") {
		t.Errorf("with the wrong tape, step 4 says %q", got)
	}
	if got := readTree(t, filepath.Join(out, "snapshot2")); !maps.Equal(got, map[string]string{"src/often.go": "often 3"}) {
		t.Errorf("with the wrong tape, there is %q", got)
	}
}

// Without a tape in the folder, such as before ltfs has shown it, "get" makes no empty files.
func TestReadmeOfAChainWithoutATape(t *testing.T) {
	t.Parallel()
	_, on := onThree(t)
	mount, out := filepath.Join(t.TempDir(), "mount"), t.TempDir()
	steps, _, _ := strings.Cut(readmeOf(t, on[2]), "\n    awk -F'\"' '{ split($1, n")
	script, _ := ontapetest.SnapshotCommands(t, steps, "T003", mount, out, 0, func(string) string { return "rm " + mount + "\nmkdir " + mount + "\n" })
	// The second time, the folder is there already and not a link.
	script = strings.Replace(script, "rm "+mount+"\nmkdir "+mount+"\nget T002", "get T002", 1)
	printed, complaints := ontapetest.Run(t, "ln -s '"+dirsOf(on)["T003"]+"' "+mount+"\n"+script)
	if want := strings.Repeat("There is no tape in "+mount+".\n", 2); printed["4"] != want || complaints != "" {
		t.Errorf("step 4 says %q and %q, want %q", printed["4"], complaints, want)
	}
	if got := readTree(t, filepath.Join(out, "snapshot2")); !maps.Equal(got, map[string]string{"src/often.go": "often 3"}) {
		t.Errorf("without the other tapes, there is %q", got)
	}
}

func readmeOf(t *testing.T, w *written) string {
	t.Helper()
	text, err := w.tape.ReadFile("_tapeshelf/README.txt")
	w.h.ok(err)
	return string(text)
}

// What a tape says in words about its chain.
func TestReadmeNamesTheOtherTapes(t *testing.T) {
	t.Parallel()
	_, on := onThree(t)
	for i, want := range [][]string{
		{"The first one is a full copy.", "This tape was full while one more snapshot was being written.", "Keep both."},
		{"This is tape 2 of a chain", "T001, barcode T00001L5, volume 1", "needs T001 too", "need files from this one"},
		{"This is tape 3 of a chain", "T002, barcode T00002L5, volume 2", "needs T001 and T002 too", "If one of these tapes is lost"},
	} {
		text := readmeOf(t, on[i])
		said := strings.Join(strings.Fields(text), " ")
		for _, part := range want {
			if !strings.Contains(said, part) {
				t.Errorf("the README of %s does not say %q", on[i].made.ID, part)
			}
		}
		for _, other := range []string{"<no value>", "\n\n\n\n"} {
			if strings.Contains(text, other) {
				t.Errorf("the README of %s says %q", on[i].made.ID, other)
			}
		}
		if t.Failed() {
			t.Logf("%s", text)
		}
	}
}

// tape.json and the manifest say the same for programs, and as the catalog has it.
func TestATapeNamesItsChain(t *testing.T) {
	t.Parallel()
	h, on := onThree(t)
	var chain []ChainTape
	for i, w := range on {
		chain = append(chain, ChainTape{Tape: w.made.ID, Barcode: w.made.Barcode, Volume: i + 1, VolumeUUID: w.made.UUID})
		f, err := Open(t.Context(), w.volume)
		h.ok(err)
		h.ok(f.Check(t.Context()))
		if want := (&Chain{Tape: i + 1, Tapes: chain, MayTake: 4, Unfinished: i == 0}); !reflect.DeepEqual(f.Chain, want) {
			t.Errorf("%s says %+v about its chain, want %+v", w.made.ID, f.Chain, want)
		}
		snapshots, err := h.catalog.SnapshotsOnTape(t.Context(), w.made.Row)
		h.ok(err)
		for n, s := range f.Snapshots {
			needs, err := catalog.In(t.Context(), h.store.Read()).SnapshotNeeds(snapshots[n].ID, w.made.Row)
			h.ok(err)
			var tapes []string
			for _, need := range needs[:len(needs)-1] {
				tapes = append(tapes, on[slices.IndexFunc(on[:], func(o *written) bool { return o.made.Row == need.Tape })].made.ID)
			}
			if here := needs[len(needs)-1].Files; !slices.Equal(s.Needs, tapes) || s.FilesHere != here || s.Files != int64(len(w.want[n])) {
				t.Errorf("snapshot %d of %s needs %q and has %d of %d files there, want %q and %d of %d", n+1, w.made.ID, s.Needs, s.FilesHere, s.Files, tapes, here, len(w.want[n]))
			}
			if full := i == 0 && n == 0; s.Full != full {
				t.Errorf("snapshot %d of %s is a full copy: %t", n+1, w.made.ID, s.Full)
			}
		}

		got := make([]map[string]string, len(w.want))
		put := func(from *written, l Line) error {
			content, err := from.tape.ReadFile(l.Name)
			h.ok(err)
			for n := range got {
				if l.Snapshots.Has(n + 1) {
					if got[n] == nil {
						got[n] = map[string]string{}
					}
					if _, twice := got[n][l.Path]; twice {
						t.Errorf("%s has two lines for %q in snapshot %d", w.made.ID, l.Path, n+1)
					}
					got[n][l.Path] = string(content[l.Offset:][:l.Length])
				}
			}
			return nil
		}
		var lines int64
		h.ok(f.Manifest(t.Context(), func(l Line) error {
			lines++
			if l.Kind == Earlier || l.Tape != "" {
				t.Errorf("the manifest gives %+v as something on %s", l, w.made.ID)
			}
			return put(w, l)
		}))
		at := 0
		h.ok(f.Earlier(t.Context(), func(l Line) error {
			lines++
			from := slices.IndexFunc(on[:i], func(o *written) bool { return o.made.ID == l.Tape })
			if from < at || l.Kind != Earlier || len(l.Snapshots) == 0 {
				t.Fatalf("%s says after %d: %+v", w.made.ID, at, l)
			}
			at = from
			return put(on[from], l)
		}))
		if lines != f.ManifestLines {
			t.Errorf("%s has %d lines, and says %d", w.made.ID, lines, f.ManifestLines)
		}
		if !reflect.DeepEqual(got, w.want) {
			t.Errorf("the snapshots of %s are\n%q\nwant\n%q", w.made.ID, got, w.want)
		}

		// Whoever takes over the list of a tape gets only what is there.
		h.ok(f.Described(t.Context(), 1000, func(all []catalog.Described, _ []int) error {
			for _, d := range all {
				if d.Duplicate {
					continue
				}
				if there, err := w.volume.Stat(d.Name); err != nil || there.Position.Block != d.Block {
					t.Errorf("%q is not on %s at block %d: %v", d.Name, w.made.ID, d.Block, err)
				}
			}
			return nil
		}))
		dir := t.TempDir()
		h.ok(f.Keep(t.Context(), dir, 1<<20))
		kept, err := Kept(t.Context(), dir)
		h.ok(err)
		h.ok(kept.Earlier(t.Context(), func(l Line) error { t.Errorf("%+v was kept", l); return nil }))
	}
}

// The copy of the catalog on the last tape has the chain of every tape and what every snapshot needs.
func TestTheCatalogOnATapeHasTheChain(t *testing.T) {
	t.Parallel()
	h, on := onThree(t)
	folder, err := Open(t.Context(), on[2].volume)
	h.ok(err)
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, store.FileName))
	h.ok(err)
	h.ok(errors.Join(folder.Catalog(t.Context(), out, 1<<30), out.Close()))
	copied := catalog.In(t.Context(), storetest.Open(t, dir).Read())
	here := catalog.In(t.Context(), h.store.Read())
	for i, w := range on {
		chain, err := copied.ChainUpTo(w.made.Row)
		if h.ok(err); len(chain) != i+1 || chain[i].UUID != w.made.UUID {
			t.Errorf("the chain of %s is %+v", w.made.ID, chain)
		}
		snapshots, err := copied.SnapshotsOnTape(w.made.Row)
		if h.ok(err); len(snapshots) != 2 {
			t.Errorf("%s has the snapshots %+v", w.made.ID, snapshots)
		}
		for _, s := range snapshots {
			got, err := copied.SnapshotNeeds(s.ID, w.made.Row)
			h.ok(err)
			want, err := here.SnapshotNeeds(s.ID, w.made.Row)
			if h.ok(err); len(got) != i+1 || !slices.Equal(got, want) {
				t.Errorf("snapshot %d needs %+v, want %+v", s.ID, got, want)
			}
		}
	}
}

// A tape that names one that is not in its chain is damaged, and nobody reads files of it from anywhere.
func TestAChainOfOthers(t *testing.T) {
	t.Parallel()
	_, on := onThree(t)
	folder, err := Open(t.Context(), on[1].volume)
	on[1].h.ok(err)
	var earlier Line
	on[1].h.ok(folder.Earlier(t.Context(), func(l Line) error { earlier = l; return nil }))
	for name, tt := range map[string]struct {
		change func(*Line)
		right  bool
	}{
		"right":             {func(*Line) {}, true},
		"another tape":      {func(l *Line) { l.Tape = "T003" }, false},
		"the tape itself":   {func(l *Line) { l.Tape = "T002" }, false},
		"no tape":           {func(l *Line) { l.Tape = "" }, false},
		"a tape for a file": {func(l *Line) { l.Kind = Whole }, false},
		"a part":            {func(l *Line) { l.Length-- }, true}, // no writer does it yet
	} {
		l := earlier
		tt.change(&l)
		f := &Folder{Info: folder.Info}
		f.ManifestLines = 1
		err := f.lines(t.Context(), strings.NewReader(string(l.appendTo(appendHeader(nil)))), func(Line) error { return nil })
		if tt.right != (err == nil) || err != nil && !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*Info){
		"no tapes":       func(i *Info) { i.Chain.Tapes = nil },
		"another place":  func(i *Info) { i.Chain.Tape = 1 },
		"another tape":   func(i *Info) { i.Tape = "T009" },
		"another volume": func(i *Info) { i.VolumeUUID = "another" },
		"a need":         func(i *Info) { i.Snapshots[0].Needs = []string{"T009"} },
		"no chain":       func(i *Info) { i.Chain = nil },
	} {
		info := folder.Info
		info.Chain = new(*folder.Chain)
		info.Snapshots = slices.Clone(folder.Snapshots)
		if err := info.checkChain(); err != nil {
			t.Fatal(err)
		}
		if change(&info); info.checkChain() == nil {
			t.Errorf("%s is right", name)
		}
	}
}
