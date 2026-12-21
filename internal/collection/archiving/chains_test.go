package archiving

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// keeps changes how many copies the collection docs has.
func (r *rig) keeps(copies int) {
	r.t.Helper()
	c := must(r.collections.Get(r.t.Context(), "docs"))
	must(r.collections.Update(r.t.Context(), "docs", c.Version, collection.Changes{Copies: &copies}))
}

func (r *rig) queueCopy(copy int) int64 {
	r.t.Helper()
	return must(r.engine.Queue(r.t.Context(), SnapshotCopySpec("docs", copy))).ID
}

// copies writes the newest snapshot to copy 2. tp is the tape in the drive then, or the blank one
// that the job gets.
func (r *rig) copies(tp *fake.Tape) int64 {
	r.t.Helper()
	r.insert(tp)
	id := r.queueCopy(2)
	if j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped || j.State == job.Waiting }); j.State != job.Done {
		r.t.Fatalf("the job is %s\n%s", summary(j), r.lines(id))
	}
	return id
}

// due returns why copies of the newest snapshot are missing.
func (r *rig) due() (all []collection.ChainDue) {
	r.t.Helper()
	tapes := r.kind.tapes()
	return must(r.collections.ChainsDue(r.t.Context(), tapes))
}

func (r *rig) wantDue(want collection.WhyNot) collection.ChainDue {
	r.t.Helper()
	all := r.due()
	if len(all) != 1 || all[0].Reason != want || all[0].Copy != 2 {
		r.t.Fatalf("missing is %+v, want copy 2 because of %q", all, want)
	}
	return all[0]
}

// chainTape returns the tape with a volume of a chain.
func (r *rig) chainTape(volume, copy int) library.Tape {
	r.t.Helper()
	all := r.tapes()
	i := slices.IndexFunc(all, func(t library.Tape) bool { return t.Volume == volume && t.Copy == copy })
	if i < 0 {
		r.t.Fatalf("there is no copy %d of volume %d in %+v", copy, volume, all)
	}
	return all[i]
}

// Each chain alone has every snapshot, with the same files, and only the changes after the first.
func TestTwoChains(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.put("docs/plan.txt", 60_000)
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		var want []map[string]string
		for i := range 3 {
			r.insert(one)
			want = append(want, r.takes())
			r.wantDue(collection.NotYet)
			r.copies(two)
			if due := r.due(); len(due) > 0 {
				t.Errorf("after both writes, %+v is missing", due)
			}
			r.replace("docs/one/a", 800+i, false)
			r.put("docs/new", 1000*(i+1))
		}
		r.check(one, want...)
		r.check(two, want...)
		r.described("docs")

		all := r.snapshots()
		if len(all) != 3 {
			t.Fatalf("the catalog has %+v", all)
		}
		for i, s := range all {
			if len(s.Tapes) != 2 || s.Tapes[0].Full != (i == 0) || s.Tapes[1].Full != (i == 0) || s.Tapes[0].Lacks+s.Tapes[1].Lacks != 0 || s.Tapes[1].Bytes != s.Tapes[0].Bytes {
				t.Errorf("snapshot %d is on %+v", i+1, s.Tapes)
			}
		}
		if second := r.chainTape(1, 2); second.ID != "T101" || second.Full || len(r.tapes()) != 2 {
			t.Errorf("the tapes are %+v", r.tapes())
		}
	})
}

// Files change between the two writes. The snapshot is what the first one has, and the second tape
// says what it lacks. Nothing that came later gets into it.
func TestFilesChangeBetweenTheWrites(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.item("docs/two")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()

		old, err := os.ReadFile(r.path("docs/one/b"))
		r.must(err)
		r.replace("docs/one/a", 900, false)
		r.must(os.Remove(r.path("docs/one/b")))
		r.put("docs/later", 500)
		id := r.copies(two)
		lacking := map[string]string{}
		for name, content := range first {
			if name != "docs/one/a" && name != "docs/one/b" {
				lacking[name] = content
			}
		}
		r.check(one, first)
		r.check(two, lacking)
		s := r.snapshots()[0]
		if s.Files != 8 || s.LeftOut != 0 || s.Tapes[0].Lacks != 0 || s.Tapes[1].Lacks != 2 {
			t.Errorf("the catalog has %+v", s)
		}
		if text := r.lines(id) + summary(r.get(id)); !strings.Contains(text, "docs/one/a") || !strings.Contains(text, "does not have 2 files") {
			t.Errorf("the job says %s", text)
		}

		// The next one is whole on both. One of the lost files is back as it was, so it also
		// belongs to the first snapshot on that tape.
		r.write("docs/one/b", old)
		r.insert(one)
		second := r.takes()
		r.copies(two)
		lacking["docs/one/b"] = string(old)
		r.check(one, first, second)
		r.check(two, lacking, second)
		all := r.snapshots()
		if all[0].Tapes[1].Lacks != 1 || all[1].Tapes[1].Lacks != 0 || all[1].Tapes[1].Full {
			t.Errorf("the catalog has %+v", all)
		}
		r.described("docs")
	})
}

