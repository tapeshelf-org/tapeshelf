package collection_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	registry "github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// planned has the collections films, photos, ps5 and docs, whose suggested order is docs,
// photos, ps5, films. They take 1, 2, 3 and 2 tapes.
func planned(t *testing.T) *library {
	l := newLibrary(t, "films", "photos", "ps5", "docs", "letters")
	l.create("Films", collection.Archive, "films")
	l.create("Photos", collection.Photos, "photos")
	l.create("PS5", collection.Archive, "ps5")
	l.create("Docs", collection.Snapshot, "docs")
	l.sizes("films", 1300, 1300)
	l.sizes("photos", 1300, 1300)
	l.sizes("ps5", 1300, 1300, 1300)
	l.sizes("docs", 300)
	return l
}

// sizes records that a collection has an item of each size, in GB.
func (l *library) sizes(id string, sizes ...int) {
	l.t.Helper()
	var files []any
	for i, size := range sizes {
		files = append(files, fmt.Sprintf("%s/%d/f", id, i), size)
	}
	l.find(id, files...)
}

func (l *library) first() *collection.FirstArchive {
	l.t.Helper()
	p, err := l.FirstArchive(l.t.Context(), lto5)
	l.must(err)
	return p
}

// shownPlan is such as "docs 1, photos 2, ps5 0 | later films | suggested". The numbers are
// those of the tapes.
func shownPlan(p *collection.FirstArchive) string {
	var order, later []string
	for _, r := range p.Order {
		order = append(order, fmt.Sprint(r.Collection, " ", r.Tapes))
	}
	for _, r := range p.Later {
		later = append(later, r.Collection)
	}
	result := strings.Join(order, ", ")
	if len(later) > 0 {
		result += " | later " + strings.Join(later, " ")
	}
	if p.Suggested {
		result += " | suggested"
	}
	return result
}

func (l *library) wantPlan(when, want string) {
	l.t.Helper()
	if got := shownPlan(l.first()); got != want {
		l.t.Errorf("%s: the plan is\n%s, want\n%s", when, got, want)
	}
}

// put changes the plan as somebody does who sees it now. Everything that is not in the
// order is for later.
func (l *library) put(order string) error {
	l.t.Helper()
	return l.ChangeFirstArchive(l.t.Context(), l.first().Version, strings.Fields(order), nil)
}

// changes returns the events since the last call, such as "ps5 setup".
func (l *library) changes() string {
	var names []string
	for {
		select {
		case m := <-l.events.C:
			switch e := m.Event.(type) {
			case events.CollectionUpdated:
				names = append(names, e.Collection)
			case events.SetupUpdated:
				names = append(names, "setup")
			}
		default:
			return strings.Join(names, " ")
		}
	}
}

// A file that is larger than a tape is on several, and the plan says so. A folder that is
// too large as an item is not written, and the plan says that too. So is a snapshot, because it
// goes on one tape as a whole.
func TestPlanWithAFileLargerThanATape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "disks", "films", "games", "docs", "work")
	l.create("Docs", collection.Snapshot, "docs")
	l.create("Work", collection.Snapshot, "work")
	l.sizes("docs", 1300, 300)
	l.sizes("work", 700, 700)
	for _, name := range []string{"Disks", "Films", "Games"} {
		l.create(name, collection.Archive, strings.ToLower(name))
	}
	l.find("disks", "disks/image", 3000)
	l.sizes("films", 1300, 1300)
	l.sizes("games", 3000, 1300)
	want := map[string]string{"disks": "3 true 0 1417", "films": "2 false 0 1300", "games": "1 false 1 1300", "docs": "0 false 1 0", "work": "1 false 0 1400"}
	for _, r := range l.first().Order {
		if got := fmt.Sprint(r.Tapes, r.Split, r.TooLarge, r.First.Bytes/gb); got != want[r.Collection] {
			t.Errorf("%s: %s, want %s", r.Collection, got, want[r.Collection])
		}
	}
}

