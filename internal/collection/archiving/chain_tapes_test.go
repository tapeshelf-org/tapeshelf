package archiving

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// chained is docs for a collection whose chains may take so many tapes.
func (r *rig) chained(tapes int) {
	r.t.Helper()
	r.docs(collection.SnapshotChanges{ChainTapes: &tapes})
}

func (r *rig) mayTake(tapes int) {
	r.t.Helper()
	c := must(r.collections.Get(r.t.Context(), "docs"))
	must(r.collections.Update(r.t.Context(), "docs", c.Version, collection.Changes{Snapshot: &collection.SnapshotChanges{ChainTapes: &tapes}}))
}

// asOf reads a snapshot from the tapes that it needs in one copy, and from no other. It returns also
// how many those are.
func (r *rig) asOf(s catalog.Snapshot, copy int) (files map[string]string, tapes int) {
	r.t.Helper()
	files = map[string]string{}
	var has int64 // the tape of this copy with the snapshot
	content := map[int64]func(catalog.Location) string{}
	for _, known := range r.tapes() {
		i := slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == known.UUID })
		if known.UUID == "" || i < 0 {
			continue
		}
		if known.Copy == copy && slices.ContainsFunc(s.Tapes, func(on catalog.SnapshotTape) bool { return on.Tape == known.Row }) {
			has = known.Row
		}
		tp := r.shelf.Tapes()[i]
		on := must(tp.Files())
		content[known.Row] = func(l catalog.Location) string {
			at := slices.IndexFunc(on, func(f tape.File) bool { return f.Position == tape.Position{Partition: l.Partition, Block: l.Block} })
			if at < 0 {
				r.t.Fatalf("%s has nothing at %+v", known.ID, l)
			}
			return string(must(tp.ReadFile(on[at].Path))[l.Offset:][:l.Size])
		}
	}
	r.must(r.store.ReadTx(context.Background(), func(q *gen.Queries) error {
		tx := catalog.In(context.Background(), q)
		needs, err := tx.SnapshotNeeds(s.ID, has)
		if err != nil {
			return err
		}
		tapes = len(needs)
		all, err := tx.Collections()
		if err != nil {
			return err
		}
		docs := slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == "docs" })
		for folders := []string{"docs"}; len(folders) > 0; folders = folders[1:] {
			for _, e := range catalogtest.All(r.t, 1000, func(p paging.Request) (paging.Page[catalog.PastEntry], error) {
				return tx.ListAsOf(all[docs].ID, folders[0], catalog.Past{Snapshot: s.ID}, p)
			}) {
				if e.Folder != nil {
					folders = append(folders, e.Folder.Path)
					continue
				}
				for _, l := range e.File.Locations {
					if l.Readable && slices.ContainsFunc(needs, func(n catalog.SnapshotNeed) bool { return n.Tape == l.Tape }) {
						files[e.File.Path] = content[l.Tape](l)
					}
				}
			}
		}
		return nil
	}))
	return files, tapes
}

// wantAsOf compares all snapshots of a copy with what they must have, from the tapes.
func (r *rig) wantAsOf(copy int, want ...map[string]string) []catalog.Snapshot {
	r.t.Helper()
	all := r.snapshots()
	if len(all) != len(want) {
		r.t.Fatalf("there are %d snapshots, want %d", len(all), len(want))
	}
	for i, s := range all {
		if got, _ := r.asOf(s, copy); !maps.Equal(got, want[i]) {
			r.t.Errorf("snapshot %d of copy %d has %v, want %v", i+1, copy, sizes(got), sizes(want[i]))
		}
	}
	return all
}

// onNewTape takes a snapshot for which a new tape has to begin, and wants a line in the log.
func (r *rig) onNewTape(line string) map[string]string {
	r.t.Helper()
	want := r.onNAS()
	id := r.queueSnapshot()
	r.untilNext(id)
	r.insertFor(id, r.blank())
	if j := r.until(id, "done"); strings.Contains(j.Title, "snapshot, changes only") != strings.Contains(line, " of ") {
		r.t.Errorf("the title is %q, and the log has %q", j.Title, line)
	}
	if !strings.Contains(r.lines(id), line) {
		r.t.Errorf("the log does not have %q:\n%s", line, r.lines(id))
	}
	return want
}

