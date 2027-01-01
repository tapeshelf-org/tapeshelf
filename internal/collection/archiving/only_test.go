package archiving

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// asksAbout waits until a job asks whether it may add to a tape, and returns what it knows about it.
func (r *rig) asksAbout(id int64, number string) problem.OnlyCopyFacts {
	r.t.Helper()
	r.until(id, "stopped")
	p := r.problem(id)
	var facts problem.OnlyCopyFacts
	r.must(p.Facts(&facts))
	if p.Kind != problem.OnlyCopy || p.Tape != number || !strings.Contains(p.Message, number+" has ") {
		r.t.Fatalf("the problem is %+v", p)
	}
	return facts
}

// answersOnce answers a problem, and then once more, which changes nothing.
func (r *rig) answersOnce(id int64, action string) {
	r.t.Helper()
	p := r.problem(id)
	r.answer(id, action)
	for _, again := range p.Actions() {
		_, err := r.engine.Answer(r.t.Context(), p.ID, again, nil)
		if f := jobtest.Explain(err); err == nil || f.Code != fault.Conflict {
			r.t.Errorf("the second answer %s: %v", again, err)
		}
	}
}

// mayAddTo says for which tapes the library knows that a job may add to them.
func (r *rig) mayAddTo() (all []string) {
	r.t.Helper()
	for _, known := range r.tapes() {
		if known.AddingAgreedAt != nil {
			all = append(all, known.ID)
		}
	}
	return all
}

// onlyOnTape archives the item g/1 and takes it away from the NAS. Then g/2 waits, and a job begins by itself. An empty
// file is in both, so it still is on the NAS.
func onlyOnTape(t *testing.T, f func(t *testing.T, r *rig, tp *fake.Tape, id int64)) {
	t.Helper()
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.asks = true
		r.item("g/1")
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		r.until(r.queueByHand(g), "done")
		if got := r.mayAddTo(); len(got) != 0 {
			t.Errorf("nobody was asked about %v", got)
		}
		r.away("g")
		r.item("g/2")
		r.scan()
		r.wantJobs("a job by itself", "g stopped", "g done")
		f(t, r, tp, must(r.engine.List(t.Context(), nil, paging.Request{Limit: 1})).Items[0].ID)
	})
}

// The job that begins at night stops with the question before it changes the tape, and goes on after the answer. Nobody
// is asked again about this tape.
func TestTheOnlyCopyIsAddedTo(t *testing.T) {
	onlyOnTape(t, func(t *testing.T, r *rig, tp *fake.Tape, id int64) {
		before := r.print(tp)
		if facts := r.asksAbout(id, "T001"); facts.Files != 3 || facts.Bytes != 153_700 || facts.Unsure != 0 || facts.Unknown || facts.Chain {
			t.Errorf("the question says %+v", facts)
		}
		if j := r.get(id); !j.Automatic || j.HoldsDrive {
			t.Errorf("the job has not begun by itself, or keeps its drive: %+v", j)
		}
		if r.print(tp) != before {
			t.Error("the job has written to the tape before the answer")
		}
		r.answersOnce(id, problem.Continue)
		r.until(id, "done")
		r.nothingLeft("g")
		if got := fmt.Sprint(r.full("g"), r.mayAddTo()); got != "T001 open[T001]" {
			t.Errorf("the tapes are %s", got)
		}
		r.item("g/3")
		r.scan()
		r.until(must(r.engine.List(t.Context(), nil, paging.Request{Limit: 1})).Items[0].ID, "done")
		r.wantJobs("the next one asks nothing", "g done", "g done", "g done")
		r.nothingLeft("g")
	})
}

