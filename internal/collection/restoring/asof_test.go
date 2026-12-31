package restoring

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta/filemetatest"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// chain is a tape with snapshots of the folder d, which no job has written. It is the last one of its chain.
type chain struct {
	r    *rig
	tape *fake.Tape
	made library.Tape
	has  map[[32]byte]bool // what is on the tapes of the chain
	n    int               // how many snapshots the chain has
	// first is the first tape of the chain, by its number in the catalog.
	first int64
}

func (r *rig) chain(volume int) *chain { r.t.Helper(); return r.chainOf(volume, 1) }

// chainOf begins a chain of a copy.
func (r *rig) chainOf(volume, copy int) *chain {
	r.t.Helper()
	tp, id := r.tape("d", volume, copy, func(*hand) {})
	made, err := r.library.Tape(r.t.Context(), id)
	r.must(err)
	return &chain{r: r, tape: tp, made: made, has: map[[32]byte]bool{}, first: made.Row}
}

// next is the next tape of the chain, which gets only what the chain does not have.
func (c *chain) next() *chain {
	c.r.t.Helper()
	more := *c
	tp, id := c.r.tapeAfter(c.first, "d", c.made.Volume+1, c.made.Copy, func(*hand) {})
	made, err := c.r.library.Tape(c.r.t.Context(), id)
	c.r.must(err)
	more.tape, more.made = tp, made
	return &more
}

// taken is a snapshot, with what the folder had then.
type taken struct {
	id   int64
	at   time.Time
	tree map[string]string
	name string // the folder for it
}

// begin scans the folder and freezes what it has.
func (r *rig) begin(job int64) (id int64, at time.Time) {
	r.t.Helper()
	at = time.Now()
	r.scan()
	r.wait(time.Minute) // until every file was read
	r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) (err error) {
		id, err = catalog.In(r.t.Context(), q).Freeze("d", job, at)
		return err
	}))
	return id, at
}

// take takes a snapshot. The files of leaveOut cannot be read for it.
func (c *chain) take(leaveOut ...string) taken {
	c.r.t.Helper()
	id, at := c.r.begin(5000)
	tree := c.r.docs("d")
	c.finish(id, 5000, leaveOut...)
	for _, name := range leaveOut {
		delete(tree, name)
	}
	c.r.wait(time.Hour)
	return taken{id, at.Truncate(time.Second), tree, at.Format("d-2006-01-02-150405")}
}

// finish writes what a frozen snapshot needs: the small files into a pack, and the others
// beside it.
func (c *chain) finish(id, job int64, leaveOut ...string) {
	r := c.r
	r.t.Helper()
	c.n++
	var entries []catalog.Written
	r.fill(c.tape, c.made, job, func(h *hand) {
		var small []string
		docs := r.docs("d")
		for _, name := range slices.Sorted(maps.Keys(docs)) {
			if strings.HasPrefix(docs[name], "link to ") {
				continue // no collection has links
			}
			content := r.content(name)
			if hash := sha256.Sum256(content); c.has[hash] || slices.Contains(leaveOut, name) {
				continue
			} else {
				c.has[hash] = true
			}
			if len(content) < 10_000 {
				small = append(small, name)
				continue
			}
			meta, _ := h.content(name)
			h.put(fmt.Sprintf("%s.%d", name, c.n), content)
			h.entries = append(h.entries, catalog.Written{Size: meta.Size, Content: &meta})
		}
		if len(small) > 0 {
			h.pack(fmt.Sprintf("d/pack-%04d.tar", c.n), small...)
		}
		entries = h.entries
	})
	r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(r.t.Context(), q)
		if err := tx.WrittenForSnapshot(id, entries); err != nil {
			return err
		}
		if c.made.Copy > 1 {
			_, err := tx.PutSnapshotCopy(id, c.made.Row, job, 1, c.n == 1)
			return errors.Join(err, tx.SnapshotCopyDone(job))
		}
		if _, err := tx.PutSnapshotOnTape(id, c.made.Row, 1, c.n == 1); err != nil {
			return err
		}
		return tx.SnapshotDone(id)
	}))
}

// docs is what a folder has now, with the hash, the time and the mode of each file.
func (r *rig) docs(folder string) map[string]string {
	r.t.Helper()
	all := r.tree()
	maps.DeleteFunc(all, func(name, _ string) bool { return !strings.HasPrefix(name, folder+"/") })
	return all
}

// below is a part of the tree of a snapshot.
func (s taken) below(folder string) map[string]string {
	part := maps.Clone(s.tree)
	maps.DeleteFunc(part, func(name, _ string) bool { return name != folder && !strings.HasPrefix(name, folder+"/") })
	return part
}

// wantBack compares what is in a folder with a part of a snapshot, file for file, and deletes it.
func (r *rig) wantBack(what, to string, want map[string]string) {
	r.t.Helper()
	got := map[string]string{}
	for name, file := range r.docs(to) {
		got[strings.TrimPrefix(name, to+"/")] = file
	}
	for name := range got {
		if got[name] != want[name] {
			r.t.Errorf("%s: %s is %s, want %q", what, name, got[name], want[name])
		}
	}
	for name := range want {
		if got[name] == "" {
			r.t.Errorf("%s: %s is not there", what, name)
		}
	}
	r.must(os.RemoveAll(r.path(to)))
}

func (r *rig) folderOf(path string, at time.Time) object {
	return object{"folders": []object{{"collection": "d", "path": r.path(path)}}, "as_of": at}
}