// Every snapshot of a chain on three tapes comes back exactly, with files that have changed, moved, gone
// and come back. Each new tape gets only what the chain lacks, until the chain has all its tapes.
func TestAChainOnThreeTapes(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		r.item("docs/one")
		r.put("docs/large", 1_000_000)
		r.chained(3)
		r.insert(r.blank())
		want := []map[string]string{r.takes()}

		r.put("docs/gone", 300_000)
		r.must(os.Remove(r.path("docs/one/b")))
		r.must(os.Rename(r.path("docs/large"), r.path("docs/moved")))
		want = append(want, r.takes())

		r.replace("docs/one/a", 900, false)
		r.put("docs/second", 700_000)
		want = append(want, r.onNewTape("T001 has no room for the snapshot any more, so the chain goes on on a new tape with the changes (2 of 3)."))

		r.write("docs/one/b", []byte(want[0]["docs/one/b"])) // the first tape has it
		r.write("docs/one/a", []byte(want[0]["docs/one/a"]))
		r.must(os.Remove(r.path("docs/gone")))
		r.put("docs/small", 40_000)
		want = append(want, r.takes())

		r.write("docs/back", []byte(want[1]["docs/gone"]))
		r.put("docs/third", 1_500_000)
		want = append(want, r.onNewTape("T002 has no room for the snapshot any more, so the chain goes on on a new tape with the changes (3 of 3)."))
		all := r.wantAsOf(1, want...)
		for i, most := range []int64{0, 310_000, 710_000, 50_000, 1_510_000} {
			if s := all[i]; i > 0 && (s.Full || s.Bytes > most || s.Bytes < most*9/10-10_000) {
				t.Errorf("snapshot %d is %+v, want about %d bytes and no full copy", i+1, s, most)
			}
		}
		if _, tapes := r.asOf(all[4], 1); tapes != 3 {
			t.Errorf("the last snapshot needs %d tapes, want 3", tapes)
		}
		if counts(all[4]) != [5]int64{9, 2, 0, 0, 0} || counts(all[3]) != [5]int64{7, 2, 1, 1, 0} {
			t.Errorf("the catalog has %+v", all)
		}

		r.compare("docs") // no file is there twice

		// All three are taken.
		for _, name := range []string{"docs/second", "docs/third", "docs/back"} {
			r.must(os.Remove(r.path(name)))
		}
		r.put("docs/fourth", 450_000)
		want = append(want, r.onNewTape("T003 has no room for the snapshot any more. The chain has its 3 tapes, so a full copy begins on a new tape."))
		all = r.wantAsOf(1, want...)
		if _, tapes := r.asOf(all[5], 1); tapes != 1 || !all[5].Full || all[5].Volume != 4 {
			t.Errorf("the next chain begins with %+v on %d tapes", all[5], tapes)
		}
		if got := r.full("docs"); got != "T001 full, T002 full, T003 full, T004 open" {
			t.Errorf("the tapes are %s", got)
		}
		r.described("docs")
		r.checkAll(1, want...)
		r.losesOne(1, all[:5], want[:5], "T001", "T002", "T003")
	})
}

// losesOne marks each tape of a chain as lost, one after the other, and reads from the others what is left of the
// snapshots. The plan for the tape has to say the same. Afterwards everything is there again.
func (r *rig) losesOne(copy int, chain []catalog.Snapshot, want []map[string]string, tapes ...string) {
	r.t.Helper()
	for _, lost := range tapes {
		must(r.library.Mark(r.t.Context(), lost, library.Lost))
		c := must(r.library.Recovery(r.t.Context(), lost)).Snapshots.Chain
		if len(c.Tapes) != len(tapes) || len(c.Snapshots) != len(chain) {
			r.t.Fatalf("without %s, the plan has %+v", lost, c)
		}
		lacking := 0
		for i, s := range chain {
			got, _ := r.asOf(s, copy)
			for name, content := range got {
				if want[i][name] != content {
					r.t.Errorf("without %s, %s of snapshot %d comes back with another content", lost, name, i+1)
				}
			}
			lacks, plan := len(want[i])-len(got), c.Snapshots[i]
			if int(plan.Lacks) != lacks || int(plan.Files) != len(want[i]) || plan.Gone() != (len(got) == 0) {
				r.t.Errorf("without %s, snapshot %d lacks %d of %d files, and the plan says %+v", lost, i+1, lacks, len(want[i]), plan)
			}
			lacking += lacks
		}
		if lacking == 0 {
			r.t.Errorf("without %s, nothing is missing", lost)
		}
		must(r.library.Mark(r.t.Context(), lost, library.OK))
	}
	for i, s := range chain {
		if got, _ := r.asOf(s, copy); !maps.Equal(got, want[i]) {
			r.t.Errorf("after all tapes were found, snapshot %d has %v, want %v", i+1, sizes(got), sizes(want[i]))
		}
	}
}

