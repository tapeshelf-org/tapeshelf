package archiving

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// docs creates a collection of snapshots of the folder docs.
func (r *rig) docs(set collection.SnapshotChanges, also ...string) string {
	r.t.Helper()
	folders := []collection.NewFolder{{Path: r.path("docs"), IncludeSubfolders: true}}
	for _, name := range also {
		folders = append(folders, collection.NewFolder{Path: r.path(name), IncludeSubfolders: true})
	}
	kind, name := collection.Snapshot, "docs"
	c, err := r.collections.Create(r.t.Context(), collection.Changes{Name: &name, Kind: &kind, Snapshot: &set}, folders)
	r.must(err)
	return c.ID
}

func (r *rig) queueSnapshot() int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), SnapshotSpec("docs"))
	r.must(err)
	return j.ID
}

// onNAS is what the folder docs has now.
func (r *rig) onNAS() map[string]string {
	r.t.Helper()
	files := map[string]string{}
	r.must(fs.WalkDir(os.DirFS(r.nas), "docs", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(r.path(name))
		files[name] = string(content)
		return err
	}))
	return files
}

// takes takes a snapshot, and returns what it must have.
func (r *rig) takes() map[string]string {
	r.t.Helper()
	want := r.onNAS()
	r.finish(r.queueSnapshot())
	return want
}

// insertFor gives the job that asks for a blank tape a certain one.
func (r *rig) insertFor(id int64, tp *fake.Tape) {
	r.t.Helper()
	r.insert(tp)
	r.follow(id, func(j *job.Job) bool { return !asksForBlank(j) })
}

// snapshots returns those of the catalog, the oldest first, and compares what it says about the
// tapes that each one needs with where its files are.
func (r *rig) snapshots() []catalog.Snapshot {
	r.t.Helper()
	all, err := r.collections.Snapshots(context.Background(), "docs")
	r.must(err)
	r.must(r.store.ReadTx(context.Background(), func(q *gen.Queries) error {
		tx := catalog.In(context.Background(), q)
		known, err := tx.Collections()
		if err != nil {
			return err
		}
		docs := slices.IndexFunc(known, func(c catalog.Collection) bool { return c.Slug == "docs" })
		whole, err := tx.InFolder(known[docs].ID, "")
		if err != nil {
			return err
		}
		for _, s := range all {
			parts, _, err := tx.SumAsOf(s.ID, whole)
			if err != nil {
				return err
			}
			for _, on := range s.Tapes {
				chain, err := tx.ChainOf(on.Tape)
				if err != nil {
					return err
				}
				chain.Tapes = chain.Tapes[:slices.Index(chain.Tapes, on.Tape)+1]
				var want []catalog.SnapshotNeed
				for _, tape := range chain.Tapes {
					want = append(want, catalog.SnapshotNeed{Tape: tape})
				}
				for _, p := range parts {
					// The newest tape that has a file is the one that the snapshot needs.
					for i, tape := range slices.Backward(chain.Tapes) {
						if slices.Contains(p.Counts, tape) || slices.Contains(p.Others, tape) {
							want[i].Files, want[i].Bytes = want[i].Files+p.Files, want[i].Bytes+p.Bytes
							break
						}
					}
				}
				want = slices.DeleteFunc(want, func(n catalog.SnapshotNeed) bool { return n.Files == 0 && n.Tape != on.Tape })
				if needs, err := tx.SnapshotNeeds(s.ID, on.Tape); err != nil || !slices.Equal(needs, want) {
					r.t.Errorf("the snapshot %d on the tape %d needs %+v, %v; want %+v", s.ID, on.Tape, needs, err, want)
				}
			}
		}
		return nil
	}))
	slices.Reverse(all)
	return all
}