func (r *rig) plan(params object) *Plan {
	r.t.Helper()
	d, err := r.engine.DryRun(r.t.Context(), r.spec(params))
	r.must(err)
	return d.Details.(*Plan)
}

func numbers(tapes []collection.OnTapes) (text string) {
	for _, t := range tapes {
		text += fmt.Sprintf("%s:%d ", t.Tape.ID, t.Files)
	}
	return strings.TrimSpace(text)
}

// versions makes the collection d and changes its folder twice. It takes a snapshot before,
// between and after that.
func (r *rig) versions() (c *chain, all []taken) {
	r.put("d/app/main.go", 900)
	r.put("d/app/lib/large.bin", 60_000)
	r.put("d/app/lib/twin.bin", 700)
	r.write("d/copy of twin.bin", noise("d/app/lib/twin.bin", 700), day.Add(time.Hour))
	r.put("d/empty", 0)
	r.put("d/notes/plan.txt", 50_000)
	r.put("d/notes/old.txt", 800)
	r.put("d/notes/will move.txt", 1200)
	r.must(os.Chmod(r.path("d/notes/plan.txt"), 0o600))
	r.collectAs("d", collection.Snapshot)
	c = r.chain(1)
	all = append(all, c.take())

	r.write("d/app/main.go", noise("main, again", 950), day.Add(2*time.Hour))
	r.write("d/app/lib/large.bin", noise("large, again", 61_000), day.Add(2*time.Hour))
	r.must(os.Remove(r.path("d/notes/old.txt")))
	r.must(os.MkdirAll(r.path("d/archive"), 0o755))
	r.must(os.Rename(r.path("d/notes/will move.txt"), r.path("d/archive/moved.txt")))
	r.put("d/new/one.txt", 300)
	all = append(all, c.take())

	// One is as it was at first, one is back, and one was moved back and then changed.
	r.write("d/app/main.go", noise("d/app/main.go", 900), day)
	r.write("d/notes/old.txt", noise("d/notes/old.txt", 800), day.Add(3*time.Hour))
	r.must(os.Rename(r.path("d/archive/moved.txt"), r.path("d/notes/will move.txt")))
	r.write("d/notes/will move.txt", noise("moved and changed", 1300), day.Add(4*time.Hour))
	r.must(os.RemoveAll(r.path("d/new")))
	return c, append(all, c.take())
}

// Nothing was ever written under the path of a duplicate. It was moved since, so only the snapshot
// brings it back there. The list on the tape still has it, because it is how a snapshot is put
// together without tapeshelf.
func TestAsOfHasADuplicateThatWasMoved(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/a.bin", 700)
		r.write("d/b.bin", noise("d/a.bin", 700), day)
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		first := c.take()
		r.must(os.Rename(r.path("d/b.bin"), r.path("d/c.bin")))
		c.take()
		r.insert(c.tape)

		params := r.folderOf("d", first.at)
		params["to"] = r.path("back")
		r.until(r.queue(params), job.Done)
		r.wantBack("the first snapshot", "back", first.tree)

		delete(params, "as_of")
		r.until(r.queue(params), job.Done)
		r.wantBack("now", "back", r.docs("d"))

		var listed []string
		r.must(catalog.New(r.store).TapePaths(t.Context(), c.made.Row, func(p catalog.TapePath) error {
			listed = append(listed, p.File.Path+" "+p.Snapshots.String())
			return nil
		}))
		slices.Sort(listed)
		if want := []string{"d/a.bin 1-2", "d/b.bin 1", "d/c.bin 2"}; !slices.Equal(listed, want) {
			t.Errorf("the list on the tape has %q, want %q", listed, want)
		}
	})
}

