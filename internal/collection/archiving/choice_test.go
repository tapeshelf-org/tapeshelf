package archiving

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// choose changes the choice of items, and the jobs follow, as App.ChooseItems does it.
func (r *rig) choose(slug, to string, items ...string) *collection.Choice {
	r.t.Helper()
	result := r.chooseOnly(slug, to, items...)
	for _, id := range append(result.Jobs, result.RemovedJobs...) {
		must(r.engine.Follow(r.t.Context(), id))
	}
	return result
}

func (r *rig) chooseOnly(slug, to string, items ...string) *collection.Choice {
	r.t.Helper()
	var choices []collection.ItemChoice
	for _, item := range items {
		choices = append(choices, collection.ItemChoice{Path: new(r.path(item)), To: to})
	}
	c := must(r.collections.Get(r.t.Context(), slug))
	return must(r.collections.Choose(r.t.Context(), slug, collection.ChoiceRequest{Version: c.Version, Changes: choices}, collection.TapesFor(r.drives.List()), false))
}

// statuses returns the items of a collection with their status.
func (r *rig) statuses(slug string) string {
	r.t.Helper()
	list := must(r.collections.Items(r.t.Context(), slug, collection.ItemFilter{Folder: r.path(slug), Show: catalog.ShowAll}, paging.Request{Limit: 100}))
	all := map[string]string{}
	for _, e := range list.Items {
		text := string(e.Item.Status())
		if w := e.Item.Writer; w != nil && text == "queued" {
			text += fmt.Sprintf(" %s %t", w.Tape, w.Begun)
		}
		all[strings.TrimPrefix(e.Path, r.path(slug)+"/")] = text
	}
	return fmt.Sprint(all)
}

func (r *rig) wantStatuses(slug, want string) {
	r.t.Helper()
	if got := r.statuses(slug); got != "map["+want+"]" {
		r.t.Errorf("the items are %s, want %s", got, want)
	}
}

func (r *rig) wantJob(id int64, title string, tape string, bytes int64) {
	r.t.Helper()
	j := r.get(id)
	var total int64
	if j.Progress != nil {
		total = j.Progress.Total.Bytes
	}
	if j.Title != title || fmt.Sprint(j.Tapes) != "["+tape+"]" || total != bytes {
		r.t.Errorf("job %d is %q to %v with %+v", id, j.Title, j.Tapes, j.Progress)
	}
}

// untilListed waits until the job has made its list.
func (r *rig) untilListed(slug string) {
	r.t.Helper()
	for range 600 {
		if strings.Contains(r.statuses(slug), "true") {
			return
		}
		r.wait(time.Second)
	}
	r.t.Fatal("the job never makes its list")
}

// itemSize is the size of what rig.item puts into an item.
const itemSize = 153_700

func TestChoiceWhileTheJobIsInTheQueue(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		for _, name := range []string{"first/one", "g/one", "g/two", "g/three"} {
			r.item(name)
		}
		first, g := r.collect("first"), r.collect("g")
		// Two items alone are not enough for a volume.
		r.setThreshold(g, 3*itemSize)
		r.scan()
		ahead := r.queue(first)
		r.until(ahead, "waiting")
		id := r.queue(g)
		r.wantJob(id, "g: 3 new items → Vol. 1", "T002", 3*itemSize)
		r.wantStatuses(g, "one:queued T002 false three:queued T002 false two:queued T002 false")

		r.choose(g, collection.ItemsLater, "g/two")
		r.wantJob(id, "g: 2 new items → Vol. 1", "T002", 2*itemSize)
		r.wantStatuses(g, "one:queued T002 false three:queued T002 false two:later")
		r.choose(g, collection.ItemsLater, "g")
		if _, err := r.engine.Get(t.Context(), id); err == nil {
			t.Error("a job that has nothing left is in the queue")
		}
		r.wantStatuses(g, "one:later three:later two:later")

		r.choose(g, collection.ItemsNow, "g")
		id = r.queue(g)
		r.wantJob(id, "g: 3 new items → Vol. 1", "T002", 3*itemSize) // the number was free again
		r.choose(g, collection.ItemsLater, "g/three")
		// What a scan finds in the meantime is for the job as well, and it says so when it begins.
		r.item("g/four")
		r.scan()
		r.wantStatuses(g, "four:waiting one:queued T002 false three:later two:queued T002 false")
		r.insert(r.blank())
		r.until(ahead, "done")
		r.until(id, "waiting")
		r.wantStatuses(g, "four:queued T002 false one:queued T002 false three:later two:queued T002 false")
		r.insert(r.blank())
		r.until(id, "done")
		r.wantStatuses(g, "four:on_tape one:on_tape three:later two:on_tape")
		r.wantJob(id, "g: 3 new items → Vol. 1", "T002", 0)
		r.compare(g)
	})
}