// rebuild returns every snapshot of a tape, and has nothing but the tape.
func (r *rig) rebuild(tp *fake.Tape) (all []map[string]string) {
	r.t.Helper()
	folder, err := ontape.Open(r.t.Context(), shelved{tp})
	r.must(err)
	r.must(folder.Check(r.t.Context()))
	for range folder.Snapshots {
		all = append(all, map[string]string{})
	}
	put := func(l ontape.Line, from *fake.Tape) error {
		for i := range all {
			if !l.Snapshots.Has(i + 1) {
				continue
			}
			content, err := from.ReadFile(l.Name)
			if err != nil {
				return err
			}
			all[i][l.Path] = string(content[l.Offset:][:l.Length])
		}
		return nil
	}
	r.must(folder.Manifest(r.t.Context(), func(l ontape.Line) error { return put(l, tp) }))
	r.must(folder.Earlier(r.t.Context(), func(l ontape.Line) error {
		uuid := folder.Chain.Tapes[slices.IndexFunc(folder.Chain.Tapes, func(t ontape.ChainTape) bool { return t.Tape == l.Tape })].VolumeUUID
		return put(l, r.shelf.Tapes()[slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == uuid })])
	}))
	for i, s := range folder.Snapshots {
		if s.Files != int64(len(all[i])) {
			r.t.Errorf("%s says that its snapshot %d has %d files, and its list has %d", folder.Tape, i+1, s.Files, len(all[i]))
		}
	}
	return all
}

// checkAll is check for all tapes of a copy, one after the other. The last snapshot of each tape also comes back
// with the README of that tape, for which nobody needs a list of another one.
func (r *rig) checkAll(copy int, want ...map[string]string) {
	r.t.Helper()
	dirs := map[string]string{}
	for _, known := range r.tapes() {
		i := slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == known.UUID })
		if known.Collection != "docs" || known.Copy != copy || i < 0 {
			continue
		}
		tp := r.shelf.Tapes()[i]
		dirs[known.ID] = tp.FilesDir()
		n := len(r.rebuild(tp))
		if n > len(want) {
			r.t.Fatalf("%s has %d snapshots, and only %d are left", known.ID, n, len(want))
		}
		r.check(tp, want[:n]...)
		if n > 0 {
			files, _, said := ontapetest.Snapshot(r.t, dirs, known.ID, n)
			if said != "" || !maps.Equal(files, want[n-1]) {
				r.t.Errorf("with the README of %s, snapshot %d has %v, want %v. The commands say %q", known.ID, n, sizes(files), sizes(want[n-1]), said)
			}
		}
		want = want[n:]
	}
	if len(want) > 0 {
		r.t.Errorf("no tape has the last %d snapshots", len(want))
	}
}

// check compares the snapshots on a tape with what they must have.
func (r *rig) check(tp *fake.Tape, want ...map[string]string) {
	r.t.Helper()
	got := r.rebuild(tp)
	if len(got) != len(want) {
		r.t.Fatalf("the tape has %d snapshots, want %d", len(got), len(want))
	}
	for i := range want {
		if !maps.Equal(got[i], want[i]) {
			r.t.Errorf("snapshot %d of the tape has %v, want %v", i+1, sizes(got[i]), sizes(want[i]))
		}
	}
}

func sizes(files map[string]string) (list []string) {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		list = append(list, name+" "+words.Size(int64(len(files[name]))))
	}
	return list
}

func counts(s catalog.Snapshot) [5]int64 {
	return [5]int64{s.Files, s.New, s.Changed, s.Deleted, s.LeftOut}
}

// The first one is full, and the others only write what is new.
func TestSnapshots(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.item("docs/two")
		r.put("docs/plan.txt", 60_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()

		r.replace("docs/one/large", 120_000, false)
		r.replace("docs/one/a", 900, false)
		r.put("docs/three/new", 2000)
		r.must(os.Remove(r.path("docs/two/b")))
		r.must(os.Rename(r.path("docs/plan.txt"), r.path("docs/plan 2026.txt")))
		second := r.takes()
		third := r.takes()
		r.write("docs/one/a", []byte(first["docs/one/a"])) // as it was at first
		r.put("docs/two/b", 3000)
		r.must(os.RemoveAll(r.path("docs/three")))
		fourth := r.takes()
		r.check(tp, first, second, third, fourth)
		r.described("docs")

		all := r.snapshots()
		if len(all) != 4 || !all[0].Full || all[1].Full || all[3].Volume != 1 {
			t.Fatalf("the catalog has %+v", all)
		}
		for i, want := range [][5]int64{{9, 9, 0, 0, 0}, {9, 2, 2, 2, 0}, {9, 0, 0, 0, 0}, {9, 1, 1, 1, 0}} {
			if got := counts(all[i]); got != want {
				t.Errorf("snapshot %d counts %v, want %v", i+1, got, want)
			}
		}
		if all[1].Bytes < 122_900 || all[1].Bytes > 140_000 || all[2].Bytes != 0 {
			t.Errorf("%d and %d bytes were written for the second and third one", all[1].Bytes, all[2].Bytes)
		}
		if tapes := r.tapes(); len(tapes) != 1 || tapes[0].Full {
			t.Errorf("the tapes are %+v", tapes)
		}
	})
}

