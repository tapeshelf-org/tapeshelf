package problem_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// What the screen Problems offers for each kind, and docs/api.md.
var answers = map[problem.Kind][]string{
	problem.Erase:          {"erase"},
	problem.PowerCut:       {"continue", "later"},
	problem.Source:         {"retry", "finish_without"},
	problem.WriteError:     {"use_blank_tape"},
	problem.VerifyFailed:   {"use_blank_tape"},
	problem.TapeUnreadable: {"retry", "use_blank_tape"},
	problem.TapeTooSmall:   {"use_blank_tape"},
	problem.OnlyCopy:       {"continue", "use_blank_tape"},
	problem.TapeCheck:      {"check_again"},
	problem.TapeNoEnd:      nil,
	problem.DriveDirty:     nil,
	problem.DriveGone:      {"continue"},
	problem.CommandFailed:  {"retry"},
}

func TestEveryKindTakesItsAnswersOnly(t *testing.T) {
	every := []string{"", "dance", "Retry"}
	for _, actions := range answers {
		every = append(every, actions...)
	}
	if len(problem.Kinds()) != len(answers) {
		t.Errorf("the kinds are %v", problem.Kinds())
	}
	for _, kind := range problem.Kinds() {
		for _, action := range every {
			p := &problem.Problem{ID: 7, Kind: kind}
			err := p.Check(action)
			switch {
			case slices.Contains(answers[kind], action):
				if err != nil {
					t.Errorf("%s refuses %q: %v", kind, action, err)
				}
			case len(answers[kind]) == 0:
				wantFault(t, err, fault.Conflict)
			default:
				wantFault(t, err, fault.BadRequest)
			}
			p.ResolvedAt = &now
			wantFault(t, p.Check(action), fault.Conflict)
		}
	}
}

// A tape that is full and gets what it lacks has no next volume, so the question about the only copy has no second answer
// there.
func TestTheOnlyCopyOnAFullTape(t *testing.T) {
	st := storetest.New(t)
	for _, tt := range []struct {
		facts problem.OnlyCopyFacts
		want  []string
	}{{problem.OnlyCopyFacts{Files: 3}, []string{"continue", "use_blank_tape"}}, {problem.OnlyCopyFacts{Files: 3, Adds: true}, []string{"continue"}}} {
		var job int64
		write(t, st, func(q *gen.Queries) (err error) {
			job, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "test", Params: "{}", State: "waiting", Access: "read", CreatedAt: 1})
			return err
		})
		p := get(t, st, open(t, st, job, problem.New{Kind: problem.OnlyCopy, Tape: "T001", Facts: tt.facts}))
		if got := p.Actions(); !slices.Equal(got, tt.want) {
			t.Errorf("with %+v, the answers are %v", tt.facts, got)
		}
		for _, action := range problem.OnlyCopy.Actions() {
			if err := p.Check(action); (err == nil) != slices.Contains(tt.want, action) {
				t.Errorf("with %+v, the answer %s: %v", tt.facts, action, err)
			}
		}
	}
}

// A kind that nobody knows, and one that does not belong to a job or needs one.
func TestProblemsThatCannotBe(t *testing.T) {
	st := storetest.New(t)
	for _, tt := range []struct {
		kind problem.Kind
		job  int64
	}{{"gremlins", 0}, {"gremlins", 1}, {problem.WriteError, 0}, {problem.Source, 0}, {problem.DriveDirty, 1}, {problem.TapeCheck, 1}} {
		err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := problem.Open(t.Context(), q, tt.job, problem.New{Kind: tt.kind}, now)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "is opened for job") {
			t.Errorf("%s for job %d: %v", tt.kind, tt.job, err)
		}
	}
}

func TestList(t *testing.T) {
	st := storetest.New(t)
	var ids []int64
	for n := range 7 {
		drive := "HU1"
		if n > 4 {
			drive = "HU2"
		}
		ids = append(ids, open(t, st, 0, problem.New{Kind: problem.DriveDirty, Drive: drive, Message: "old"}))
	}
	write(t, st, func(q *gen.Queries) error {
		for _, id := range ids[:4] {
			if err := problem.Resolve(t.Context(), q, id, "", now.Add(time.Hour)); err != nil {
				return err
			}
		}
		return problem.Update(t.Context(), q, ids[4], problem.New{Kind: problem.DriveDirty, Drive: "HU1", Message: "new", Facts: problem.DirtyFacts{Expired: true}})
	})
	slices.Reverse(ids)
	for _, open := range []bool{true, false} {
		want := ids
		if open {
			want = ids[:3]
		}
		var got []int64
		for request := (paging.Request{Limit: 2}); ; {
			page, err := problem.List(t.Context(), st.Read(), open, request)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range page.Items {
				if got = append(got, p.ID); open && p.ResolvedAt != nil {
					t.Errorf("the open problems have %+v", p)
				}
			}
			if request.Cursor = page.Next; page.Next == "" {
				break
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("open %t: the list is %v, want %v", open, got, want)
		}
	}
	_, err := problem.List(t.Context(), st.Read(), true, paging.Request{Limit: 2, Cursor: "bad"})
	wantFault(t, err, fault.BadRequest)

	p, err := problem.OfDrive(t.Context(), st.Read(), problem.DriveDirty, "HU1")
	var facts problem.DirtyFacts
	if err != nil || p == nil || p.ID != ids[2] || p.Message != "new" || p.Facts(&facts) != nil || !facts.Expired || !p.OpenedAt.Equal(now) {
		t.Errorf("the problem of the drive is %+v with %+v, %v", p, facts, err)
	}
	if p, err := problem.OfDrive(t.Context(), st.Read(), problem.TapeCheck, "HU1"); p != nil || err != nil {
		t.Errorf("another kind of it is %+v, %v", p, err)
	}
}