// Every snapshot comes back as the folder was, file for file, also a part of it. Then the tape
// is in another drive, and everything on the NAS is gone.
func TestAsOf(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		c, all := r.versions()
		r.must(os.RemoveAll(r.path("d")))
		r.must(os.MkdirAll(r.path("d"), 0o755))
		r.scan()
		check := r.untouched(c.tape)
		r.insert(c.tape)

		for i, s := range all {
			what := fmt.Sprintf("snapshot %d", i+1)
			// Any time until the next one means this one.
			at := s.at.Add(time.Duration(i) * 25 * time.Minute)
			params := r.folderOf("d", at)
			p := r.plan(params)
			if p.To != r.path("restore/"+s.name) || p.Own != p.To || p.About || p.Files != int64(len(s.tree)) || numbers(p.Tapes) != fmt.Sprintf("T001:%d", len(s.tree)) ||
				!p.AsOf.Equal(s.at) || p.LeftOut != 0 || p.OnNoTape != 0 || p.Missing != 0 || p.Title != "Restore d as of "+s.at.Format(time.DateOnly) {
				t.Errorf("%s: the plan is %+v", what, p)
			}
			id := r.queue(params)
			j := r.until(id, job.Done)
			if j.Title != p.Title || j.Progress.Total != (job.Amount{Files: p.Files, Bytes: p.Bytes}) {
				t.Errorf("%s: the job is %q with %+v, and the plan was %+v", what, j.Title, j.Progress.Total, p)
			}
			r.says(id, "The files are those of the snapshot of "+s.at.UTC().Format(time.RFC3339), count(len(s.tree), "file was", "files were")+" restored to "+p.To)
			r.wantBack(what, "restore/"+s.name, s.tree)

			for _, folder := range []string{"d/app", "d/notes", ""} {
				params := r.folderOf(folder, at)
				params["to"] = r.path("back")
				want := s.tree // the storage folder is the whole collection
				if folder != "" {
					want = s.below(folder)
				}
				if p := r.plan(params); p.Files != int64(len(want)) {
					t.Errorf("%s of %q: the plan has %d files, want %d", what, folder, p.Files, len(want))
				}
				r.until(r.queue(params), job.Done)
				r.wantBack(what+" of "+folder, "back", want)
			}
		}

		// A file is another one at each time, and none where it was not there.
		main, moved := r.known("d/app/main.go"), r.known("d/archive/moved.txt")
		for i, s := range all {
			files := object{"files": []object{{"id": main.ID}, {"id": moved.ID}}, "as_of": s.at, "to": r.path("back")}
			want := maps.Clone(s.below("d/app/main.go"))
			maps.Copy(want, s.below("d/archive/moved.txt"))
			if p := r.plan(files); p.Files != int64(len(want)) || p.Missing != 2-len(want) {
				t.Errorf("the files of snapshot %d are %d with %d missing, want %d", i+1, p.Files, p.Missing, len(want))
			}
			r.until(r.queue(files), job.Done)
			r.wantBack(fmt.Sprintf("the files of snapshot %d", i+1), "back", want)
		}
		// An item, and what is selected twice.
		item := object{"items": []int64{*main.ItemID}, "folders": []object{{"collection": "d", "path": r.path("d/app/lib")}}, "files": []object{{"id": main.ID}}, "as_of": all[1].at, "to": r.path("back")}
		if p := r.plan(item); p.Files != 3 || numbers(p.Tapes) != "T001:3" {
			t.Errorf("the plan for an item is %+v", p)
		}
		r.until(r.queue(item), job.Done)
		r.wantBack("an item", "back", all[1].below("d/app"))
		check()
	})
}

// Nothing is restored without a snapshot that counts for the time, and the error says why.
func TestAsOfRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		refused := func(what string, params object, code fault.Code, field, says string) {
			t.Helper()
			_, err := r.engine.Queue(t.Context(), r.spec(params))
			f, ok := errors.AsType[*fault.Error](err)
			if !ok || f.Code != code || f.Details["field"] != field || !strings.Contains(f.Message, says) {
				t.Errorf("%s: %v %v, want %s about %s with %q", what, err, f, code, field, says)
			}
		}
		r.put("d/a", 100)
		r.put("g/a", 100)
		r.collectAs("d", collection.Snapshot)
		g := r.collect("g")
		r.scan()
		now := time.Now()
		refused("no snapshot", r.folderOf("d", now), fault.BadRequest, "as_of", "as_of needs a snapshot, and d has none yet.")

		c := r.chain(1)
		first := c.take()
		r.put("d/later/b", 200)
		// One that is still written does not count, also if it is on its tape.
		id, at := r.begin(6000)
		unfinished := func(when string) {
			t.Helper()
			if p := r.plan(r.folderOf("d", time.Now())); !p.AsOf.Equal(first.at) || p.Files != 1 {
				t.Errorf("%s, the plan is %+v", when, p)
			}
			refused(when, r.folderOf("d/later", time.Now()), fault.Conflict, "as_of", "Nothing of what is selected was there when the snapshot of "+first.at.UTC().Format(time.RFC3339))
		}
		unfinished("while it is written")
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := catalog.In(t.Context(), q).PutSnapshotOnTape(id, c.made.Row, 1, false)
			return err
		}))
		unfinished("before the tape describes it")
		c.finish(id, 6000)
		if p := r.plan(r.folderOf("d/later", time.Now())); !p.AsOf.Equal(at.Truncate(time.Second)) || p.Files != 1 {
			t.Errorf("when it is done, the plan is %+v", p)
		}

		refused("before the first one", r.folderOf("d", first.at.Add(-time.Second)), fault.BadRequest, "as_of", "as_of is before the first snapshot of d, which was taken at "+first.at.UTC().Format(time.RFC3339))
		both := r.folderOf("d", now)
		both["folders"] = append(both["folders"].([]object), object{"collection": g, "path": r.path("g")})
		refused("two collections", both, fault.BadRequest, "as_of", "one collection at a time")
		refused("a version", object{"files": []object{{"id": r.known("d/a").ID, "version": 1}}, "as_of": time.Now()}, fault.BadRequest, "files", "must not have a version")
		refused("photos", object{"photos": []object{{"collection": "d"}}, "as_of": time.Now()}, fault.BadRequest, "photos", "must be empty with as_of")
		for what, params := range map[string]object{
			"an unknown folder":     r.folderOf("d/none", time.Now()),
			"an unknown file":       {"files": []object{{"id": 4711}}, "as_of": time.Now()},
			"an unknown collection": {"folders": []object{{"collection": "x", "path": r.path("d")}}, "as_of": time.Now()},
			"no time":               {"files": r.selected("d/a"), "as_of": "yesterday"},
		} {
			_, err := r.engine.Queue(t.Context(), r.spec(params))
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.BadRequest {
				t.Errorf("%s: %v", what, err)
			}
		}
		in := r.folderOf("d", time.Now())
		in["to"] = r.path("d/back")
		refused("into the collection", in, fault.BadRequest, "to", "folder of a collection")
		r.free = func() int64 { return 99 }
		refused("without room", r.folderOf("d", first.at), fault.Conflict, "to", "Only 99 bytes are free")
	})
}