// Without its largest item, a job has room on an open volume and needs no new tape.
func TestChoiceThatNeedsNoNewTape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("first/one")
		r.item("other/one")
		g, first, other := r.collect("g"), r.collect("first"), r.collect("other")
		r.scan()
		own := r.blank()
		r.insert(own)
		r.until(r.queue(g), "done")
		r.insert(nil)
		r.put("g/large/film", 1_900_000)
		r.item("g/small")
		r.scan()
		r.choose(g, collection.ItemsLater, "g/small")

		r.until(r.queue(first), "waiting")
		id := r.queue(g)
		r.wantJob(id, "g: 1 new item → Vol. 2", "T003", 1_900_000)
		if freed := r.choose(g, collection.ItemsLater, "g/large").Freed; !slices.Equal(freed, []string{"T003"}) {
			t.Errorf("the job gives back %v", freed)
		}
		if _, err := r.engine.Get(t.Context(), id); err == nil {
			t.Error("the job is still there")
		}
		r.choose(g, collection.ItemsNow, "g/large")
		id = r.queue(g)
		r.choose(g, collection.ItemsNow, "g/small")
		r.choose(g, collection.ItemsLater, "g/large")
		r.wantJob(id, "g: 1 new item → Vol. 1", "T001", itemSize)
		if j := r.get(id); len(j.Steps) != 4 {
			t.Errorf("the job is still meant for a new tape: %s", summary(j))
		}
		if j := r.get(r.queue(other)); j.Tapes[0] != "T003" {
			t.Errorf("the next job gets %v", j.Tapes)
		}
		if _, err := r.library.Mark(t.Context(), "T001", library.Lost); err == nil || !strings.Contains(err.Error(), "T001 is needed by job") {
			t.Errorf("T001 was marked as lost: %v", err)
		}
		if result := r.choose(g, collection.ItemsLater, "g/small"); !slices.Equal(result.RemovedJobs, []int64{id}) || len(result.Freed) > 0 {
			t.Errorf("the number of a tape with files is free again: %+v", result)
		}

		// Nothing goes on a lost tape, and what it had waits again.
		must(r.library.Mark(t.Context(), "T001", library.Lost))
		r.wantStatuses(g, "large:later one:waiting small:later")
		id = r.queue(g)
		r.wantJob(id, "g: 1 new item → Vol. 2", "T004", itemSize)
	})
}

func TestChoiceWhileTheJobWaitsForItsTape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("g/two")
		g := r.collect("g")
		r.scan()
		id := r.queue(g)
		r.until(id, "waiting")
		// Without a drive nobody knows what the job could write, but something is left for it.
		r.drives.SetRole(serial, drives.RoleReadOnly)
		r.chooseOnly(g, collection.ItemsLater, "g/two")
		if _, err := r.engine.Follow(t.Context(), id); err == nil || !strings.Contains(err.Error(), "No drive can write a tape") {
			t.Errorf("without a drive: %v", err)
		}
		r.wantJob(id, "g: 2 new items → Vol. 1", "T001", 2*itemSize)
		r.drives.SetRole(serial, drives.RoleAll)
		r.choose(g, collection.ItemsLater, "g/two")
		r.wantJob(id, "g: 1 new item → Vol. 1", "T001", itemSize)
		r.choose(g, collection.ItemsLater, "g/one")
		r.until(id, "cancelled")

		// The server may die between the choice and what follows from it.
		r.choose(g, collection.ItemsNow, "g")
		id = r.queue(g)
		r.until(id, "waiting")
		r.wantJob(id, "g: 2 new items → Vol. 1", "T001", 2*itemSize)
		r.chooseOnly(g, collection.ItemsLater, "g")
		blank := r.blank()
		r.insert(blank)
		if j := r.until(id, "done"); !strings.Contains(r.lines(id), "Nothing is left to write. Nothing waits in g.") || len(j.Tapes) > 0 {
			t.Errorf("the job is %+v and says %s", j, r.lines(id))
		}
		if blank.State().Content != tape.ContentBlank {
			t.Errorf("a tape was formatted for nothing: %+v", blank.State())
		}

		// What was enough to begin is enough after the choice as well.
		r.setThreshold(g, 2*itemSize)
		r.insert(nil)
		r.choose(g, collection.ItemsNow, "g")
		id = r.queue(g)
		r.until(id, "waiting")
		r.chooseOnly(g, collection.ItemsLater, "g/one")
		r.insert(blank)
		r.until(id, "done")
		r.wantStatuses(g, "one:later two:on_tape")
		r.compare(g)
	})
}

// A job that writes finishes with the items that it had.
func TestChoiceWhileTheJobWrites(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for _, name := range []string{"g/one", "g/two", "g/three", "g/four"} {
			r.item(name)
		}
		g := r.collect("g")
		r.scan()
		r.choose(g, collection.ItemsLater, "g/four")
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.untilListed(g)
		if result := r.chooseOnly(g, collection.ItemsLater, "g"); len(result.Jobs)+len(result.RemovedJobs) > 0 || result.Now.Items != 3 || result.Later.Items != 1 {
			t.Errorf("the choice gives %+v", result)
		}
		r.choose(g, collection.ItemsNow, "g/four") // for the next job
		r.wantStatuses(g, "four:waiting one:queued T001 true three:queued T001 true two:queued T001 true")
		r.until(id, "done")
		r.wantStatuses(g, "four:waiting one:on_tape three:on_tape two:on_tape")
		r.wantJob(id, "g: 3 new items → Vol. 1", "T001", 0)
		r.compare(g)

		// After a cancel, the rest can be held back again.
		r.item("g/five")
		r.scan()
		id = r.queue(g)
		r.until(id, job.StepWrite)
		r.untilListed(g)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		r.choose(g, collection.ItemsLater, "g")
		r.wantStatuses(g, "five:later four:later one:on_tape three:on_tape two:on_tape")
		r.wait(time.Minute)
	})
}