// A tape that ends early keeps what it has got if the chain may go on, and the next one has only the rest.
// On a damaged tape nobody can rely, so the chain is over.
func TestTapeEndsInAChain(t *testing.T) {
	t.Parallel()
	for _, how := range cases([]string{"full", "full without warning", "damaged"}, "full", "damaged") {
		t.Run(how, func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("docs/one")
				r.chained(2)
				tp := r.blank()
				r.insert(tp)
				want := []map[string]string{r.takes()}
				r.put("docs/one/new", 70_000)
				r.put("docs/two/new", 300_000)
				r.put("docs/zwei/new", 300_000)
				r.must(endings(tp)[how](750_000))
				id := r.queueSnapshot()
				if how == "full" { // a real tape has some room left behind its early end, which is enough for a description
					r.until(id, job.StepVerify)
					r.must(tp.EndAt(5_000_000))
				}
				r.untilNext(id)
				r.wantAsOf(1, want...)
				r.check(tp, want...)
				want = append(want, r.onNAS())
				r.insertFor(id, r.blank())
				r.finish(id)
				second := r.wantAsOf(1, want...)[1]
				_, tapes := r.asOf(second, 1)
				if damaged := how == "damaged"; second.Volume != 2 || second.Full != damaged || (tapes == 1) != damaged {
					t.Errorf("the second one is %+v on %d tapes\n%s", second, tapes, r.lines(id))
				}
				if next := r.chainTape(2, 1); how == "full" && next.Usage.Used() > 500_000 {
					t.Errorf("the second tape has got everything: %+v", next.Usage)
				}
				if how == "full" && (second.Bytes < 670_000 || second.Bytes > 760_000) {
					t.Errorf("%d bytes were written for it", second.Bytes)
				}
				r.checkAll(1, want...)
				folder, err := ontape.Open(t.Context(), shelved{tp})
				r.must(err)
				if want := how == "full"; folder.Chain.Unfinished != want { // the others have no new description
					t.Errorf("the first tape says that a snapshot is unfinished: %t", folder.Chain.Unfinished)
				}
				if how != "damaged" { // the next one has everything once more
					r.compare("docs")
				}
			})
		})
	}
}

// halfway has a snapshot of which T001 has got a part before it was full, and the job that waits for the
// next tape. rest is about how much is missing.
func (r *rig) halfway(tapes int) (id int64, want []map[string]string) {
	r.t.Helper()
	r.item("docs/one")
	r.chained(tapes)
	tp := r.blank()
	r.insert(tp)
	want = append(want, r.takes())
	r.put("docs/a/new", 300_000)
	r.put("docs/b/new", 300_000)
	r.must(tp.EndAt(600_000))
	id = r.queueSnapshot()
	r.untilNext(id)
	return id, append(want, r.onNAS())
}