// What could not be read for a snapshot is named, and no other version takes its place.
func TestAsOfNamesWhatIsLeftOut(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/a", 100)
		r.put("d/in use/db", 20_000)
		r.put("d/in use/log", 200)
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		first := c.take()
		r.write("d/in use/db", noise("again", 21_000), day)
		r.write("d/in use/log", noise("more", 300), day)
		second := c.take("d/in use/db", "d/in use/log")
		third := c.take()
		r.insert(c.tape)

		both := []string{r.path("d/in use/db"), r.path("d/in use/log")}
		for _, folder := range []string{"d", "d/in use"} {
			params := r.folderOf(folder, second.at)
			// The file is in the folder, and it counts once.
			params["files"] = r.selected("d/in use/db", "d/a")
			params["to"] = r.path("back")
			p := r.plan(params)
			if p.Files != 1 || p.LeftOut != 2 || !slices.Equal(p.LeftOutFiles, both) || p.OnNoTape != 0 {
				t.Errorf("the plan for %s is %+v", folder, p)
			}
			id := r.queue(params)
			r.until(id, job.Done)
			r.says(id, "“"+both[0]+"” is not in the snapshot", "“"+both[1]+"” is not in the snapshot", "1 file was restored", "2 are not in the snapshot.")
			r.wantBack("the second snapshot", "back", second.tree)
		}
		for _, params := range []object{r.folderOf("d/in use", second.at), {"files": r.selected("d/in use/db"), "as_of": second.at}} {
			_, err := r.engine.Queue(t.Context(), r.spec(params))
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || f.Details["field"] != "as_of" || !strings.Contains(f.Message, "could not be read") {
				t.Errorf("only what was left out: %v", err)
			}
		}
		// The others have their own.
		for _, s := range []taken{first, third} {
			id := r.queue(r.folderOf("d", s.at))
			r.until(id, job.Done)
			r.wantBack("the snapshot around it", "restore/"+s.name, s.tree)
			if strings.Contains(r.lines(id), "not in the snapshot") {
				t.Errorf("the job says %s", r.lines(id))
			}
		}
	})
}

// The plan and the log name the first 100 files that a snapshot left out, and count the others.
// They are in two folders, so that no folder alone has more than 100.
func TestAsOfNamesAtMost100LeftOut(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		const named = 100 // docs/product.md, "Restoring a snapshot"
		r.put("d/a", 100)
		var out, want []string
		for i := range named + 1 {
			name := fmt.Sprintf("d/%s/%03d", map[bool]string{true: "busy", false: "more"}[i < 60], i)
			r.put(name, 50)
			out = append(out, name)
			if i < named {
				want = append(want, r.path(name))
			}
		}
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		s := c.take(out...)
		r.insert(c.tape)

		params := object{"folders": []object{{"collection": "d", "path": r.path("d/busy")}, {"collection": "d", "path": r.path("d/more")}},
			"files": r.selected("d/a"), "as_of": s.at, "to": r.path("back")}
		if p := r.plan(params); p.Files != 1 || p.LeftOut != named+1 || !slices.Equal(p.LeftOutFiles, want) {
			t.Errorf("the plan has %d files, %d left out, and names %d of them, want 1, %d and the first %d", p.Files, p.LeftOut, len(p.LeftOutFiles), named+1, named)
		}
		id := r.queue(params)
		r.until(id, job.Done)
		var told []string
		for line := range strings.Lines(r.lines(id)) {
			if strings.Contains(line, "is not in the snapshot, because") {
				told = append(told, line)
			}
		}
		for i, name := range want {
			if i >= len(told) || !strings.HasPrefix(told[i], "“"+name+"”") {
				t.Errorf("line %d of the log about what was left out is not about %s", i+1, name)
				break
			}
		}
		if len(told) != named {
			t.Errorf("the log names %d files that were left out, want %d", len(told), named)
		}
		r.says(id, "1 more file like this is not in the snapshot either.", "1 file was restored", "101 are not in the snapshot.")
		r.wantBack("the snapshot", "back", s.below("d/a"))
	})
}