// With the mode full, everything is written each time, also on the same tape.
func TestFullSnapshots(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		full := collection.SnapshotFull
		r.docs(collection.SnapshotChanges{Mode: &full})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()
		r.replace("docs/one/a", 800, false)
		second := r.takes()
		r.check(tp, first, second)
		if all := r.snapshots(); len(all) != 2 || !all[1].Full || all[1].Bytes < 150_000 || counts(all[1]) != [5]int64{4, 0, 1, 0, 0} {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// A snapshot that does not fit any more begins a new chain, and nothing of it is on the old tape.
func TestNextChain(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		r.item("docs/one")
		r.put("docs/large", 700_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()
		r.put("docs/one/a", 800)
		second := r.takes()

		r.replace("docs/large", 900_000, false)
		id := r.queueSnapshot()
		r.untilNext(id)
		before := r.print(tp)
		next := r.blank()
		third := r.onNAS()
		r.insertFor(id, next)
		r.finish(id)
		r.put("docs/one/new", 100)
		fourth := r.takes()
		if r.print(tp) != before {
			t.Error("the job has written to the old tape")
		}
		r.check(tp, first, second)
		r.check(next, third, fourth)
		all := r.snapshots()
		if len(all) != 4 || all[1].Volume != 1 || all[2].Volume != 2 || !all[2].Full || all[3].Full || counts(all[2]) != [5]int64{5, 0, 1, 0, 0} {
			t.Errorf("the catalog has %+v", all)
		}
		if tapes := r.tapes(); len(tapes) != 2 || !tapes[0].Full || tapes[1].Full {
			t.Errorf("the tapes are %+v", tapes)
		}
	})
}

// A tape that ends early keeps its whole snapshots, and the one in hand goes on the next tape.
func TestTapeEndsDuringSnapshot(t *testing.T) {
	t.Parallel()
	for _, how := range cases([]string{"full", "full without warning", "damaged"}, "full", "damaged") {
		t.Run(how, func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("docs/one")
				r.docs(collection.SnapshotChanges{})
				tp := r.blank()
				r.insert(tp)
				first := r.takes()
				r.put("docs/one/new", 70_000)
				r.put("docs/two/new", 300_000)
				r.put("docs/zwei/new", 300_000)
				r.must(endings(tp)[how](600_000))
				id := r.queueSnapshot()
				r.untilNext(id)
				if all := r.snapshots(); len(all) != 1 {
					t.Errorf("before the second tape, the catalog has %+v", all)
				}
				r.check(tp, first)
				next := r.blank()
				second := r.onNAS()
				r.insertFor(id, next)
				r.finish(id)
				r.check(next, second)
				r.check(tp, first)
				if all := r.snapshots(); len(all) != 2 || !all[1].Full || all[1].Volume != 2 {
					t.Errorf("the catalog has %+v\n%s", all, r.lines(id))
				}
				if tapes := r.tapes(); !tapes[0].Full || tapes[1].Full || tapes[0].Suspect != (how == "damaged") {
					t.Errorf("the tapes are %+v", tapes)
				}
				files := must(tp.Files())
				files = slices.DeleteFunc(files, func(f tape.File) bool { return ontape.Own(f.Path) })
				want, stays := 1, ""
				if how == "full without warning" {
					// Nothing can be taken off such a tape. What the job has written stays there, and
					// counts nowhere; r.check has the files that do.
					want, stays = 2, "1 file that should go stays on it and does not count."
				}
				if len(files) != want || !strings.Contains(r.lines(id), stays) {
					t.Errorf("the first tape has %v\n%s", files, r.lines(id))
				}
			})
		})
	}
}

// No tape has room for it, so the job does not use up one after the other.
func TestSnapshotLargerThanATape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/a", 1_200_000)
		r.put("docs/b", 1_200_000)
		r.docs(collection.SnapshotChanges{})
		r.insert(r.blank())
		id := r.queueSnapshot()
		r.wantTooSmall(id, "T001")
		r.known()
		if _, err := r.engine.Queue(t.Context(), SnapshotSpec("docs")); err == nil || !strings.Contains(err.Error(), "no tape has room for") {
			t.Errorf("when that is known: %v", err)
		}
		if len(r.snapshots()) != 0 {
			t.Error("there is a snapshot")
		}
	})
}