// Between the two tapes of a snapshot and on the second one, nothing is lost by an interruption, and there
// is no snapshot before all of it was read back.
func TestInterruptedBetweenTwoTapes(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"restart", "power cut", "stop", "cancel"} {
		t.Run(how, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				id, want := r.halfway(2)
				asked := r.get(id)
				interrupt := func(step string) {
					t.Helper()
					r.wantAsOf(1, want[0])
					switch how {
					case "restart":
						r.stop()
						r.start(r.store)
					case "power cut":
						r.start(r.cutPower())
						if step == "" {
							break // nothing was moving
						}
						if j := r.follow(id, func(j *job.Job) bool { return j.State == job.Stopped || j.State == job.Running || j.State.Finished() }); j.State == job.Stopped {
							r.answer(id, problem.Continue)
						}
					case "stop":
						must(r.engine.Pause(t.Context(), id))
						r.until(id, "paused")
						r.wantAsOf(1, want[0])
						must(r.engine.Resume(t.Context(), id))
					case "cancel":
						must(r.engine.Cancel(t.Context(), id))
						r.until(id, "cancelled")
						r.wantAsOf(1, want[0])
						id = r.queueSnapshot()
					}
				}
				interrupt("")
				r.untilNext(id)
				if j := r.get(id); !slices.Equal(j.Tapes[len(j.Tapes)-1:], []string{"T002"}) || how != "cancel" && !slices.Equal(j.Tapes, asked.Tapes) {
					t.Errorf("the job asks for %v, before it was %v", j.Tapes, asked.Tapes)
				}
				next := r.blank()
				r.insertFor(id, next)
				for _, step := range []string{job.StepWrite, job.StepVerify, job.StepFinalize} {
					if how == "cancel" && step == job.StepWrite || how == "stop" && step == job.StepFinalize {
						continue // the job begins anew, or is done before it stops
					}
					r.until(id, step)
					if step == job.StepFinalize && r.get(id).State.Finished() {
						break
					}
					interrupt(step)
				}
				r.finish(id)
				second := r.wantAsOf(1, want...)[1]
				if _, tapes := r.asOf(second, 1); tapes != 2 || second.Full || second.Volume != 2 {
					t.Errorf("the second one is %+v on %d tapes", second, tapes)
				}
				if files := must(next.Files()); slices.ContainsFunc(files, func(f tape.File) bool { return strings.HasPrefix(f.Path, "docs/a") }) {
					t.Errorf("the second tape has what the first one has: %+v", files)
				}
				if len(r.tapes()) != 2 {
					t.Errorf("the tapes are %+v", r.tapes())
				}
				r.compare("docs")
				r.described("docs", "T001") // which had no room for a new manifest
				if how == "restart" {
					r.checkAll(1, want...) // the second tape says where everything on the first one is all the same
				}
			})
		})
	}
}

// refuseToWrite lets the step fail that writes the files, after the tape was formatted.
func (r *rig) refuseToWrite(id int64) {
	r.t.Helper()
	r.drive.set(func() {
		r.drive.mountError = func(tape.MountMode) error {
			if j, err := r.engine.Get(context.Background(), id); err != nil || current(j).Name != job.StepWrite {
				return err
			}
			return tape.ErrMedia
		}
	})
}

// Somebody marks the first tape as lost while the second one gets the rest. The snapshot would lack what
// only the first one had, so it goes as a whole on a new tape. Nothing of the lost one counts.
func TestAChainEndsWhileTheJobWrites(t *testing.T) {
	t.Parallel()
	lose := func(r *rig) {
		r.t.Helper()
		r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error { return must(r.library.In(r.t.Context(), q)).Lose("T001") }))
	}
	for _, at := range []string{"waiting", "formatted", "written"} {
		t.Run(at, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				id, want := r.halfway(3)
				switch at {
				case "waiting":
					lose(r)
					r.insertFor(id, r.blank())
				case "formatted":
					r.refuseToWrite(id)
					r.insertFor(id, r.blank())
					r.until(id, "stopped")
					if len(r.tapes()) != 2 {
						t.Fatalf("the tapes are %+v", r.tapes())
					}
					lose(r)
					r.readsAgain()
					r.answer(id, problem.Retry)
				case "written":
					r.insertFor(id, r.blank())
					r.until(id, job.StepVerify)
					lose(r)
				}
				r.finish(id)
				second := r.snapshots()[1]
				got, tapes := r.asOf(second, 1)
				if !maps.Equal(got, want[1]) || tapes != 1 || !second.Full || second.LeftOut > 0 || second.Bytes > 800_000 {
					t.Errorf("the second one is %+v on %d tapes with %v\n%s", second, tapes, sizes(got), r.lines(id))
				}
				if count := map[bool]int{true: 3, false: 2}[at == "written"]; len(r.tapes()) != count {
					t.Errorf("the tapes are %+v, want %d", r.tapes(), count)
				}
			})
		})
	}
}