// With the other answer, the tape is closed as it is, and the same job goes on with the next volume.
func TestABlankTapeInPlaceOfTheOnlyCopy(t *testing.T) {
	onlyOnTape(t, func(t *testing.T, r *rig, tp *fake.Tape, id int64) {
		before := r.print(tp)
		r.asksAbout(id, "T001")
		r.answersOnce(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		if r.print(tp) != before {
			t.Error("the job has written to the tape")
		}
		r.insertFor(id, r.blank())
		r.until(id, "done")
		r.nothingLeft("g")
		r.described("g")
		if got := fmt.Sprint(r.full("g"), r.mayAddTo()); got != "T001 full, T002 open[]" {
			t.Errorf("the tapes are %s", got)
		}
		if log := r.lines(id); !strings.Contains(log, "T001 gets nothing more, because it has files that exist nowhere else and you have chosen a blank tape. The job goes on with the next volume.") {
			t.Errorf("the log is\n%s", log)
		}
	})
}

// A cancelled job has changed nothing, and its question cannot be answered any more. The next job asks the same.
func TestTheQuestionAboutTheOnlyCopyIsCancelled(t *testing.T) {
	onlyOnTape(t, func(t *testing.T, r *rig, tp *fake.Tape, id int64) {
		before := r.print(tp)
		r.asksAbout(id, "T001")
		p := r.problem(id)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		for _, action := range p.Actions() {
			if _, err := r.engine.Answer(t.Context(), p.ID, action, nil); err == nil || jobtest.Explain(err).Code != fault.Conflict {
				t.Errorf("the answer %s after the cancel: %v", action, err)
			}
		}
		if got := fmt.Sprint(r.full("g"), r.mayAddTo()); got != "T001 open[]" || r.print(tp) != before {
			t.Errorf("the tapes are %s, or the files on T001 are others", got)
		}
		r.asksAbout(r.queueByHand("g"), "T001")
	})
}

// An old version is only on the tape of its chain. The owner decides once, and every night goes on without him.
func TestTheChainIsTheOnlyCopy(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.asks = true
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		want := []map[string]string{r.takes()}
		r.put("docs/two", 2000)
		want = append(want, r.takes()) // everything is still on the NAS

		r.replace("docs/one/a", 900, false)
		now := r.onNAS()
		id := r.queueSnapshot()
		if facts := r.asksAbout(id, "T001"); facts.Files != 1 || facts.Bytes != 700 || !facts.Chain {
			t.Errorf("the question says %+v", facts)
		}
		r.answersOnce(id, problem.Continue)
		r.until(id, "done")
		want = append(want, now)
		r.replace("docs/one/a", 1000, false)
		want = append(want, r.takes())
		r.check(tp, want...)
	})
}

// With a blank tape, the chain is over and the snapshot is a full copy.
func TestABlankTapeInPlaceOfTheChain(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.asks = true
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		first, second := r.blank(), r.blank()
		r.insert(first)
		one := r.takes()
		r.replace("docs/one/a", 900, false)
		two, before := r.onNAS(), r.print(first)
		id := r.queueSnapshot()
		r.asksAbout(id, "T001")
		r.answersOnce(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.insertFor(id, second)
		r.until(id, "done")
		r.replace("docs/one/a", 1000, false)
		three := r.onNAS()
		id = r.queueSnapshot() // and the next one goes on with the new chain, after its own question
		r.asksAbout(id, "T002")
		r.answer(id, problem.Continue)
		r.until(id, "done")
		if r.print(first) != before {
			t.Error("the job has written to the old chain")
		}
		r.check(first, one)
		r.check(second, two, three)
		if all := r.snapshots(); len(all) != 3 || all[1].Volume != 2 || !all[1].Full || all[2].Full {
			t.Errorf("the catalog has %+v", all)
		}
		if got := r.full("docs"); got != "T001 full, T002 open" {
			t.Errorf("the tapes are %s", got)
		}
	})
}

// The second chain has everything that the first one has, so nobody is asked about either, until one of them is not
// relied on.
func TestNobodyIsAskedAboutTwoChains(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.asks = true
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.takes()
		r.copies(two)
		r.replace("docs/one/a", 900, false)
		r.insert(one)
		r.takes() // the old version is also on T101
		r.insert(two)
		r.copies(two)
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect("T101") }))
		r.replace("docs/one/a", 1000, false)
		r.insert(one)
		if facts := r.asksAbout(r.queueSnapshot(), "T001"); facts.Files != 2 || facts.Unsure != 2 {
			t.Errorf("the question says %+v", facts)
		}
	})
}

// The second copy of a snapshot asks about the tape of its own chain.
func TestTheSecondChainIsTheOnlyCopy(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.asks = true
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two := r.blank(), r.blank()
		r.insert(one)
		r.takes()
		r.copies(two)
		r.replace("docs/one/a", 900, false)
		r.insert(one)
		r.takes()
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect("T001") }))
		r.insert(two)
		id := r.queueCopy(2)
		if facts := r.asksAbout(id, "T101"); facts.Files != 1 || facts.Unsure != 1 || !facts.Chain {
			t.Errorf("the question says %+v", facts)
		}
		r.answersOnce(id, problem.Continue)
		r.until(id, "done")
	})
}
