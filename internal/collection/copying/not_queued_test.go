package copying

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// wantNotQueued compares the copies without a job, which are such as "T001/2 soon".
func (r *rig) wantNotQueued(want string) {
	r.t.Helper()
	all, err := r.kind.NotQueued(r.t.Context())
	r.must(err)
	var got []string
	for _, n := range all {
		got = append(got, fmt.Sprintf("%s/%d %s", n.From.ID, n.Copy, n.Reason))
	}
	if text := strings.Join(got, ", "); text != want {
		r.t.Errorf("without a job are %q, want %q", text, want)
	}
}

// added looks once as the application does, and returns the unfinished jobs, such as "T001→T101".
func (r *rig) added() string {
	r.t.Helper()
	r.must(r.kind.Add(r.t.Context(), r.engine))
	page, err := r.engine.List(r.t.Context(), []job.State{job.Queued, job.Running, job.Waiting}, paging.Request{Limit: 100})
	r.must(err)
	var all []string
	for _, j := range page.Items {
		if !j.Automatic {
			r.t.Errorf("job %d is not automatic", j.ID)
		}
		all = append(all, strings.Join(j.Tapes, "→"))
	}
	slices.Sort(all)
	return strings.Join(all, " ")
}

func (r *rig) wantAdded(want string) {
	r.t.Helper()
	for range 2 { // asking again adds nothing
		if got := r.added(); got != want {
			r.t.Errorf("the jobs are %q, want %q", got, want)
		}
	}
}

// keep changes how many copies the collection keeps.
func (r *rig) keep(copies int) {
	r.t.Helper()
	r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(r.t.Context(), q)
		all, err := tx.Collections()
		if err != nil {
			return err
		}
		all[0].Copies = copies
		return tx.Set(all[0])
	}))
}

// Every copy that is missing gets one job, and no more, whenever somebody looks.
func TestAutomatic(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.wantAdded("")
		r.open = true
		first, number := r.original()
		r.wantNotQueued("")
		r.wantAdded("")
		r.open = false
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Fill(number) }))
		second, _ := r.original()
		r.wantNotQueued("T001/2 soon, T002/2 soon")
		r.wantAdded("T001→T101 T002→T102")
		r.wantNotQueued("")
		r.crash()()
		r.wantAdded("T001→T101 T002→T102")

		// Both are made, with a single blank tape in the drive at a time.
		for n, tp := range []*fake.Tape{first, second} {
			if j := r.serve(int64(n+1), tp, nil); j.State != job.Done {
				t.Fatal(r.says(j.ID))
			}
			r.wantCopyOf(tp, fmt.Sprintf("T00%d", n+1), r.copies[n], fmt.Sprintf("T10%d", n+1))
		}
		r.wantAdded("")
		r.wantNotQueued("")

		// A copy that is lost is missing again.
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { _, err := tx.Mark("T101", library.Lost); return err }))
		r.wantNotQueued("T001/2 soon")
		r.wantAdded("T001→T003")
	})
}

// Nobody has counted enough blank tapes for all of them. The first ones get a job.
func TestAutomaticNeedsBlankTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.original()
		r.keep(3)
		r.must(r.library.SetBlankTapes(t.Context(), 1))
		r.wantNotQueued("T001/2 soon, T001/3 blank_tape")
		r.wantAdded("T001→T002")
		r.wantNotQueued("T001/3 blank_tape")
		r.must(r.library.SetBlankTapes(t.Context(), 2))
		r.wantAdded("T001→T002 T001→T003")
	}, "TAPESHELF_COPY_SCHEME=next_free")
}

// A job that somebody has cancelled does not come back by itself, until the collection changes or
// somebody asks for it.
func TestHold(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.original()
		cancel := func(id int64) {
			_, err := r.engine.Cancel(t.Context(), id)
			r.must(err)
			r.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
		}
		r.wantAdded("T001→T101")
		cancel(1)
		r.wantNotQueued("T001/2 cancelled")
		r.wantAdded("")
		id, err := r.queue(Request{Tape: "T001", Copy: 2})
		r.must(err)
		cancel(id)
		r.wantNotQueued("T001/2 cancelled")
		r.keep(1)
		r.wantNotQueued("")
		r.keep(2)
		r.wantAdded("T001→T101")
	})
}