// The second tape is taken out before it was read back. Nobody sees the snapshot until it is back.
func TestSecondTapeIsAway(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		id, want := r.halfway(2)
		next := r.blank()
		r.insertFor(id, next)
		r.until(id, job.StepVerify)
		r.stop()
		r.insert(nil)
		r.start(r.store)
		r.until(id, "waiting")
		r.wantAsOf(1, want[0])
		r.insert(next)
		r.until(id, "done")
		r.wantAsOf(1, want...)
	})
}

// A new tape is not taken for a snapshot that would be like the one before. As soon as something is
// different it is, also if no file has to be written.
func TestNoNewTapeForNothing(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		id, want := r.halfway(2)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		for _, name := range []string{"docs/a", "docs/b"} {
			r.must(os.RemoveAll(r.path(name)))
		}
		id = r.queueSnapshot()
		r.until(id, "done")
		if len(r.tapes()) != 1 || !strings.Contains(r.lines(id), "Nothing has changed since the last snapshot") {
			t.Errorf("the tapes are %+v, and the log\n%s", r.tapes(), r.lines(id))
		}
		r.wantAsOf(1, want[0])

		r.must(os.Remove(r.path("docs/one/b")))
		want[1] = r.onNewTape("(2 of 2)")
		if all := r.wantAsOf(1, want...); all[1].Bytes != 0 || all[1].Deleted != 1 || all[1].Volume != 2 {
			t.Errorf("the second one is %+v", all[1])
		}
	})
}

// A job that was cancelled at the very end has put everything on the tape. The next one has nothing to
// write, and takes the snapshot all the same.
func TestEverythingIsThereAlready(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		r.put("docs/a", 200_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		id := r.queueSnapshot()
		r.until(id, job.StepFinalize)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		r.wantAsOf(1)
		want := r.takes()
		if all := r.wantAsOf(1, want); !all[0].Full {
			t.Errorf("the snapshot is %+v", all[0])
		}
		r.check(tp, want)
	})
}

// Copy 2 has smaller tapes. It goes to its own second one and later begins another chain, while copy 1
// is still on its first. Each of them alone has every snapshot.
func TestChainsOfOtherLengths(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.put("docs/large", 800_000)
		r.chained(2)
		r.keeps(2)
		large := must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 10 * capacity}))
		r.insert(large)
		want := []map[string]string{r.takes()}
		second := r.blank()
		r.copies(second)
		for i, size := range []int{700_000, 900_000, 1_050_000} {
			r.insert(large)
			r.replace("docs/one/a", 900+i, false)
			if i == 2 {
				r.must(os.Remove(r.path("docs/large")))
			}
			r.put("docs/new", size)
			want = append(want, r.takes())
			next := second
			if i > 0 {
				next = r.blank()
			}
			r.insert(large)
			id := r.queueCopy(2)
			r.insertFor2(id, second, next)
			r.until(id, "done")
			second = next
		}
		r.wantAsOf(1, want...)
		all := r.wantAsOf(2, want...)
		var on []string
		for _, s := range all {
			on = append(on, r.tapeIDs(s))
		}
		if got := strings.Join(on, ", "); got != "T001 T101, T001 T101, T001 T002, T001 T003" {
			t.Errorf("the snapshots are on %s", got)
		}
		if _, tapes := r.asOf(all[2], 2); tapes != 2 || all[2].Tapes[1].Full || !all[3].Tapes[1].Full || all[2].Tapes[1].Bytes > 950_000 {
			t.Errorf("the third one needs %d tapes of copy 2, and the catalog has %+v", tapes, all)
		}
		if due := r.due(); len(due) > 0 {
			t.Errorf("%+v is missing", due)
		}
	})
}