// A second copy that somebody asks for later begins with the next snapshot, whole. What there was
// before stays on one tape.
func TestSecondChainLater(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		if _, err := r.engine.Queue(t.Context(), SnapshotCopySpec("docs", 2)); err == nil || !strings.Contains(err.Error(), "keeps 1 of each snapshot") {
			t.Errorf("with one copy: %v", err)
		}
		r.keeps(2)
		if due := r.due(); len(due) != 0 {
			t.Errorf("the choice alone writes %+v", due)
		}
		r.replace("docs/one/a", 900, false)
		second := r.takes()
		r.copies(two)
		r.check(one, first, second)
		r.check(two, second)
		all := r.snapshots()
		if len(all[0].Tapes) != 1 || len(all[1].Tapes) != 2 || all[1].Tapes[0].Full || !all[1].Tapes[1].Full {
			t.Errorf("the catalog has %+v", all)
		}
		if _, err := r.engine.Queue(t.Context(), SnapshotCopySpec("docs", 2)); err == nil || !strings.Contains(err.Error(), "T101 has the newest snapshot of docs already") {
			t.Errorf("once more: %v", err)
		}
		if _, err := r.engine.Queue(t.Context(), SnapshotCopySpec("docs", 3)); err == nil {
			t.Error("there is a job for a third copy that nobody wants")
		}
	})
}

// With 1 copy again, the second tape keeps what it has and gets no more: neither the snapshot that
// was taken with two copies, nor the next one.
func TestBackToOneCopy(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		r.copies(two)
		r.put("docs/new", 1000)
		r.insert(one)
		second := r.takes()
		r.wantDue(collection.NotYet)

		r.keeps(1)
		none := func(when string) {
			t.Helper()
			if due := r.due(); len(due) != 0 {
				t.Errorf("%s, %+v is missing", when, due)
			}
			r.must(r.kind.AddSnapshotCopies(t.Context(), r.engine))
			for _, j := range must(r.engine.List(t.Context(), nil, paging.Request{Limit: 100})).Items {
				if j.Kind == SnapshotCopyName && !j.State.Finished() {
					t.Errorf("%s, there is the job %s", when, summary(&j))
				}
			}
		}
		none("with one copy")
		r.put("docs/newer", 1000)
		r.insert(one)
		third := r.takes()
		none("after the next snapshot")
		if _, err := r.engine.Queue(t.Context(), SnapshotCopySpec("docs", 2)); err == nil || !strings.Contains(err.Error(), "keeps 1 of each snapshot") {
			t.Errorf("by hand: %v", err)
		}
		r.check(one, first, second, third)
		r.check(two, first)
		if second := r.chainTape(1, 2); second.ID != "T101" || second.Condition != library.OK {
			t.Errorf("the second tape is %+v", second)
		}
	})
}