func TestFirstArchive(t *testing.T) {
	t.Parallel()
	l := planned(t)
	const suggested = "docs 1, photos 2, ps5 3, films 2 | suggested"
	l.wantPlan("at first", suggested)
	l.changes()

	l.must(l.put("docs ps5 photos films"))
	if got := l.changes(); got != "setup" {
		t.Errorf("the events of another order are %q", got)
	}
	l.wantPlan("after a move", "docs 1, ps5 3, photos 2, films 2")
	l.must(l.put("docs ps5 photos films"))
	if got := l.changes(); got != "" {
		t.Errorf("the events of the same order are %q", got)
	}

	version := l.get("photos").Version
	l.must(l.put("docs ps5 films"))
	if got := l.changes(); got != "photos setup" {
		t.Errorf("the events of Later are %q", got)
	}
	l.wantPlan("photos for later", "docs 1, ps5 3, films 2 | later photos")
	if c := l.get("photos"); c.State != collection.Later || c.Version != version+1 {
		t.Errorf("photos is %s, version %d", c.State, c.Version)
	}
	if n := len(l.first().Later); n != 1 || l.first().Later[0].Tapes != 0 {
		t.Error("a tape is planned for what is kept for later")
	}

	// Who takes it back on another page gets it at the end, also there.
	_, err := l.Update(t.Context(), "photos", version+1, collection.Changes{State: new(collection.Active)})
	l.must(err)
	l.wantPlan("photos is back", "docs 1, ps5 3, films 2, photos 2")

	// The order of the user stays when sizes change and collections come, go or stop.
	l.sizes("docs", 4000) // no tape has room for a snapshot of that
	l.create("Music", collection.Archive)
	l.create("Letters", collection.Photos, "letters")
	l.sizes("letters", 300)
	l.wantPlan("after a scan", "docs 0, ps5 3, films 2, photos 2, music 0, letters 1")
	l.must(l.Delete(t.Context(), "music"))
	l.must(l.Stop(t.Context(), "films"))
	l.wantPlan("without films", "docs 0, ps5 3, photos 2, letters 1")

	l.must(l.put(""))
	l.wantPlan("all for later", " | later photos ps5 docs letters | suggested")
	l.changes()
	l.must(l.ResetFirstArchive(t.Context()))
	if got := l.changes(); got != "photos ps5 docs letters setup" {
		t.Errorf("the events of a reset are %q", got)
	}
	l.wantPlan("after a reset", "letters 1, photos 2, docs 0, ps5 3 | suggested")
	if got := l.get("films").State; got != collection.Stopped {
		t.Errorf("after a reset, a stopped collection is %s", got)
	}
}

// The suggested order follows the sizes until somebody has moved something.
func TestTheSuggestedOrderFollowsTheSizes(t *testing.T) {
	t.Parallel()
	l := planned(t)
	before := l.first().Version
	l.must(l.put("docs photos films")) // in the order in which they are
	l.wantPlan("ps5 for later", "docs 1, photos 2, films 2 | later ps5 | suggested")
	l.sizes("docs", 5000)
	l.wantPlan("docs is larger", "photos 2, docs 0, films 2 | later ps5 | suggested")

	l.must(l.ResetFirstArchive(t.Context()))
	if after := l.first().Version; after != before {
		t.Error("sizes alone make another version")
	}
	// Somebody still sees the order from before the scan, and moves a row in it.
	l.must(l.ChangeFirstArchive(t.Context(), before, []string{"docs", "ps5", "photos", "films"}, nil))
	l.wantPlan("after a move", "docs 0, ps5 3, photos 2, films 2")
}

func TestPlanRefusals(t *testing.T) {
	t.Parallel()
	l := planned(t)
	l.must(l.put("docs ps5 photos"))
	version := l.first().Version
	want := func(when, version, order, later string, code fault.Code, message string) {
		t.Helper()
		list := strings.Fields(later)
		wantFault(t, l.ChangeFirstArchive(t.Context(), version, strings.Fields(order), &list), code, message)
		l.wantPlan(when, "docs 1, ps5 3, photos 2 | later films")
	}
	l.changes()
	want("no version", "", "docs ps5 photos", "films", fault.BadRequest, "version is required")
	want("unknown", version, "docs ps5 photos nobody", "films", fault.BadRequest, "order has nobody")
	want("twice", version, "docs ps5 photos docs", "films", fault.BadRequest, "order has docs twice")
	want("in both", version, "docs ps5 photos", "films docs", fault.BadRequest, "later has docs twice")
	want("missing", version, "docs ps5", "films", fault.BadRequest, "order does not have photos")
	end := l.job("ps5", false)
	want("with a job", version, "docs photos", "films ps5", fault.Conflict, "Job #1 for PS5 has not ended. Wait for it or cancel it, then keep it for later.")
	end()
	if got := l.changes(); got != "" {
		t.Errorf("a refusal publishes %q", got)
	}

	// Another tab was faster.
	list := []string{"films"}
	l.must(l.ChangeFirstArchive(t.Context(), version, []string{"ps5", "docs", "photos"}, &list))
	err := l.ChangeFirstArchive(t.Context(), version, []string{"photos", "docs", "ps5"}, &list)
	wantFault(t, err, fault.Conflict, "The plan was changed in the meantime.")
	if f, _ := errors.AsType[*fault.Error](err); f.Details["version"] != l.first().Version {
		t.Errorf("the details are %v", f.Details)
	}
	for i, change := range []func(){
		func() { l.create("Music", collection.Archive) },
		func() { l.must(l.put("docs photos")) },
		func() { l.must(l.Delete(t.Context(), "music")) },
	} {
		version := l.first().Version
		if change(); l.first().Version == version {
			t.Errorf("change %d does not make another version", i)
		}
	}
}