// insertFor2 inserts the tape for which a job of copy 2 waits: its last one, or a blank one.
func (r *rig) insertFor2(id int64, last, blank *fake.Tape) {
	r.t.Helper()
	j := r.follow(id, func(j *job.Job) bool { return j.State == job.Waiting || j.State.Finished() })
	if j.State == job.Waiting && j.Wait.Reason == job.ReasonBlankTape {
		r.insertFor(id, blank)
		return
	}
	r.insert(last)
	if last != blank { // it turns out that it has no room
		r.follow(id, func(j *job.Job) bool { return asksForBlank(j) || j.State.Finished() })
		r.insertFor(id, blank)
	}
}

func (r *rig) tapeIDs(s catalog.Snapshot) string {
	r.t.Helper()
	var ids []string
	for _, on := range s.Tapes {
		for _, known := range r.tapes() {
			if known.Row == on.Tape {
				ids = append(ids, known.ID)
			}
		}
	}
	return strings.Join(ids, " ")
}

// A check could not read a file on the first tape. The chain lacks it from then on, so the second tape
// gets it again, although it has not changed.
func TestAChainWritesAgainWhatCannotBeRead(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		r.put("docs/a", 700_000)
		r.put("docs/b", 200_000)
		r.chained(2)
		first := r.blank()
		r.insert(first)
		r.takes()
		row := r.tapes()[0].Row
		i := slices.IndexFunc(r.entries(row), func(e catalog.TapeEntry) bool { return e.File.Path == "docs/b" })
		bad := r.entries(row)[i].Location.TapeFile
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).Checked(bad, []int64{0}, true) }))
		r.put("docs/c", 900_000)
		want := r.onNewTape("(2 of 2)")
		all := r.snapshots()
		got, _ := r.asOf(all[1], 1)
		if !maps.Equal(got, want) || all[1].Full || all[1].Bytes < 1_100_000 || all[1].Bytes > 1_150_000 {
			t.Errorf("the second one has %v, and is %+v", sizes(got), all[1])
		}
	})
}

// With the mode full, a new tape goes on only for the rest of a snapshot that has begun on the one before.
func TestFullCopyOnTwoTapes(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		full, two := collection.SnapshotFull, 2
		for _, name := range []string{"a", "b", "c"} {
			r.put("docs/"+name+"/file", 300_000)
		}
		r.docs(collection.SnapshotChanges{Mode: &full, ChainTapes: &two})
		tp := r.blank()
		r.must(tp.EndAt(800_000))
		r.insert(tp)
		want := []map[string]string{r.onNAS()}
		r.finish(r.queueSnapshot())
		if all := r.wantAsOf(1, want...); !all[0].Full || all[0].Volume != 2 || all[0].Bytes < 900_000 || all[0].Bytes > 1_000_000 {
			t.Errorf("the first one is %+v", all[0])
		}
		want = append(want, r.takes())                            // all of it is there twice then, and the first one goes on to name two tapes
		all := must(r.collections.Snapshots(t.Context(), "docs")) // the newest first
		if got, tapes := r.asOf(all[0], 1); !maps.Equal(got, want[1]) || !all[0].Full || all[0].Bytes < 900_000 || tapes != 1 {
			t.Errorf("the second one needs %d tapes: %+v", tapes, all[0])
		}
	})
}

// The number of tapes is lowered while the next one is formatted. It begins a chain then.
func TestFewerTapesWhileTheJobWaits(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		id, want := r.halfway(2)
		r.refuseToWrite(id)
		r.insertFor(id, r.blank())
		r.until(id, "stopped")
		r.mayTake(1)
		r.readsAgain()
		r.answer(id, problem.Retry)
		r.until(id, "done")
		all := r.wantAsOf(1, want...)
		if _, tapes := r.asOf(all[1], 1); tapes != 1 || !all[1].Full || len(r.tapes()) != 2 {
			t.Errorf("the second one needs %d tapes: %+v", tapes, all[1])
		}
	})
}

