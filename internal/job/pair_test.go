package job

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// What each of two drives does with a job that can use both. "A1+B" means that A takes job 1 and B
// reads for it, and "<2" that job 2 gives a drive back.
func TestWhichDrivesGetAJobForBoth(t *testing.T) {
	const (
		same   = "A5:all B5:all"
		finish = "A5:finish_volumes B7:all"
		far    = "A5:finish_volumes B9:all"
	)
	for _, tt := range []struct {
		name, drives, jobs, of string
		alone                  bool // whether the job can go on with one drive now
		look, both             map[int64]Sight
		waited                 time.Duration
		want                   string
	}{
		{name: "both are free", drives: same, jobs: "1:queued", of: "both T005", alone: true, want: "A1+B B-"},
		{name: "the original is inside", drives: "A5:all/T005 B5:all", jobs: "1:queued", of: "both T005", want: "A- B1+A"},
		{name: "a blank tape is inside", drives: "A5:all B5:all/blank", jobs: "1:queued", of: "both T005", want: "A- B1+A"},
		{name: "the copy is inside", drives: "A5:all B5:all/T015", jobs: "1:queued", of: "both T005,T015", want: "A- B1+A"},
		{name: "the old one writes", drives: finish, jobs: "1:queued", of: "both T005", want: "A1+B B-"},
		{name: "unless it cannot", drives: far, jobs: "1:queued", of: "both T005", want: "A- B1+A"},
		{name: "the newer one writes", drives: "A5:all B7:all", jobs: "1:queued", of: "both T005", want: "A- B1+A"},
		{name: "also if it is the older one", drives: "A7:all B5:all", jobs: "1:queued", of: "both T005", want: "A1+B B-"},
		{name: "of two that can write", drives: "A5:read_only B6:all C7:all", jobs: "1:queued", of: "both T005", want: "A- B- C1+A"},
		{name: "the next job has to wait", drives: same, jobs: "1:queued 2:queued", of: "both T005; new T050", want: "A1+B B-"},

		{name: "one is busy", drives: same, jobs: "1:running@A 2:queued", of: "new T050; both T005", alone: true, want: "A- B2"},
		{name: "a job before it takes one", drives: same, jobs: "1:queued 2:queued", of: "new T050; both T005", alone: true, want: "A1 B2"},
		{name: "one is busy, and it cannot go on alone", drives: same, jobs: "1:running@A 2:queued 3:queued", of: "new T050; both T005; new T050", want: "A- B3"},
		{name: "one is switched off", drives: "A5:all!gone B5:all", jobs: "1:queued", of: "both T005", alone: true, want: "A- B1"},
		{name: "and it cannot go on alone", drives: "A5:all!gone B5:all", jobs: "1:queued 2:queued", of: "both T005; new T050", want: "A- B2"},
		{name: "nobody knows yet what the other one does", drives: "A5:all!busy B5:all", jobs: "1:queued", of: "both T005", alone: true, want: "A- B-"},
		{name: "two drives that cannot do it together", drives: "A5:read_only B5:read_only", jobs: "1:queued", of: "both T005", want: "A1 B-"},
		{name: "somebody else has the original", drives: same, jobs: "1:waiting@A/tape=A 2:queued", of: "read T005; both T005", alone: true, want: "A- B-"},

		{name: "it works", drives: same, jobs: "1:running@A+B 2:queued", of: "both T005; new T050", want: "A- B-"},
		{name: "it is paused", drives: same, jobs: "1:paused@A+B 2:queued", of: "both T005; new T050", want: "A- B-"},
		{name: "it was resumed", drives: same, jobs: "1:queued@A+B 2:queued", of: "both T005; new T050", want: "A1+B B-"},
		{name: "it has asked something", drives: same, jobs: "1:waiting@A+B/decision 2:queued", of: "both T005; new T050", want: "A- B-"},
		{name: "and has the answer", drives: same, jobs: "1:waiting@A+B/decision 2:queued", of: "both T005; new T050", look: map[int64]Sight{1: Right}, want: "A1+B B-"},
		{name: "its second drive is gone for a moment", drives: "A5:all B5:all!gone", jobs: "1:waiting@A+B/drive 2:queued", of: "both T005; new T050", look: map[int64]Sight{1: Right}, want: "A- B-"},
		{name: "it is back", drives: same, jobs: "1:waiting@A+B/drive 2:queued", of: "both T005; new T050", look: map[int64]Sight{1: Right}, want: "A1+B B-"},

		{name: "it waits for tapes, and others go on", drives: same, jobs: "1:waiting/tape 2:queued 3:queued", of: "both T005; new T050; read T015", want: "A2 B3"},
		{name: "both are there", drives: "A5:all/blank B5:all/T005", jobs: "1:waiting/tape 2:queued", of: "both T005; new T050", both: map[int64]Sight{1: Right}, want: "A1+B B-"},
		{name: "also the other way round", drives: "A5:all/T005 B5:all/blank", jobs: "1:waiting/tape 2:queued", of: "both T005; new T050", both: map[int64]Sight{1: Right}, want: "A- B1+A"},
		{name: "another job waited there", drives: "A5:all/blank B5:all/T005", jobs: "1:waiting/tape 2:waiting@B/tape", of: "both T005; read T015", both: map[int64]Sight{1: Right}, look: map[int64]Sight{2: Wrong}, want: "A1+B<2 B-"},
		{name: "and leaves the original inside", drives: "A5:all B5:all/T005", jobs: "1:waiting/tape 2:waiting@B/tape", of: "both T005; read T015", look: map[int64]Sight{2: Wrong}, want: "A- B-"},
		{name: "the other one works now", drives: "A5:all B5:all/T005", jobs: "1:waiting/tape 2:running@A", of: "both T005; new T050", alone: true, want: "A- B1"},
		{name: "but it cannot go on alone", drives: "A5:all B5:all/T005", jobs: "1:waiting/tape 2:running@A", of: "both T005; new T050", want: "A- B-"},
		{name: "the other one is free", drives: "A5:all B5:all/T005", jobs: "1:waiting/tape", of: "both T005", alone: true, waited: time.Hour, want: "A- B-"},
		{name: "the other one was switched off now", drives: "A5:all!gone B5:all/T005", jobs: "1:waiting/drive", of: "both T005", alone: true, want: "A- B-"},
		{name: "and stays away", drives: "A5:all!gone B5:all/T005", jobs: "1:waiting/drive", of: "both T005", alone: true, waited: time.Hour, want: "A- B1"},
		{name: "with the tape of the copy", drives: "A5:all!gone B5:all/T015", jobs: "1:waiting/drive", of: "both T005,T015", alone: true, waited: time.Hour, want: "A- B-"},
		{name: "a wrong tape", drives: "A5:all B5:all/T015", jobs: "1:waiting/tape", of: "both T005", both: map[int64]Sight{1: Wrong}, want: "A1+B B1+A"},
		{name: "which the next job can use", drives: "A5:all B5:all/T015", jobs: "1:waiting/tape 2:queued", of: "both T005; read T015", both: map[int64]Sight{1: Wrong}, want: "A- B2"},
	} {
		f, jobs := drivesOf(t, tt.drives), queueOf(t, tt.jobs)
		withTapes(jobs, tt.of)
		now := time.Unix(1e9, 0)
		for _, j := range jobs {
			if w := waitOf(j); w != nil {
				w.Since = now.Add(-tt.waited)
				setWait(j, w)
			}
		}
		var got []string
		for _, d := range f.drives {
			took := "-"
			if d.State == drives.StateIdle {
				next := f.decide(jobs, d.Serial, eyes{
					now:   now,
					look:  func(j *gen.Job) Sight { return tt.look[j.ID] },
					both:  func(j *gen.Job, _ string) Sight { return tt.both[j.ID] },
					alone: func(*gen.Job) bool { return tt.alone },
				})
				took = tookAs(next)
			}
			got = append(got, d.Serial+took)
		}
		if got := strings.Join(got, " "); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

// A job waits for tapes in two drives, and the roles change.
func TestWhichRolesSuitAJobForBoth(t *testing.T) {
	original := func(in string) *Wait { return &Wait{Reason: ReasonTape, Tape: "T005", Drive: in} }
	both := func(writes, reads string) *Wait {
		return &Wait{Reason: ReasonBlankTape, Drive: writes, Also: &Wanted{Reason: ReasonTape, Tape: "T005", Drive: reads}}
	}
	for _, tt := range []struct {
		name, drives, of string
		writes           string
		wait             *Wait
		holds, want      bool
	}{
		{name: "nothing has changed", drives: "A5:all B5:all", of: "both T005", writes: "A", wait: both("A", "B"), want: true},
		{name: "the writer only reads now", drives: "A5:read_only B5:all", of: "both T005", writes: "A", wait: both("A", "B")},
		{name: "the reader only reads now", drives: "A5:all B5:read_only", of: "both T005", writes: "A", wait: both("A", "B"), want: true},
		{name: "only the original is missing", drives: "A5:read_only B5:all", of: "both T005", writes: "A", wait: original("B")},
		{name: "it has begun and keeps both", drives: "A5:read_only B5:all", of: "both T005,T015", writes: "A", wait: original("B"), holds: true, want: true},
		{name: "it has begun and has none", drives: "A5:read_only B5:all", of: "both T005,T015", writes: "A", wait: original("B")},
		{name: "the writer gets no jobs any more", drives: "A5: B5:all", of: "both T005", writes: "A", wait: both("A", "B")},
	} {
		jobs := queueOf(t, "1:waiting/tape")
		withTapes(jobs, tt.of)
		j := jobs[0]
		j.Drive = tt.writes
		setWait(j, tt.wait)
		if tt.holds {
			j.HoldsDrive, j.SecondDrive = 1, "B"
		}
		if got := drivesOf(t, tt.drives).stays(j); got != tt.want {
			t.Errorf("%s: %t", tt.name, got)
		}
	}
}

func tookAs(d decision) string {
	if d.take == nil {
		return "-"
	}
	text := fmt.Sprint(d.take.ID)
	if d.second != "" {
		text += "+" + d.second
	}
	for _, j := range d.giveBack {
		text += fmt.Sprintf("<%d", j.ID)
	}
	return text
}

// What the engine remembers about a drive that was empty ends with the wait: with the next call of the
// kind, a pause and a cancellation.
func TestWhatIsRememberedAboutAnEmptyDrive(t *testing.T) {
	left := tape.Status{Tape: &tape.Tape{Cartridge: "C1", Volume: tape.VolumeInfo{UUID: "V1"}}}
	in := lastAnswers{"A": {}, "B": left}
	e := &Engine{drives: in, emptied: map[seat]bool{}}
	a, b := &worker{Engine: e, serial: "A"}, &worker{Engine: e, serial: "B"}
	jobs := queueOf(t, "1:waiting/tape 2:waiting/tape 3:waiting/tape 4:waiting/tape")
	for _, j := range jobs[:3] {
		setWait(j, &Wait{Reason: ReasonTape, Kept: keptAs(left.Tape)})
	}
	look := func() { a.lookForEmpty(jobs); b.lookForEmpty(jobs) }
	want := func(when string, seats ...seat) {
		t.Helper()
		if len(e.emptied) != len(seats) || slices.ContainsFunc(seats, func(s seat) bool { return !e.emptied[s] }) {
			t.Errorf("%s: %v, want %v", when, e.emptied, seats)
		}
	}
	look()
	want("A is empty, and job 4 has left nothing", seat{1, "A"}, seat{2, "A"}, seat{3, "A"})
	if !e.ignores(jobs[0], "B", left) {
		t.Error("the tape has never left B, but the job looks at it again")
	}
	delete(in, "B")
	look()
	want("nobody knows what is in B", seat{1, "A"}, seat{2, "A"}, seat{3, "A"})
	in["B"] = tape.Status{}
	look()
	in["A"], in["B"] = left, left
	look()
	want("the tape was outside", seat{1, "A"}, seat{2, "A"}, seat{3, "A"}, seat{1, "B"}, seat{2, "B"}, seat{3, "B"})
	if e.ignores(jobs[0], "B", left) {
		t.Error("the tape has come back into B, but the job ignores it")
	}
	jobs[0].State = string(Paused)
	jobs = slices.Delete(jobs, 1, 2) // cancelled
	look()
	want("a pause and a cancellation", seat{3, "A"}, seat{3, "B"})
	e.looksAnew(3)
	want("the kind was called")
}

// lastAnswers are the drives that have answered.
type lastAnswers map[string]tape.Status

func (l lastAnswers) List() []drives.Drive { return nil }

func (l lastAnswers) Status(serial string) (tape.Status, error) {
	s, ok := l[serial]
	if !ok {
		return s, tape.ErrBusy
	}
	return s, nil
}

func (lastAnswers) TapesInUse() []string { return nil }

func (l lastAnswers) Use(context.Context, string, int64, func(tape.Drive) error) error {
	return tape.ErrBusy
}