// Empty folders and links do not come back, because no snapshot has them. A file that only got
// another time has the time at which a snapshot first had its content. Owner, permissions and
// attributes are the last that the file had with its content, also those of a scan between two
// snapshots.
func TestAsOfWhatDoesNotComeBack(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		first, second := noise("first", 900), noise("second", 950)
		r.write("d/kept", first, day)
		r.put("d/touched", 800)
		r.must(os.MkdirAll(r.path("d/hollow/deeper"), 0o755))
		r.must(os.Symlink("kept", r.path("d/link")))
		filemetatest.Set(t, r.path("d/kept"), "user.colour", []byte("red"))
		own := group(t, r.path("d/kept"))
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		var all []taken
		all = append(all, c.take())

		// Only the time of one and the details of the other change, twice.
		later := day.Add(time.Hour)
		r.must(os.Chtimes(r.path("d/touched"), later, later))
		r.must(os.Chmod(r.path("d/kept"), 0o600))
		filemetatest.Set(t, r.path("d/kept"), "user.colour", []byte("blue"))
		all = append(all, c.take())
		r.must(os.Chmod(r.path("d/kept"), 0o604))
		filemetatest.Set(t, r.path("d/kept"), "user.colour", []byte("green"))
		other := otherGroup(t, r.path("d/kept"))
		r.scan()
		// Then the content changes, with other details again.
		r.write("d/kept", second, day.Add(2*time.Hour))
		filemetatest.Set(t, r.path("d/kept"), "user.colour", []byte("yellow"))
		if other >= 0 {
			r.must(os.Lchown(r.path("d/kept"), -1, own))
		}
		all = append(all, c.take())
		r.insert(c.tape)

		touched := fmt.Sprintf("%x %v %v", sha256.Sum256(noise("d/touched", 800)), day.UTC(), fs.FileMode(0o640))
		for i, s := range all {
			what := fmt.Sprintf("snapshot %d", i+1)
			want := map[string]string{"d/touched": touched}
			colour, gid := "green", other
			if i < 2 {
				want["d/kept"] = fmt.Sprintf("%x %v %v", sha256.Sum256(first), day.UTC(), fs.FileMode(0o604))
			} else {
				want["d/kept"] = fmt.Sprintf("%x %v %v", sha256.Sum256(second), day.Add(2*time.Hour).UTC(), fs.FileMode(0o640))
				colour, gid = "yellow", own
			}
			if s.tree["d/link"] != "link to kept" {
				t.Errorf("%s: the folder did not have the link, but %q", what, s.tree["d/link"])
			}
			params := r.folderOf("d", s.at)
			params["to"] = r.path("back")
			r.until(r.queue(params), job.Done)
			value := make([]byte, 10)
			if n, err := unix.Getxattr(r.path("back/d/kept"), "user.colour", value); err != nil || string(value[:n]) != colour {
				t.Errorf("%s: the attribute is %q, %v, want %q", what, value[:max(n, 0)], err, colour)
			}
			if got := group(t, r.path("back/d/kept")); other >= 0 && got != gid {
				t.Errorf("%s: the group is %d, want %d", what, got, gid)
			}
			if _, err := os.Lstat(r.path("back/d/hollow")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: an empty folder has come back: %v", what, err)
			}
			r.wantBack(what, "back", want)
		}
	})
}

// group is that of a file.
func group(t *testing.T, name string) int {
	t.Helper()
	var info unix.Stat_t
	if err := unix.Lstat(name, &info); err != nil {
		t.Fatal(err)
	}
	return int(info.Gid)
}

// otherGroup gives a file another group, and returns it. A user who is not root can only choose
// one of his groups; with only one, it returns -1. Then the permissions stand for the group,
// because the catalog keeps them together, as one owner.
func otherGroup(t *testing.T, name string) int {
	t.Helper()
	own := group(t, name)
	if os.Getuid() == 0 {
		next := own + 1000
		if err := os.Lchown(name, -1, next); err != nil {
			t.Fatal(err)
		}
		return next
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g != own && os.Lchown(name, -1, g) == nil {
			return g
		}
	}
	return -1
}

// What a newer chain has of an older snapshot is read from there, if no drive here can read the
// tape of the older one.
func TestAsOfWithoutTheOldDrive(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/same", 500)
		r.put("d/changes", 400)
		r.put("d/more", 600)
		r.collectAs("d", collection.Snapshot)
		first := r.chain(1).take()
		r.write("d/changes", noise("again", 450), day)
		r.makes = 8
		r.chain(2).take()
		newer, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1-NEWER", Generation: 8, Speed: 1000})
		r.must(err)
		whole := r.folderOf("d", first.at)
		if p := r.plan(whole); numbers(p.Tapes) != "T001:3" || p.CannotRead != nil {
			t.Errorf("with the old drive, it needs %s and cannot read %q", numbers(p.Tapes), p.CannotRead)
		}
		r.drive = &jobtest.ReadOnly{Drive: newer, T: t}
		r.restart()
		if p := r.plan(whole); numbers(p.Tapes) != "T002:2 T001:1" || !slices.Equal(p.CannotRead, []string{"T001"}) {
			t.Errorf("with a newer drive, it needs %s and cannot read %q", numbers(p.Tapes), p.CannotRead)
		}
	})
}

// Most files of an old chain are in the next one too, which begins with a full copy. So a
// restore needs one tape if one has everything, also that of the other chain.
func TestAsOfWithTwoChains(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for i := range 6 {
			r.put(fmt.Sprintf("d/same/%d", i), 500+i)
		}
		r.put("d/changes", 400)
		r.collectAs("d", collection.Snapshot)
		one := r.chain(1)
		first := one.take()
		r.put("d/new", 600)
		second := one.take()
		r.write("d/changes", noise("again", 450), day)
		two := r.chain(2)
		third := two.take()

		wants := func(what string, params object, tapes string, onNoTape int64, inDrive ...string) {
			t.Helper()
			if p := r.plan(params); numbers(p.Tapes) != tapes || p.OnNoTape != onNoTape || !slices.Equal(p.InDrive, inDrive) {
				t.Errorf("%s: it needs %s in %v and %d files are on no tape, want %s", what, numbers(p.Tapes), p.InDrive, p.OnNoTape, tapes)
			}
		}
		whole := r.folderOf("d", first.at)
		wants("everything", whole, "T001:7", 0)
		wants("a part that both have", r.folderOf("d/same", first.at), "T001:6", 0)
		r.insert(two.tape)
		r.wait(time.Minute) // until the drive has read it
		wants("everything with the other tape in the drive", whole, "T001:7", 0)
		wants("a part with the other tape in the drive", r.folderOf("d/same", first.at), "T002:6", 0, "T002")
		wants("the new chain", r.folderOf("d", third.at), "T002:8", 0, "T002")
		id := r.queue(whole)
		r.asks(id, "T001")
		r.insert(one.tape)
		r.until(id, job.Done)
		r.wantBack("the first snapshot", "restore/"+first.name, first.tree)

		// The old chain is doubted: then only what nobody else has is read from it.
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect("T001") }))
		wants("with a suspect tape", whole, "T002:6 T001:1", 0, "T001")

		// It is lost while the job waits for it. What the new chain has comes back.
		r.insert(nil)
		id = r.queue(r.folderOf("d", second.at))
		r.asks(id, "T002")
		_, err := r.library.Mark(t.Context(), "T001", library.Lost)
		r.must(err)
		r.insert(two.tape)
		r.until(id, job.Done)
		r.says(id, "“restore/"+second.name+"/d/changes” could not be restored")
		rest := maps.Clone(second.tree)
		delete(rest, "d/changes")
		r.wantBack("the second snapshot without its tape", "restore/"+second.name, rest)
		wants("without its tape", whole, "T002:6", 1, "T002")
		id = r.queue(whole)
		r.until(id, job.Done)
		r.says(id, "1 file cannot come back, because no tape that can be used has it.", "1 is on no tape that can be used.")
		delete(first.tree, "d/changes")
		r.wantBack("the first snapshot without its tape", "restore/"+first.name, first.tree)
		params := object{"files": r.selected("d/changes"), "as_of": first.at}
		if _, err := r.engine.Queue(t.Context(), r.spec(params)); err == nil || !strings.Contains(err.Error(), "No tape that can be used has") {
			t.Errorf("a file on no tape: %v", err)
		}
	})
}