// While the job is paused, something else takes the room on the tape. What the job has got there stays, and
// the next tape of the chain gets the rest.
func TestLessRoomAfterAPauseInAChain(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		r.put("docs/one/a", 100_000)
		r.chained(2)
		tp := r.blank()
		r.insert(tp)
		want := []map[string]string{r.takes()}
		for _, name := range []string{"b", "c", "d"} {
			r.put("docs/"+name+"/new", 300_000)
		}
		want = append(want, r.onNAS())
		id := r.queueSnapshot()
		r.until(id, job.StepWrite)
		r.wait(20 * time.Second)
		must(r.engine.Pause(t.Context(), id))
		r.until(id, "paused")
		r.stop()
		r.change(tp, func(v tape.Volume) error { return create(v, "something else", strings.Repeat("x", 900_000)) })
		r.insert(tp)
		r.start(r.store)
		must(r.engine.Resume(t.Context(), id))
		r.untilNext(id)
		r.wantAsOf(1, want[0])
		r.insertFor(id, r.blank())
		r.until(id, "done")
		second := r.wantAsOf(1, want...)[1]
		if _, tapes := r.asOf(second, 1); tapes != 2 || second.Full || !strings.Contains(r.lines(id), "T001 has no room for all of the snapshot. What is there stays") {
			t.Errorf("the second one is %+v on %d tapes\n%s", second, tapes, r.lines(id))
		}
		r.compare("docs")
	})
}

// Only the last tape of the first chain is left in the drive for the next snapshot while a job for copy 2
// waits, because none goes on an earlier one any more.
func TestEarlierTapeOfTheFirstChainIsNotKept(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		id, _ := r.halfway(2)
		tapes := []*fake.Tape{r.shelf.Tapes()[0], r.blank()}
		r.insertFor(id, tapes[1])
		r.until(id, "done")
		r.keeps(2)
		r.takes()
		for i, stays := range []bool{false, true} {
			r.insert(tapes[i])
			id := r.queueCopy(2)
			j := r.follow(id, asksForBlank)
			if got := strings.Contains(current(j).Detail, "has not ejected T002"); got != stays || strings.Contains(current(j).Detail, "has not ejected T001") {
				t.Errorf("with T00%d in the drive, the job says %q", i+1, current(j).Detail)
			}
			must(r.engine.Cancel(t.Context(), id))
			r.until(id, "cancelled")
		}
	})
}

// One tape after the other ends early. The job does not go on when the chain that it has begun has all its
// tapes, or when a new one has got nothing.
func TestAChainDoesNotUseUpTapes(t *testing.T) {
	t.Parallel()
	for tapes, second := range map[int]int64{2: 500_000, 3: 100_000} {
		with(t, 1000, func(t *testing.T, r *rig) {
			for _, name := range []string{"a", "b", "c"} {
				r.put("docs/"+name+"/file", 300_000)
			}
			r.chained(tapes)
			one, two := r.blank(), r.blank()
			r.must(errors.Join(one.EndAt(500_000), two.EndAt(second)))
			r.insert(one)
			id := r.queueSnapshot()
			r.untilNext(id)
			r.insertFor(id, two)
			r.until(id, "failed")
			if len(r.tapes()) != 2 || len(r.snapshots()) != 0 || !strings.Contains(r.lines(id), "T002 is new and has no room for a whole snapshot of docs") {
				t.Errorf("with %d tapes, there are %+v, and the log\n%s", tapes, r.tapes(), r.lines(id))
			}
			r.compare("docs")
		})
	}
}

// One of two files is wrong on a new tape that has no room for a second try. The next tape of the chain gets
// it. If the chain may have only one tape, the job does not take another for a full copy.
func TestWrongOnANewTapeOfAChain(t *testing.T) {
	t.Parallel()
	for _, tapes := range []int{1, 2} {
		with(t, 20, func(t *testing.T, r *rig) {
			r.put("docs/a", 900_000)
			r.put("docs/b", 800_000)
			r.chained(tapes)
			tp := r.blank()
			r.insert(tp)
			want := r.onNAS()
			id := r.queueSnapshot()
			r.until(id, job.StepVerify)
			r.must(tp.Corrupt("docs/b", 700_000))
			if tapes == 1 {
				r.until(id, "failed")
				r.wantAsOf(1)
				return
			}
			r.finish(id)
			if all := r.wantAsOf(1, want); !all[0].Full || all[0].Volume != 2 || all[0].Bytes != 1_700_000 {
				t.Errorf("the snapshot is %+v", all[0])
			}
			r.compare("docs")
		})
	}
}