// A share that is gone looks empty. That is no deletion, and the job waits for it.
func TestSnapshotOfAShareThatIsGone(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.put("docs/two", 60_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()

		// The disk is gone, and its empty folder is left.
		r.must(os.Rename(r.path("docs"), r.path(".away")))
		r.must(os.Mkdir(r.path("docs"), 0o755))
		id := r.queueSnapshot()
		r.until(id, "waiting")
		if p := r.problem(id); p.Kind != problem.Source {
			t.Errorf("the problem is %+v", p)
		}
		r.wait(40 * time.Minute)
		if all := r.snapshots(); len(all) != 1 {
			t.Errorf("there is a snapshot without the share: %+v", all)
		}
		r.must(os.Remove(r.path("docs")))
		r.must(os.Rename(r.path(".away"), r.path("docs")))
		r.finish(id)
		r.check(tp, first, first)
		if all := r.snapshots(); len(all) != 2 || counts(all[1]) != [5]int64{5, 0, 0, 0, 0} {
			t.Errorf("the catalog has %+v", all)
		}

		// Something else is mounted there now.
		r.mounts = func(places []storage.Place) []storage.Place {
			for i := range places {
				places[i].Identity += " another one"
			}
			return places
		}
		id = r.queueSnapshot()
		r.until(id, "waiting")
		r.answer(id, problem.FinishWithout)
		r.until(id, "done")
		if all := r.snapshots(); len(all) != 2 || !strings.Contains(r.lines(id), "there is no snapshot") {
			t.Errorf("the catalog has %+v, and the log\n%s", all, r.lines(id))
		}
	})
}