// One chain needs a new tape, and the other one goes on where it is, in both directions.
func TestChainsRollOverAlone(t *testing.T) {
	t.Parallel()
	for _, small := range []int{1, 2} {
		t.Run([]string{1: "first", 2: "second"}[small], func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("docs/one")
				r.docs(collection.SnapshotChanges{})
				r.keeps(2)
				tapes := map[int]*fake.Tape{1: r.blank(), 2: r.blank()}
				r.insert(tapes[1])
				first := r.takes()
				r.copies(tapes[2])

				r.put("docs/one/new", 300_000)
				r.must(tapes[small].EndAt(400_000))
				next, second := r.blank(), r.onNAS()
				for n := 1; n <= 2; n++ {
					r.insert(tapes[n])
					id := int64(0)
					if n == 1 {
						id = r.queueSnapshot()
					} else {
						id = r.queueCopy(2)
					}
					if n == small {
						r.until(id, "waiting")
						r.insertFor(id, next)
					}
					r.until(id, "done")
				}
				r.check(tapes[small], first)
				r.check(next, second)
				r.check(tapes[3-small], first, second)
				old, begun, other := r.chainTape(1, small), r.chainTape(2, small), r.chainTape(1, 3-small)
				if !old.Full || begun.Full || other.Full {
					t.Errorf("the tapes are %+v", r.tapes())
				}

				// Both go on where they are.
				r.put("docs/one/newer", 1000)
				third := r.onNAS()
				r.insert(map[bool]*fake.Tape{true: next, false: tapes[1]}[small == 1])
				r.until(r.queueSnapshot(), "done")
				r.copies(map[bool]*fake.Tape{true: next, false: tapes[2]}[small == 2])
				r.check(next, second, third)
				r.check(tapes[3-small], first, second, third)
				if len(r.tapes()) != 3 {
					t.Errorf("the tapes are %+v", r.tapes())
				}
				r.described("docs")
			})
		})
	}
}

// The tape of the second chain is lost. The next snapshot begins a new one there, whole, and the
// first chain goes on with the changes.
func TestSecondTapeIsLost(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		r.copies(two)
		must(r.library.Mark(t.Context(), "T101", library.Lost))
		if due := r.due(); len(due) != 0 {
			t.Errorf("the loss alone writes %+v", due)
		}
		r.insert(one)
		r.put("docs/new", 1000)
		second := r.takes()
		next := r.blank()
		r.copies(next)
		r.check(one, first, second)
		r.check(next, second)
		if s := r.snapshots()[1]; s.Tapes[0].Full || !s.Tapes[1].Full {
			t.Errorf("the snapshot is on %+v", s.Tapes)
		}
	})
}

// The second write waits for its tape, and the one of the first chain stays in the drive. So the
// next snapshot needs nobody. After it, the job writes the newer one, and the older one stays on
// one tape.
func TestSecondWriteWaits(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		id := r.queueCopy(2)
		j := r.until(id, "waiting")
		if j.HoldsDrive || !j.Wait.Aside || j.Wait.Reason != job.ReasonBlankTape || !strings.HasPrefix(current(j).Detail, "This job has not ejected T001, because the next snapshot may go there too. It needs a blank LTO-5 tape.") {
			t.Errorf("the job waits for %+v: %s", j.Wait, summary(j))
		}
		r.put("docs/new", 1000)
		second := r.takes()
		r.insertFor(id, two)
		r.until(id, "done")
		r.check(one, first, second)
		r.check(two, second)
		if all := r.snapshots(); len(all) != 2 || len(all[0].Tapes) != 1 || len(all[1].Tapes) != 2 {
			t.Errorf("the catalog has %+v", all)
		}

		// The same when the chain has a tape.
		r.put("docs/newer", 1000)
		r.insert(one)
		third := r.takes()
		id = r.queueCopy(2)
		if j := r.until(id, "waiting"); j.HoldsDrive || j.Wait.Reason != job.ReasonTape || j.Wait.Tape != "T101" {
			t.Errorf("the job waits for %+v: %s", j.Wait, summary(j))
		}
		r.put("docs/newest", 1000)
		fourth := r.takes()
		r.insert(two)
		r.until(id, "done")
		r.check(one, first, second, third, fourth)
		r.check(two, second, fourth)
		r.described("docs")
	})
}

// The second job has begun to write when the next snapshot is taken. It ends with the one that it
// has begun, as far as the files are still as they were, and another one is missing then.
func TestNextSnapshotDuringSecondWrite(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for _, name := range []string{"a", "b", "c", "d"} {
			r.put("docs/"+name, 300_000)
		}
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		r.insert(two)
		id := r.queueCopy(2)
		r.until(id, "write")
		r.wait(2 * time.Second)
		must(r.engine.Pause(t.Context(), id))
		r.until(id, "paused")
		must(r.engine.Skip(t.Context(), id))

		r.replace("docs/d", 200_000, false)
		r.insert(one)
		second := r.takes()
		r.insert(two)
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "done")
		delete(first, "docs/d")
		r.check(two, first)
		r.wantDue(collection.NotYet)
		r.copies(two)
		r.check(two, first, second)
		r.described("docs")
		if all := r.snapshots(); len(all[0].Tapes) != 2 || all[0].Tapes[1].Lacks != 1 || all[0].LeftOut != 0 || all[1].Tapes[1].Lacks != 0 {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// A tape has failed its check. Its card is there until the next snapshot is on another tape, and the
// card of the other chain stays.
func TestNextSnapshotEndsTheCard(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/a", 3000)
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.takes()
		r.copies(two)
		for _, id := range []string{"T001", "T101"} {
			r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
				_, err := problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: id, Message: "It has failed."}, time.Now())
				return err
			}))
			r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.CheckFailed(id) }))
		}
		r.insert(r.blank())
		r.takes()
		open := must(problem.List(t.Context(), r.store.Read(), true, paging.Request{Limit: 10})).Items
		if len(open) != 1 || open[0].Tape != "T101" {
			t.Errorf("the open problems are %+v", open)
		}
	})
}

