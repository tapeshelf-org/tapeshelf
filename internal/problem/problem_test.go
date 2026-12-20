package problem_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

var now = time.Unix(1_790_000_000, 0)

func open(t *testing.T, st *store.Store, job int64, n problem.New) (id int64) {
	t.Helper()
	write(t, st, func(q *gen.Queries) (err error) {
		id, err = problem.Open(t.Context(), q, job, n, now)
		return err
	})
	return id
}

func write(t *testing.T, st *store.Store, f func(q *gen.Queries) error) {
	t.Helper()
	if err := st.WriteTx(t.Context(), f); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, st *store.Store, id int64) *problem.Problem {
	t.Helper()
	p, err := problem.Get(t.Context(), st.Read(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func wantFault(t *testing.T, err error, code fault.Code) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
		t.Errorf("%v, want %s", err, code)
	}
}

// A kind that nobody knows yet, with facts of its own and without a job.
func TestAProblemOfAnyKind(t *testing.T) {
	st := storetest.New(t)
	type facts struct {
		Files int
		Place string
	}
	id := open(t, st, 0, problem.New{Kind: "tape_failed_check", Tape: "T001", Drive: "HU1", Facts: facts{12, "Family house"}})
	p := get(t, st, id)
	var got facts
	if err := p.Facts(&got); err != nil || got != (facts{12, "Family house"}) {
		t.Errorf("the facts are %+v, %v", got, err)
	}
	if p.Kind != "tape_failed_check" || p.Tape != "T001" || p.Drive != "HU1" || p.Job != 0 || !p.OpenedAt.Equal(now) || p.ResolvedAt != nil || p.Action != "" {
		t.Errorf("the problem is %+v", p)
	}

	later := now.Add(time.Hour)
	write(t, st, func(q *gen.Queries) error { return problem.Resolve(t.Context(), q, id, "check_again", later) })
	if p = get(t, st, id); p.ResolvedAt == nil || !p.ResolvedAt.Equal(later) || p.Action != "check_again" {
		t.Errorf("the answered problem is %+v", p)
	}
	// Only the first answer counts.
	wantFault(t, st.WriteTx(t.Context(), func(q *gen.Queries) error { return problem.Resolve(t.Context(), q, id, "later", later) }), fault.Conflict)
	wantFault(t, st.WriteTx(t.Context(), func(q *gen.Queries) error { return problem.Resolve(t.Context(), q, 99, "later", later) }), fault.Conflict)
	if p = get(t, st, id); p.Action != "check_again" {
		t.Errorf("the second answer has changed it to %+v", p)
	}
	_, err := problem.Get(t.Context(), st.Read(), 99)
	wantFault(t, err, fault.NotFound)
}

func TestTheProblemsOfAJob(t *testing.T) {
	st := storetest.New(t)
	var job int64
	write(t, st, func(q *gen.Queries) error {
		for range 2 {
			id, err := q.AddJob(t.Context(), gen.AddJobParams{Kind: "test", Params: "{}", State: "waiting", Access: "read", CreatedAt: 1})
			if err != nil {
				return err
			}
			job = id
		}
		return nil
	})
	n := problem.New{Kind: problem.WriteError}
	first, second, other, none := open(t, st, job, n), open(t, st, job, n), open(t, st, job-1, n), open(t, st, 0, problem.New{Kind: problem.TapeCheck})
	write(t, st, func(q *gen.Queries) error {
		closed, err := problem.CloseOfJob(t.Context(), q, job, second, now)
		if !reflect.DeepEqual(closed, []int64{first}) {
			t.Errorf("%v were closed, want %d", closed, first)
		}
		return err
	})
	for id, open := range map[int64]bool{first: false, second: true, other: true, none: true} {
		if p := get(t, st, id); (p.ResolvedAt == nil) != open || p.Action != "" {
			t.Errorf("problem %d is %+v, want that it is open: %t", id, p, open)
		}
	}
	// They go with the job.
	write(t, st, func(q *gen.Queries) error { return q.DeleteJob(t.Context(), job) })
	_, err := problem.Get(t.Context(), st.Read(), second)
	wantFault(t, err, fault.NotFound)
}