// The catalog came back from the tapes, and the NAS is not complete yet. The snapshot waits.
func TestSnapshotAfterARecovery(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		for i := range 4 {
			r.put(fmt.Sprintf("docs/%d", i), 60_000)
		}
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()

		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(t.Context()) }))
		r.must(os.Mkdir(r.path(".away"), 0o755))
		for i := range 3 {
			r.must(os.Rename(r.path(fmt.Sprintf("docs/%d", i)), r.path(fmt.Sprintf(".away/%d", i))))
		}
		id := r.queueSnapshot()
		r.until(id, "waiting")
		p, facts := r.problem(id), problem.SourceFacts{}
		r.must(p.Facts(&facts))
		if !strings.HasPrefix(facts.Why, "The catalog came back from the tapes") || facts.Path != r.path("docs") {
			t.Errorf("the problem is %+v", p)
		}
		for i := range 3 {
			r.must(os.Rename(r.path(fmt.Sprintf(".away/%d", i)), r.path(fmt.Sprintf("docs/%d", i))))
		}
		r.finish(id)
		r.check(tp, first, first)
		if all := r.snapshots(); len(all) != 2 || counts(all[1]) != [5]int64{4, 0, 0, 0, 0} {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// One of two folders is gone. Nothing of it counts as deleted, and the snapshot waits for it.
func TestSnapshotWithoutOneFolder(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.item("more/one")
		r.docs(collection.SnapshotChanges{}, "more")
		tp := r.blank()
		r.insert(tp)
		r.finish(r.queueSnapshot())

		r.must(os.Rename(r.path("more"), r.path(".away")))
		r.must(os.Mkdir(r.path("more"), 0o755))
		r.replace("docs/one/a", 900, false)
		id := r.queueSnapshot()
		r.until(id, "waiting")
		if p := r.problem(id); p.Kind != problem.Source || !strings.Contains(current(r.get(id)).Detail, r.path("more")) {
			t.Errorf("the problem is %+v, and the job says %s", p, current(r.get(id)).Detail)
		}

		// Somebody says that it is right so, and the job goes on by itself.
		r.must(os.Remove(r.path("more")))
		r.must(os.Mkdir(r.path("more"), 0o755))
		r.scan()
		r.finish(id)
		if all := r.snapshots(); len(all) != 2 || counts(all[1]) != [5]int64{4, 0, 1, 4, 0} {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// The share goes away while the job writes. Without the rest there is no snapshot, and the next
// one uses what is on the tape.
func TestSnapshotWithoutTheRest(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		r.put("docs/a", 300_000)
		r.put("docs/b", 300_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		gone := false
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			if file == "docs/b" && !gone {
				gone = true
				r.must(os.Rename(r.path("docs"), r.path(".away")))
				r.must(os.Mkdir(r.path("docs"), 0o755))
			}
			return real
		}
		id := r.queueSnapshot()
		r.until(id, "waiting")
		r.answer(id, problem.FinishWithout)
		r.until(id, "done")
		if all := r.snapshots(); len(all) != 0 {
			t.Errorf("there is a snapshot with a half: %+v", all)
		}
		r.check(tp)
		r.must(os.Remove(r.path("docs")))
		r.must(os.Rename(r.path(".away"), r.path("docs")))
		want := r.takes()
		r.check(tp, want)
		if all := r.snapshots(); len(all) != 1 || !all[0].Full || all[0].Files != 2 {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// A file that changes after the snapshot was frozen is in it neither as it was nor as it is.
func TestFileChangesDuringSnapshot(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.put("docs/log", 80_000)
		r.put("docs/stays", 80_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()

		r.replace("docs/log", 81_000, false)
		r.replace("docs/one/a", 900, false)
		r.replace("docs/stays", 82_000, false)
		changes := map[string]int{"docs/log": 90_000, "docs/one/a": 901}
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			if n := changes[file]; n > 0 {
				delete(changes, file)
				r.wait(0)
				content := strings.Repeat("later", n/5)
				r.must(os.WriteFile(r.path(file), []byte(content), 0o600))
				r.must(os.Chtimes(r.path(file), time.Now().Add(time.Second), time.Now().Add(time.Second)))
			}
			return real
		}
		want := r.onNAS()
		delete(want, "docs/log")
		delete(want, "docs/one/a")
		id := r.queueSnapshot()
		r.finish(id)
		r.check(tp, first, want)
		if all := r.snapshots(); len(all) != 2 || counts(all[1]) != [5]int64{4, 0, 1, 0, 2} {
			t.Errorf("the catalog has %+v", all)
		}
		if !strings.Contains(r.lines(id), "“docs/log” is not in the snapshot. It was changed") || !strings.Contains(r.lines(id), "does not have 2 files") {
			t.Errorf("the log is\n%s", r.lines(id))
		}
		third := r.takes()
		r.check(tp, first, want, third)
		if all := r.snapshots(); counts(all[2]) != [5]int64{6, 0, 2, 0, 0} {
			t.Errorf("the third one is %+v", all[2])
		}
	})
}

// A snapshot is there when all of it is, and not before. An interruption changes nothing.
func TestInterruptedSnapshot(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"restart", "power cut", "cancel"} {
		t.Run(how, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				for _, name := range []string{"a", "b", "c", "d"} {
					r.put("docs/"+name, 200_000)
				}
				r.docs(collection.SnapshotChanges{})
				tp := r.blank()
				r.insert(tp)
				first := r.takes()
				r.put("docs/e", 250_000)
				r.put("docs/f", 250_000)
				want := r.onNAS()
				id := r.queueSnapshot()
				for _, step := range []string{job.StepWrite, job.StepVerify, job.StepFinalize} {
					if how == "cancel" && step != job.StepVerify {
						continue
					}
					r.until(id, step)
					if all := r.snapshots(); len(all) != 1 {
						t.Fatalf("at %s, the catalog has %+v", step, all)
					}
					switch how {
					case "restart":
						r.stop()
						r.start(r.store)
					case "power cut":
						r.start(r.cutPower())
						if j := r.follow(id, func(j *job.Job) bool { return j.State == job.Stopped || j.State == job.Running || j.State.Finished() }); j.State == job.Stopped {
							r.answer(id, problem.Continue)
						}
					case "cancel":
						must(r.engine.Cancel(t.Context(), id))
						r.until(id, "cancelled")
						if all := r.snapshots(); len(all) != 1 {
							t.Errorf("after the cancel, the catalog has %+v", all)
						}
						r.check(tp, first)
						id = r.queueSnapshot()
					}
				}
				r.finish(id)
				r.check(tp, first, want)
				if all := r.snapshots(); len(all) != 2 || counts(all[1]) != [5]int64{6, 2, 0, 0, 0} {
					t.Errorf("the catalog has %+v", all)
				}
				r.compare("docs")
			})
		})
	}
}