// The power has failed in the second write, and nobody answers. Meanwhile somebody changes what is
// an item. The next snapshot does not wait for that job.
func TestItemsChangeWhileSecondWriteRests(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for _, name := range []string{"a", "b", "c", "d"} {
			r.put("docs/"+name, 300_000)
		}
		r.put("docs/work/deep/x", 1000)
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		r.insert(two)
		id := r.queueCopy(2)
		r.until(id, "write")
		r.wait(2 * time.Second)
		r.start(r.cutPower())
		r.until(id, "stopped")

		r.put("docs/work/deep/.tapeshelf-item", 0)
		r.put("docs/work/deep/y", 2000)
		r.insert(one)
		second := r.takes()
		if other := must(r.collections.ArrangeFor(t.Context(), "docs", 0)); other != 0 {
			t.Errorf("job %d is in the way", other)
		}
		r.check(one, first, second)

		// The job goes on with the snapshot that it has begun, and has all of it.
		r.insert(two)
		r.answer(id, problem.Continue)
		r.until(id, "done")
		r.check(two, first)
		r.copies(two)
		r.check(two, first, second)
		r.described("docs")
	})
}

// Whoever cancels the second write is not asked again, until there is another snapshot.
func TestSecondWriteIsCancelled(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.queueSnapshot()
		var id int64
		for range 100 {
			r.wait(time.Minute)
			for _, j := range must(r.engine.List(t.Context(), nil, paging.Request{Limit: paging.MaxLimit})).Items {
				if j.Kind == SnapshotCopyName {
					id = j.ID
				}
			}
			if id != 0 {
				break
			}
		}
		if id == 0 {
			t.Fatal("no job comes for the second chain")
		}
		r.until(id, "waiting")
		must(r.engine.Cancel(t.Context(), id))
		r.wait(time.Hour)
		if d := r.wantDue(collection.NotCancelled); d.Job != id || !d.CanQueue() {
			t.Errorf("missing is %+v", d)
		}
		if s := r.snapshots(); len(s) != 1 || len(s[0].Tapes) != 1 || len(r.tapes()) != 1 {
			t.Errorf("the catalog has %+v and %+v", s, r.tapes())
		}
		r.copies(two)
		if due := r.due(); len(due) != 0 {
			t.Errorf("missing is %+v", due)
		}
	})
}

// The power goes away between the two writes, and in the second one.
func TestPowerCutInSecondWrite(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for _, name := range []string{"a", "b", "c", "d"} {
			r.put("docs/"+name, 300_000)
		}
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		want := r.takes()
		r.start(r.cutPower())
		r.wantDue(collection.NotYet)

		r.insert(two)
		id := r.queueCopy(2)
		for _, step := range []string{job.StepWrite, job.StepVerify, job.StepFinalize} {
			r.until(id, step)
			switch step {
			case job.StepWrite:
				r.wait(2 * time.Second)
			case job.StepFinalize: // until the tape is being described
				row := r.chainTape(1, 2).Row
				for range 1000 {
					if len(must(r.catalog.SnapshotsOnTape(t.Context(), row))) > 0 {
						break
					}
					r.wait(time.Millisecond)
				}
				if name := current(r.get(id)).Name; name != step {
					t.Fatalf("the job is at %s already", name)
				}
			}
			if s := r.snapshots(); len(s) != 1 || len(s[0].Tapes) != 1 {
				t.Errorf("at %s, the catalog has %+v", step, s)
			}
			r.start(r.cutPower())
			if s := r.snapshots(); len(s) != 1 || len(s[0].Tapes) != 1 {
				t.Errorf("after the power cut at %s, the catalog has %+v", step, s)
			}
			if j := r.follow(id, func(j *job.Job) bool { return j.State == job.Stopped || j.State == job.Running || j.State.Finished() }); j.State == job.Stopped {
				r.answer(id, problem.Continue)
			}
		}
		if r.untilNext(id).State != job.Done {
			t.Errorf("the job is %s", summary(r.get(id)))
		}
		r.check(one, want)
		r.check(two, want)
		r.described("docs")
		if s := r.snapshots(); len(s[0].Tapes) != 2 || s[0].Tapes[1].Lacks != 0 || s[0].LeftOut != 0 {
			t.Errorf("the catalog has %+v", s)
		}
	})
}