// A chain goes over three tapes. Without one of them, each date says what is still there.
func TestAsOfWithLostTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/same", 500)
		r.put("d/changes", 400)
		r.collectAs("d", collection.Snapshot)
		var dates []time.Time
		for volume := 1; volume <= 3; volume++ {
			dates = append(dates, r.chain(volume).take().at)
			r.write("d/changes", noise(fmt.Sprint("again", volume), 450), day)
		}
		// wants has the tapes and the files on none of them, for each date.
		wants := func(what string, want ...string) {
			t.Helper()
			for i, at := range dates {
				got := ""
				if d, err := r.engine.DryRun(t.Context(), r.spec(r.folderOf("d", at))); err != nil {
					got = err.Error()
				} else if p := d.Details.(*Plan); p != nil {
					got = fmt.Sprintf("%s, %d", numbers(p.Tapes), p.OnNoTape)
				}
				if !strings.Contains(got, want[i]) {
					t.Errorf("%s: for date %d, the plan says %q, want %q", what, i+1, got, want[i])
				}
			}
		}
		lose := func(tape string) {
			t.Helper()
			_, err := r.library.Mark(t.Context(), tape, library.Lost)
			r.must(err)
		}
		wants("with all tapes", "T001:2, 0", "T002:2, 0", "T003:2, 0")
		lose("T002")
		wants("without the one in the middle", "T001:2, 0", ":1, 1", "T003:2, 0")
		lose("T003")
		wants("without the newest one too", "T001:2, 0", "T001:1, 1", "T001:1, 1")
		lose("T001")
		const none = "No tape that can be used has"
		wants("without any", none, none, none)
		_, err := r.library.Mark(t.Context(), "T002", library.OK)
		r.must(err)
		wants("when one was found", "T002:1, 1", "T002:2, 0", "T002:1, 1")
	})
}

// wants compares the tapes of a plan, with the files that each one gives, and the files that are on none.
func (r *rig) wants(what string, params object, tapes string, onNoTape int64) {
	r.t.Helper()
	if p := r.plan(params); numbers(p.Tapes) != tapes || p.OnNoTape != onNoTape {
		r.t.Errorf("%s: it needs %s and %d files are on no tape, want %s and %d", what, numbers(p.Tapes), p.OnNoTape, tapes, onNoTape)
	}
}

func (r *rig) lose(tape string) {
	r.t.Helper()
	_, err := r.library.Mark(r.t.Context(), tape, library.Lost)
	r.must(err)
}