// After a power cut, the job waits for an answer, and there can be a scan meanwhile. What that
// one finds is not in the snapshot.
func TestScanDuringSnapshot(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for _, name := range []string{"a", "b", "c", "d"} {
			r.put("docs/"+name, 200_000)
		}
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		want := r.onNAS()
		id := r.queueSnapshot()
		r.until(id, job.StepWrite)
		r.wait(10 * time.Second)
		r.start(r.cutPower())
		r.until(id, "stopped")
		r.replace("docs/c", 210_000, false)
		r.must(os.Remove(r.path("docs/d")))
		r.put("docs/e", 100)
		r.scan()
		next := r.onNAS()
		r.answer(id, problem.Continue)
		r.finish(id)
		delete(want, "docs/c")
		delete(want, "docs/d")
		r.check(tp, want)
		if all := r.snapshots(); len(all) != 1 || counts(all[0]) != [5]int64{2, 2, 0, 0, 2} {
			t.Errorf("the catalog has %+v", all)
		}
		r.finish(r.queueSnapshot())
		r.check(tp, want, next)
	})
}

// Freezing uses the scan's start, even when the scan and the later job take time.
func TestSnapshotTimeIsScanStart(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/plan.txt", 100)
		r.docs(collection.SnapshotChanges{})
		r.scan()
		// The files are known. Supply scan times directly to isolate the freeze from
		// the scanner, whose fast test filesystem could finish within the same second.
		r.kind.Scanner = nil
		takenAt := time.Now().Truncate(time.Second)
		id, err := r.catalog.StartScan(t.Context(), takenAt)
		r.must(err)
		r.wait(5 * time.Second)
		r.must(r.catalog.FinishScan(t.Context(), id, time.Now(), nil))
		r.wait(5 * time.Second)

		tp := r.blank()
		r.insert(tp)
		want := r.onNAS()
		r.finish(r.queueSnapshot())
		all := r.snapshots()
		if len(all) != 1 || !all[0].TakenAt.Equal(takenAt) {
			t.Errorf("the catalog has %+v, want TakenAt %s", all, takenAt)
		}
		r.check(tp, want)
	})
}

// A job can wait for a blank tape for weeks. Its snapshot then has what the last scan has found.
func TestSnapshotWaitsForATape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.put("docs/old", 100)
		r.docs(collection.SnapshotChanges{})
		id := r.queueSnapshot()
		r.untilNext(id)
		r.wait(5 * time.Hour)
		r.replace("docs/one/a", 5000, false)
		r.must(os.Remove(r.path("docs/old")))
		r.scan()
		tp := r.blank()
		want := r.onNAS()
		r.insertFor(id, tp)
		r.finish(id)
		r.check(tp, want)
		if all := r.snapshots(); len(all) != 1 || counts(all[0]) != [5]int64{4, 4, 0, 0, 0} || time.Since(all[0].TakenAt) > time.Hour {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// What is not right on the tape is written once more, or the snapshot goes on another one.
func TestWrongOnTapeOfSnapshot(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		r.put("docs/a", 200_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()
		r.put("docs/b", 200_000)
		second := r.onNAS()
		id := r.queueSnapshot()
		r.until(id, job.StepVerify)
		r.must(tp.Corrupt("docs/b", 1000))
		r.finish(id)
		r.check(tp, first, second)
		if !strings.Contains(r.lines(id), "had to be written a second time") && !strings.Contains(r.lines(id), "will be written to it once more") {
			t.Errorf("the log is\n%s", r.lines(id))
		}
	})
}

func TestDescribeSnapshot(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("docs/one")
		r.collect("g")
		r.docs(collection.SnapshotChanges{})
		r.scan()
		for params, want := range map[string]string{
			`{"collection":"docs"}`:              "",
			`{"collection":"g"}`:                 "g is not a collection of snapshots",
			`{"collection":"docs","force":true}`: "one parameter",
			`{}`:                                 "must be the id of a collection",
			`{"collection":"nothing"}`:           "a collection that exists",
		} {
			d, err := r.kind.Snapshots().Describe(t.Context(), []byte(params))
			if err != nil {
				if want == "" || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: %v", params, err)
				}
				continue
			}
			if want != "" || d.Title != "docs: snapshot → Vol. 1" || d.Access != job.WriteNewTape || len(d.Steps) != 6 || d.Steps[0] != job.StepPrepare || d.Total.Bytes != 153_700 {
				t.Errorf("%s: %+v", params, d)
			}
		}
		id := r.queueSnapshot()
		if _, err := r.engine.Queue(t.Context(), SnapshotSpec("docs")); err == nil || !strings.Contains(err.Error(), "is not done yet") {
			t.Errorf("a second job: %v", err)
		}
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		r.queueSnapshot()
	})
}