// A file changes while the second job reads it. The first chain keeps it, and the snapshot too.
func TestFileChangesInSecondWrite(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		want := r.takes()
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			if file == "docs/one/large" {
				r.replace(file, 150_000, true)
			}
			return real
		}
		r.copies(two)
		delete(want, "docs/one/large")
		r.check(two, want)
		s := r.snapshots()[0]
		if s.LeftOut != 0 || s.Files != 4 || s.Tapes[0].Lacks != 0 || s.Tapes[1].Lacks != 1 {
			t.Errorf("the catalog has %+v", s)
		}
	})
}

// Why nothing writes the second copy, from the choice of the user to the tape that is elsewhere, and
// how many blank tapes a collection with two chains needs.
func TestWhyTheSecondCopyIsMissing(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		needs := func(want int) {
			t.Helper()
			r.scan()
			if got, _, err := r.collections.TapesForWaiting(t.Context(), r.kind.tapes()); err != nil || got != want {
				t.Errorf("%d blank tapes are needed, want %d: %v", got, want, err)
			}
		}
		needs(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.takes()
		needs(0) // the missing copy is counted by itself

		r.must(r.library.SetBlankTapes(t.Context(), 0))
		if d := r.wantDue(collection.NotBlank); !d.CanQueue() || d.To != nil || d.Volume != 1 || d.From.ID != "T001" || d.Keeps != 2 {
			t.Errorf("without a blank tape: %+v", d)
		}
		r.must(r.library.SetBlankTapes(t.Context(), 1))
		r.wantDue(collection.NotYet)
		state := func(to collection.State) {
			t.Helper()
			c := must(r.collections.Get(t.Context(), "docs"))
			must(r.collections.Update(t.Context(), "docs", c.Version, collection.Changes{State: &to}))
		}
		state(collection.Stopped)
		if d := r.wantDue(collection.NotStopped); d.CanQueue() {
			t.Error("a stopped collection can be queued")
		}
		state(collection.Active)

		r.copies(two)
		needs(0)
		r.put("docs/new", 1000)
		needs(0) // both have room
		r.insert(one)
		r.takes()
		must(r.library.AddPlace(t.Context(), library.PlaceChanges{Name: new("Office")}))
		must(r.library.Arrive(t.Context(), "T101", "office"))
		if d := r.wantDue(collection.NotHere); !d.CanQueue() || d.To == nil || d.To.ID != "T101" {
			t.Errorf("with the tape elsewhere: %+v", d)
		}
		must(r.library.Arrive(t.Context(), "T101", "home"))
		r.wantDue(collection.NotYet)

		// Whatever has become of the tape, the snapshot that it has is not written again by itself.
		r.copies(two)
		must(r.library.Mark(t.Context(), "T101", library.Lost))
		if due := r.due(); len(due) != 0 {
			t.Errorf("after the loss, %+v is missing", due)
		}
		r.put("docs/newer", 1000)
		needs(1) // for a new second chain
		r.must(r.library.SetBlankTapes(t.Context(), 3))
		next := r.blank()
		r.copies(next) // somebody asks for it
		if all := r.snapshots(); len(all) != 2 || len(all[1].Tapes) != 3 {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

// The command runs once, before the first write.
func TestCommandRunsOnceForBothChains(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		command := "echo x >> " + r.path("docs/dump")
		r.docs(collection.SnapshotChanges{PreCommand: &command})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.finish(r.queueSnapshot())
		id := r.copies(two)
		if content := r.onNAS()["docs/dump"]; content != "x\n" {
			t.Errorf("the command has written %q", content)
		}
		r.check(two, r.onNAS())
		if steps := r.get(id).Steps; slices.ContainsFunc(steps, func(s job.Step) bool { return s.Name == job.StepPrepare }) {
			t.Errorf("the steps are %+v", steps)
		}
	})
}