// Of several changes that are based on the same plan, only one is stored.
func TestPlansAtTheSameTime(t *testing.T) {
	t.Parallel()
	l := planned(t)
	for _, later := range []bool{false, true} {
		version := l.first().Version
		orders := [][]string{{"films", "docs", "photos", "ps5"}, {"films", "ps5", "docs", "photos"}, {"photos", "films", "ps5", "docs"}}
		if later {
			orders = [][]string{{"films"}, {"docs"}, {"photos"}}
		}
		errs := atOnce(9, func(i int) error { return l.ChangeFirstArchive(t.Context(), version, orders[i%3], nil) })
		if n := failed(t, errs, fault.Conflict); n != 8 {
			t.Errorf("%d of 9 changes were refused", n)
		}
	}
}

// A number that a job was promised stays, and its collection comes first.
func TestThePlanKeepsNumbers(t *testing.T) {
	t.Parallel()
	l := planned(t)
	tapes := l.tapes()
	reserve := func(job int64, id string) {
		t.Helper()
		l.must(tapes.Change(t.Context(), func(tx *registry.Tx) error {
			_, err := tx.Reserve(job, registry.Target{Collection: id, Copy: 1})
			return err
		}))
	}
	numbers := func() string {
		t.Helper()
		var all []string
		for _, id := range []string{"films", "photos", "ps5", "docs"} {
			volumes, err := tapes.Volumes(t.Context(), id)
			l.must(err)
			for _, v := range volumes {
				all = append(all, id+" "+v.Copies[0].Tape)
			}
		}
		return strings.Join(all, ", ")
	}
	reserve(1, "ps5")
	reserve(2, "films")
	const promised = "films T002, ps5 T001"
	if got := numbers(); got != promised {
		t.Fatalf("the numbers are %s", got)
	}
	l.wantPlan("with two numbers", "ps5 3, films 2, docs 1, photos 2 | suggested")

	l.must(l.put("ps5 films photos docs"))
	l.wantPlan("what has no number can move", "ps5 3, films 2, photos 2, docs 1")
	for _, order := range []string{"films ps5 photos docs", "ps5 photos films docs", "docs ps5 films photos", "docs films photos"} {
		if err := l.put(order); err == nil {
			t.Errorf("the order %s was stored", order)
		} else {
			wantFault(t, err, fault.Conflict, "already, so its place in the plan is fixed")
		}
	}
	l.must(l.put("ps5 films docs"))
	l.must(l.ResetFirstArchive(t.Context()))
	l.wantPlan("after a reset", "ps5 3, films 2, docs 1, photos 2 | suggested")
	if got := numbers(); got != promised {
		t.Errorf("after the changes, the numbers are %s, want %s", got, promised)
	}

	// Without its job, the number is free, and the collection is one of many again.
	l.must(tapes.Change(t.Context(), func(tx *registry.Tx) error { return tx.Release(1) }))
	l.wantPlan("one number less", "films 2, docs 1, photos 2, ps5 3 | suggested")
}