// A snapshot of a chain on three tapes comes back from the ones that have its files, and the plan names all of them
// before the job begins.
func TestAsOfOnThreeTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		for _, name := range []string{"a", "b", "c"} {
			r.put("d/"+name, 500)
		}
		r.collectAs("d", collection.Snapshot)
		one := r.chain(1)
		all := []taken{one.take()}
		r.write("d/b", noise("b, again", 400), day)
		two, other := one.next(), r.chainOf(1, 2)
		all = append(all, two.take())
		other.finish(all[1].id, 5001)
		r.write("d/c", noise("c, again", 450), day)
		three, last := two.next(), other.next()
		all = append(all, three.take())
		last.finish(all[2].id, 5001)
		snapshot := func(n int) object { return r.folderOf("d", all[n-1].at) }
		found := func(tape string) {
			t.Helper()
			_, err := r.library.Mark(t.Context(), tape, library.OK)
			r.must(err)
		}

		// One tape of copy 2 has two of the files. The usual order decides between T003 and T102.
		r.wants("the newest one with copy 2", snapshot(3), "T003:1 T101:2", 0)
		r.lose("T002")
		r.wants("without the tape in the middle", snapshot(3), "T003:1 T101:2", 0)
		r.wants("the first one without it", snapshot(1), "T001:3", 0)
		found("T002")
		r.lose("T101")
		r.lose("T102")
		r.wants("the first one", snapshot(1), "T001:3", 0)
		r.wants("the second one", snapshot(2), "T001:2 T002:1", 0)
		r.wants("the newest one", snapshot(3), "T001:1 T002:1 T003:1", 0)

		id := r.queue(snapshot(3))
		r.asks(id, "T001")
		r.give(id, one.tape, "T002")
		r.give(id, two.tape, "T003")
		r.insert(three.tape)
		r.until(id, job.Done)
		r.wantBack("the newest one", "restore/"+all[2].name, all[2].tree)

		// The tape in the middle is lost while the job waits for it. The rest comes back.
		r.insert(nil)
		id = r.queue(snapshot(3))
		r.asks(id, "T001")
		r.give(id, one.tape, "T002")
		r.lose("T002")
		r.insert(three.tape)
		r.until(id, job.Done)
		r.says(id, "“restore/"+all[2].name+"/d/b” could not be restored: its tape does not count any more, and there is no other place to read it from.")
		rest := maps.Clone(all[2].tree)
		delete(rest, "d/b")
		r.wantBack("the newest one without a tape", "restore/"+all[2].name, rest)

		// It is known before, if it was lost before.
		r.wants("without the tape in the middle and copy 2", snapshot(3), "T003:1 T001:1", 1)
		r.insert(nil)
		id = r.queue(snapshot(3))
		r.asks(id, "T001")
		r.give(id, one.tape, "T003")
		r.insert(three.tape)
		r.until(id, job.Done)
		r.says(id, "“"+r.path("d/b")+"” cannot come back, because T002 is lost, and T101 is lost.", "1 file cannot come back, because no tape that can be used has it.")
		r.wantBack("the newest one without a tape from the beginning", "restore/"+all[2].name, rest)
		found("T002")

		// The next chain begins with a full copy, so one tape is enough.
		r.chain(4).take()
		r.wants("the newest one of the old chain", snapshot(3), "T004:3", 0)
	})
}

// A restore asks for no tape whose files are also on the others that it asks for.
func TestAsOfWithAsFewTapesAsPossible(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		names := func(numbers string) (list []string) {
			for _, n := range numbers {
				list = append(list, "d/"+string(n))
			}
			return list
		}
		for _, name := range names("12345") {
			r.put(name, 500)
		}
		r.collectAs("d", collection.Snapshot)
		one := r.chain(1)
		one.take()
		for _, name := range names("45") {
			r.must(os.Remove(r.path(name)))
		}
		r.put("d/6", 500)
		two, other := one.next(), r.chainOf(1, 2)
		other.finish(two.take().id, 5001) // 1, 2, 3 and 6
		for _, name := range names("4578") {
			r.put(name, 500)
		}
		// T101 has the second most, but all of that is on the other two as well.
		r.wants("the last one", r.folderOf("d", two.take().at), "T001:5 T002:3", 0)
	})
}

// If a tape is lost while a job waits for it, its files come from a tape that the job needs anyway.
func TestAsOfTakesTheTapesThatItNeedsAnyway(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/both", 500)
		r.put("d/first", 400)
		r.collectAs("d", collection.Snapshot)
		r.chain(1).take()
		r.must(os.Rename(r.path("d/first"), r.path("kept")))
		r.chain(2).take() // only with the file both
		r.must(os.Rename(r.path("kept"), r.path("d/first")))
		r.put("d/new", 600)
		s, other := r.chain(3).take(), r.chainOf(1, 2)
		other.finish(s.id, 5001, "d/first")
		r.lose("T003")
		r.wants("before", r.folderOf("d", s.at), "T001:2 T101:1", 0)
		id := r.queue(r.folderOf("d", s.at))
		r.asks(id, "T001")
		r.lose("T001")
		r.insert(other.tape)
		r.until(id, job.Done)
		if j := r.get(id); !slices.Equal(j.Tapes, []string{"T101"}) {
			t.Errorf("the job has read %v", j.Tapes)
		}
		delete(s.tree, "d/first")
		r.wantBack("what T101 has", "restore/"+s.name, s.tree)
	})
}

// A file has changed before the tape had its content. Another file had the same, and so the snapshot
// is whole, and the file has a version with it.
func TestAsOfAContentThatTheFileNeverHadOnTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.write("d/a", noise("same", 500), day)
		r.write("d/b", noise("same", 500), day.Add(time.Hour))
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		id, at := r.begin(5000)
		want := r.docs("d")
		r.write("d/b", noise("other", 600), day.Add(2*time.Hour))
		r.scan()
		c.finish(id, 5000, "d/b")
		if f, err := r.collections.File(t.Context(), r.known("d/b").ID); err != nil || len(f.Versions) != 2 || f.Versions[0].Owner != nil {
			t.Fatalf("the file has the versions %+v, %v", f.Versions, err)
		}
		r.insert(c.tape)
		for _, params := range []object{r.folderOf("d", at), {"files": r.selected("d/a", "d/b"), "as_of": at}} {
			params["to"] = r.path("back")
			if p := r.plan(params); p.Files != 2 || p.LeftOut != 0 {
				t.Errorf("the plan is %+v", p)
			}
			r.until(r.queue(params), job.Done)
			// Nobody has noted who owned the file then.
			r.must(os.Chmod(r.path("back/d/b"), 0o640))
			r.wantBack("the snapshot", "back", want)
		}
	})
}