// A tape is either blank or begun, and the plan needs the same number of them all the time.
func TestATapeBegins(t *testing.T) {
	t.Parallel()
	l := planned(t)
	tapes := l.tapes()
	l.must(tapes.SetBlankTapes(t.Context(), 3))
	check := func(when string, blank, begun int) {
		t.Helper()
		p := l.first()
		needed, sum := 0, 0
		for _, r := range p.Order {
			needed, sum = needed+r.Tapes, sum+r.Begun
		}
		if *p.Blank.Count != blank || sum != begun || needed != 8 {
			t.Errorf("%s: %d blank and %d begun of %d, want %d and %d of 8", when, *p.Blank.Count, sum, needed, blank, begun)
		}
	}
	check("before", 3, 0)
	l.must(tapes.Change(t.Context(), func(tx *registry.Tx) error {
		_, err := tx.Reserve(1, registry.Target{Collection: "photos", Copy: 1})
		return err
	}))
	check("reserved", 3, 0)
	l.must(tapes.Change(t.Context(), func(tx *registry.Tx) error {
		one, err := tx.Begin(1, tape.Tape{Cartridge: "C1", Generation: 5})
		if err != nil {
			return err
		}
		made, err := tx.Formatted(1, tape.VolumeInfo{UUID: "u1", Barcode: one.Barcode}, tape.Usage{Capacity: plan.Capacity(5), Free: 1400 * gb})
		l.tape = made.Row
		return err
	}))
	check("formatted", 2, 1)
	l.wantPlan("formatted", "photos 2, docs 1, ps5 3, films 2 | suggested")

	// What is on the tape waits until it was read back, so nothing changes before that.
	l.write("photos", "photos/0")
	check("written", 2, 1)
	l.wantPlan("written", "photos 2, docs 1, ps5 3, films 2 | suggested")

	// As soon as something counts as on tape, the collection is out of the plan.
	l.must(l.catalog.Verified(t.Context(), []int64{1}, catalogtest.Now))
	l.wantPlan("read back", "docs 1, ps5 3, films 2 | suggested")
}

// The tapes are kept in memory, and follow everything on which they depend. Each scan ends before the
// next question: while one runs, a plan that took long is kept on purpose, and on a busy computer
// every plan can take long.
func TestThePlanIsCurrent(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	want := func(when string, tapes collection.Tapes, want int, missing, first int64) {
		t.Helper()
		for range 2 { // the second one is from memory
			p, err := l.FirstArchive(t.Context(), tapes)
			l.must(err)
			if r := p.Order[0]; r.Tapes != want || r.Missing != missing*gb || (r.Writes > 0) != (want > 0) || r.First.Bytes != first*gb || (r.First.Number == 1) != (first > 0) || r.First.Size < r.First.Bytes {
				t.Errorf("%s: %+v, want %d tapes, and %d GB on the first one", when, r, want, first)
			}
		}
	}
	want("empty", lto5, 0, 0, 0)
	l.find("games", "g/a/x", 30)
	l.complete("games")
	want("too little", lto5, 0, 20, 30)
	l.find("games", "g/b/x", 900, "g/c/x", 900)
	l.complete("games")
	want("two tapes", lto5, 2, 0, 930)
	want("larger tapes", lto6, 1, 0, 1830)
	want("no drive", collection.Tapes{}, 0, 0, 0)
	want("two tapes again", lto5, 2, 0, 930)
	l.choose(l.later("g/b"))
	want("an item for later", lto5, 1, 0, 930)
	l.choose(l.now("g/b"))
	_, err := l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: new(int64(2000 * gb))}})
	l.must(err)
	want("another threshold", lto5, 0, 170, 930)
}

// Keeping something for later or an order of one's own counts as a decision of the user, and
// nothing else does.
func TestFirstChosen(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "a", "b")
	want := func(when string, want bool) {
		t.Helper()
		if got, err := l.FirstChosen(t.Context()); err != nil || got != want {
			t.Errorf("%s: %t, %v", when, got, err)
		}
	}
	want("without collections", false)
	l.create("A", collection.Photos, "a")
	l.create("B", collection.Photos, "b")
	want("with the suggested order", false)
	l.must(l.put("b a"))
	want("with another order", true)
	l.must(l.ResetFirstArchive(t.Context()))
	want("after a reset", false)
	l.must(l.put("a"))
	want("with one for later", true)
}

func TestStillFirst(t *testing.T) {
	t.Parallel()
	l := planned(t) // docs, photos, ps5, films
	check := func(when, order, refusal string) {
		t.Helper()
		err := l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			return l.StillFirst(strings.Fields(order), func() error { return nil })(t.Context(), q)
		})
		refused, _ := errors.AsType[*fault.Error](err)
		switch {
		case refusal == "" && err != nil:
			t.Errorf("%s: %v", when, err)
		case refusal != "" && (refused == nil || refused.Code != fault.Conflict || !strings.Contains(refused.Message, refusal)):
			t.Errorf("%s: %v, want a conflict with %q", when, err, refusal)
		}
	}
	check("nothing has changed", "docs", "")
	check("the second one, because the first one needs no tape", "docs photos", "")
	check("another one", "photos", "plan was changed")
	check("more than there are", "docs photos ps5 films letters", "plan was changed")
	l.must(l.put("docs ps5 photos films"))
	check("after a move", "docs photos", "plan was changed")
	check("the first one is still the first", "docs", "")
	l.write("films", "films/0")
	check("with a tape", "docs", "begun already")
}