// Back to where the files were, nothing that is there is lost unless somebody wants that.
func TestAsOfToWhereTheFilesWere(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		c, all := r.versions()
		r.insert(c.tape)
		now := r.docs("d")
		params := r.folderOf("d", all[0].at)
		params["to"] = r.nas
		r.until(r.queue(params), job.Done)
		want := maps.Clone(now)
		for name, file := range all[0].tree {
			if now[name] != "" {
				name += ".restored"
			}
			want[name] = file
		}
		if got := r.docs("d"); !maps.Equal(got, want) {
			t.Errorf("the folder has %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
		}
		params["on_conflict"] = "overwrite"
		r.until(r.queue(params), job.Done)
		maps.Copy(want, all[0].tree) // and what is newer than the snapshot stays
		if got := r.docs("d"); !maps.Equal(got, want) {
			t.Errorf("after the second restore, the folder has %v, want %v", got, want)
		}
	})
}

// Another snapshot that is taken while the job waits for its tape changes nothing, also if the
// job is for a time after both.
func TestAsOfStaysWithItsSnapshot(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		c, all := r.versions()
		params := r.folderOf("d", time.Now().Add(1000*time.Hour))
		params["to"] = r.path("back")
		id := r.queue(params)
		r.asks(id, "T001")
		r.write("d/app/main.go", noise("newest", 990), day)
		r.put("d/newest", 990)
		last := c.take()
		r.insert(c.tape)
		r.until(id, job.Done)
		r.wantBack("the snapshot of the job", "back", all[2].tree)
		r.until(r.queue(params), job.Done)
		r.wantBack("the next job", "back", last.tree)
	})
}

// A restart and a power cut at any moment: each file comes back once, as in the snapshot.
func TestInterruptedAsOf(t *testing.T) {
	t.Parallel()
	for _, moment := range []string{"listed", "hand", "ready", "named", "stored"} {
		for _, crash := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, crash %v", moment, crash), func(t *testing.T) {
				with(t, func(t *testing.T, r *rig) {
					c, all := r.versions()
					r.insert(c.tape)
					happened := make(chan func(), 1)
					r.onReached(func(ctx context.Context, m string) error {
						if m != moment || len(happened) > 0 {
							return nil
						}
						var restart func()
						if crash {
							restart = r.crash()
						}
						happened <- restart
						<-ctx.Done()
						return ctx.Err()
					})
					id := r.queue(object{"folders": []object{{"collection": "d", "path": r.path("d")}}, "as_of": all[1].at.Add(240 * time.Hour), "to": r.path("back")})
					for len(happened) == 0 {
						r.wait(50 * time.Millisecond)
					}
					r.onReached(nil)
					if restart := <-happened; crash {
						restart()
					} else {
						r.restart()
					}
					r.until(id, job.Done)
					r.wantBack("the snapshot", "back", all[2].tree)
				})
			})
		}
	}
}

// The clock of the server was an hour fast for the first snapshot. Whoever chooses one by its
// time gets that one, and not a later one with an earlier time.
func TestAsOfWithAWrongClock(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("d/a", 100)
		r.collectAs("d", collection.Snapshot)
		c := r.chain(1)
		first := c.take()
		r.put("d/b", 200)
		r.scan()
		r.wait(time.Minute) // until every file was read
		var id int64
		second := first.at.Add(-time.Hour)
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			id, err = catalog.In(t.Context(), q).Freeze("d", 6000, second)
			return err
		}))
		c.finish(id, 6000)
		for at, files := range map[time.Time]int64{first.at: 1, second: 2, time.Now(): 2} {
			if p := r.plan(r.folderOf("d", at)); p.Files != files {
				t.Errorf("as of %v, there are %d files of the snapshot of %v, want %d", at, p.Files, p.AsOf, files)
			}
		}
	})
}

// leaving is the context of a request whose user leaves at the nth time that the store looks, which it
// does before each query.
type leaving struct {
	context.Context
	left  *atomic.Int64
	leave func()
}

func (l leaving) Err() error {
	if l.left.Add(-1) == 0 {
		l.leave()
	}
	return l.Context.Err()
}

// Somebody can leave a page at any moment, and then the answer is an error.
func TestLeavesWhileItLoads(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		_, all := r.versions()
		r.write("d/app/main.go", noise("waits for a tape", 990), day) // the catalog looks for the job of such a file
		r.scan()
		var ask Request
		r.must(json.Unmarshal(r.spec(r.folderOf("d", all[0].at)).Params, &ask))
		selection := ask.Selection()
		snapshot, err := r.collections.SnapshotAt(t.Context(), selection, *ask.AsOf)
		r.must(err)
		selection.Snapshot = snapshot.ID
		for name, load := range map[string]func(context.Context) error{
			"a folder of a snapshot": func(ctx context.Context) error {
				_, err := r.collections.SelectedAsOf(ctx, selection, func(library.Tape) bool { return false }, func(a, b library.Tape) int { return 0 })
				return err
			},
			"the files of a tape": func(ctx context.Context) error {
				_, err := r.collections.TapeFiles(ctx, "T001", "", true, paging.Request{Limit: 10})
				return err
			},
		} {
			failed := 0
			for n := int64(1); ; n++ {
				ctx, cancel := context.WithCancel(t.Context())
				left := &atomic.Int64{}
				left.Store(n)
				err := load(leaving{ctx, left, cancel})
				cancel()
				if left.Load() > 0 {
					r.must(err) // nobody has left
					break
				}
				if err != nil {
					failed++
				}
			}
			if failed == 0 {
				t.Errorf("%s: no attempt has failed", name)
			}
		}
	})
}
