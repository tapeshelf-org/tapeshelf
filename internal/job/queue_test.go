package job

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

func TestRoleOfADrive(t *testing.T) {
	never := func(*gen.Job) Sight { return NotYet }
	for role, want := range map[drives.Role]string{
		drives.RoleAll: "append new read", drives.RoleNewVolumes: "new read", drives.RoleReadOnly: "read", "": "", "later": "",
	} {
		var got []string
		for _, access := range []Access{AppendToTape, WriteNewTape, ReadTape} {
			jobs := queueOf(t, "1:queued")
			jobs[0].Access = string(access)
			if j, _ := next(jobs, driveFor{"A", role}, never); j != nil {
				got = append(got, string(access))
			}
			// The same goes for a job that was skipped.
			jobs = queueOf(t, "1:waiting/tape")
			jobs[0].Access = string(access)
			j, _ := next(jobs, driveFor{"A", role}, func(*gen.Job) Sight { return Right })
			if taken := j != nil; taken != slices.Contains(got, string(access)) {
				t.Errorf("a drive with the role %q gets a skipped job for %s: %v", role, access, taken)
			}
			// A job that has begun there finishes there.
			jobs = queueOf(t, "1:queued@A")
			jobs[0].Access = string(access)
			if j, _ := next(jobs, driveFor{"A", role}, never); j == nil {
				t.Errorf("the role %q keeps a job for %s from going on", role, access)
			}
		}
		if text := strings.Join(got, " "); text != want {
			t.Errorf("a drive with the role %q gets jobs for %q, want %q", role, text, want)
		}
	}
}

// queueOf builds jobs from words like "1:waiting@A/tape", in the order of their
// ranks: id, state, the drive it holds, or two as in "A+B", what it waits for, and after "=" the
// only drive that may run it.
func queueOf(t *testing.T, text string) []*gen.Job {
	t.Helper()
	var jobs []*gen.Job
	for word := range strings.FieldsSeq(text) {
		word, only, _ := strings.Cut(word, "=")
		word, reason, _ := strings.Cut(word, "/")
		word, drive, holds := strings.Cut(word, "@")
		id, state, _ := strings.Cut(word, ":")
		drive, second, _ := strings.Cut(drive, "+")
		j := &gen.Job{State: state, Drive: drive, SecondDrive: second, OnlyDrive: only, Rank: int64(len(jobs))}
		if _, err := fmt.Sscan(id, &j.ID); err != nil {
			t.Fatal(err)
		}
		if holds {
			j.HoldsDrive = 1
		}
		if State(state) == Waiting {
			setWait(j, &Wait{Reason: Reason(reason)})
		}
		if State(state) == Scheduled {
			j.ScheduledAt = &j.Rank
		}
		jobs = append(jobs, j)
	}
	sortJobs(jobs)
	return jobs
}

func TestNextJobOfADrive(t *testing.T) {
	tests := map[string]struct {
		jobs   string
		sights map[int64]Sight
		want   string // what drive A takes, and after "/" who gives it back
	}{
		"nothing":                         {"", nil, ""},
		"the first in the queue":          {"1:queued 2:queued", nil, "1"},
		"scheduled jobs wait":             {"1:scheduled 2:queued", nil, "2"},
		"paused and stopped jobs wait":    {"1:paused 2:stopped 3:queued", nil, "3"},
		"one job at a time":               {"1:running@A 2:queued", nil, ""},
		"also while it pauses":            {"1:pausing@A 2:queued", nil, ""},
		"a paused job keeps the drive":    {"1:paused@A 2:queued", nil, ""},
		"another drive is another matter": {"1:running@B 2:paused@C 3:queued", nil, "3"},
		"a job for another drive":         {"1:queued=B 2:queued", nil, "2"},
		"a job for this drive":            {"1:queued=A 2:queued", nil, "1"},

		"a resumed job goes on":              {"1:queued 2:queued@A", nil, "2"},
		"a resumed job of another drive":     {"1:queued@B 2:queued", nil, "2"},
		"a waiting job blocks the queue":     {"1:waiting@A/tape 2:queued", nil, ""},
		"until its tape is there":            {"1:waiting@A/tape 2:queued", map[int64]Sight{1: Right}, "1"},
		"or a wrong tape, which it ejects":   {"1:waiting@A/tape 2:queued", map[int64]Sight{1: Wrong}, "1"},
		"a skipped job does not":             {"1:waiting/tape 2:queued", nil, "2"},
		"it ignores the tapes of others":     {"1:waiting/tape 2:queued", map[int64]Sight{1: Wrong}, "2"},
		"its tape goes before the queue":     {"1:queued 2:waiting/tape", map[int64]Sight{2: Right}, "2"},
		"its source too, on a free drive":    {"1:queued 2:waiting/source", map[int64]Sight{2: Right}, "2"},
		"the first of two skipped jobs":      {"1:waiting/blank_tape 2:waiting/blank_tape", map[int64]Sight{1: Right, 2: Right}, "1"},
		"a skipped job for another drive":    {"1:waiting/tape=B 2:queued", map[int64]Sight{1: Right}, "2"},
		"the holder goes before the skipped": {"1:waiting/blank_tape 2:waiting@A/blank_tape", map[int64]Sight{1: Right, 2: Right}, "2"},

		"a skipped job takes over with its tape":    {"1:waiting/tape 2:waiting@A/tape", map[int64]Sight{1: Right, 2: Wrong}, "1/2"},
		"also if the holder sees nothing":           {"1:waiting/tape 2:waiting@A/source", map[int64]Sight{1: Right}, "1/2"},
		"but not only because its source is back":   {"1:waiting/source 2:waiting@A/tape", map[int64]Sight{1: Right}, ""},
		"then the holder deals with the wrong tape": {"1:waiting/source 2:waiting@A/tape", map[int64]Sight{1: Right, 2: Wrong}, "2"},
		"and never from a paused job":               {"1:waiting/tape 2:paused@A", map[int64]Sight{1: Right}, ""},
	}
	for name, tt := range tests {
		take, giveBack := next(queueOf(t, tt.jobs), driveFor{"A", drives.RoleAll}, func(j *gen.Job) Sight { return tt.sights[j.ID] })
		got := ""
		if take != nil {
			got = fmt.Sprint(take.ID)
		}
		if giveBack != nil {
			got += fmt.Sprint("/", giveBack.ID)
		}
		if got != tt.want {
			t.Errorf("%s: drive A takes %q, want %q", name, got, tt.want)
		}
	}
}

func TestTwoDrivesTakeDifferentJobs(t *testing.T) {
	jobs := queueOf(t, "1:queued=B 2:queued 3:queued 4:queued=A")
	none := func(*gen.Job) Sight { return NotYet }
	var got []string
	for _, drive := range []string{"A", "B", "A", "B", "A"} {
		// Each drive finishes its job before it asks again.
		for _, j := range jobs {
			if j.Drive == drive {
				j.State, j.HoldsDrive, j.FinishedAt = string(Done), 0, new(int64)
			}
		}
		j, _ := next(jobs, driveFor{drive, drives.RoleAll}, none)
		if j == nil {
			got = append(got, drive+"-")
			continue
		}
		j.State, j.Drive, j.HoldsDrive = string(Running), drive, 1
		got = append(got, fmt.Sprint(drive, j.ID))
	}
	if want := []string{"A2", "B1", "A3", "B-", "A4"}; !slices.Equal(got, want) {
		t.Errorf("the drives took %v, want %v", got, want)
	}
}

// order returns the ids of the unfinished jobs, and their positions.
func order(t *testing.T, e *Engine) string {
	t.Helper()
	page, err := e.List(t.Context(), []State{Scheduled, Queued, Running, Pausing, Waiting, Paused, Stopped}, paging.Request{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, j := range page.Items {
		all = append(all, fmt.Sprintf("%d#%d", j.ID, j.Position))
	}
	return strings.Join(all, " ")
}

func TestOrderOfTheQueue(t *testing.T) {
	e := idle(t)
	ctx := t.Context()
	ids := map[string]int64{}
	for _, name := range []string{"a", "b", "c"} {
		ids[name] = addIn(t, e, Queued, false) // 1 to 3
	}
	ids["late"] = addIn(t, e, Scheduled, false) // 4
	ids["running"] = addIn(t, e, Running, true) // 5
	ids["waiting"] = addIn(t, e, Waiting, true) // 6, on another drive
	ids["paused"] = addIn(t, e, Paused, true)   // 7

	move := func(name string, to Direction) func() error {
		return func() error { _, err := e.Move(ctx, ids[name], to); return err }
	}
	act := func(f func(context.Context, int64) (*Job, error), name string) func() error {
		return func() error { _, err := f(ctx, ids[name]); return err }
	}
	steps := []struct {
		name string
		do   func() error
		want string
	}{
		{"nothing", func() error { return nil }, "5#0 6#0 7#0 1#1 2#2 3#3 4#4"},
		{"c up", move("c", Up), "5#0 6#0 7#0 1#1 3#2 2#3 4#4"},
		{"c front", move("c", ToFront), "5#0 6#0 7#0 3#1 1#2 2#3 4#4"},
		{"c front again", move("c", ToFront), "5#0 6#0 7#0 3#1 1#2 2#3 4#4"},
		{"c up at the front", move("c", Up), "5#0 6#0 7#0 3#1 1#2 2#3 4#4"},
		{"c down", move("c", Down), "5#0 6#0 7#0 1#1 3#2 2#3 4#4"},
		{"b down at the end", move("b", Down), "5#0 6#0 7#0 1#1 3#2 2#3 4#4"},
		{"skip the waiting job", act(e.Skip, "waiting"), "5#0 7#0 6#0 1#1 3#2 2#3 4#4"},
		{"a snooze changes nothing", func() error { _, err := e.Snooze(ctx, ids["waiting"], time.Hour); return err }, "5#0 7#0 6#0 1#1 3#2 2#3 4#4"},
		{"run the scheduled job now", act(e.RunNow, "late"), "5#0 7#0 6#0 4#1 1#2 3#3 2#4"},
		{"remove c", func() error { return e.Remove(ctx, ids["c"]) }, "5#0 7#0 6#0 4#1 1#2 2#3"},
		{"resume the paused job on its drive", act(e.Resume, "paused"), "5#0 7#0 6#0 4#1 1#2 2#3"},
		{"it has no place to move to", move("paused", Down), "5#0 7#0 6#0 4#1 1#2 2#3"},
		{"skip it, because its drive is dead", act(e.Skip, "paused"), "5#0 6#0 4#1 1#2 2#3 7#4"},
		{"pause the skipped job", act(e.Pause, "waiting"), "5#0 4#1 1#2 2#3 7#4 6#0"},
		{"resumed without a drive, it goes first", act(e.Resume, "waiting"), "5#0 6#1 4#2 1#3 2#4 7#5"},
		{"cancel the first", act(e.Cancel, "waiting"), "5#0 4#1 1#2 2#3 7#4"},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := order(t, e); got != s.want {
			t.Errorf("%s: %s, want %s", s.name, got, s.want)
		}
		var listed []int64
		for _, place := range strings.Fields(s.want) {
			id, _, _ := strings.Cut(place, "#")
			n, _ := strconv.ParseInt(id, 10, 64)
			listed = append(listed, n)
		}
		if ids, err := e.Order(ctx); err != nil || !slices.Equal(ids, listed) {
			t.Errorf("%s: Order = %v, %v, want %v", s.name, ids, err, listed)
		}
	}
}

func TestListInPages(t *testing.T) {
	e := idle(t)
	// Three finished jobs in the same second, so only the id tells them apart.
	for _, s := range []State{Queued, Done, Failed, Done, Cancelled, Running, Queued} {
		addIn(t, e, s, false)
	}
	for _, tt := range []struct {
		states []State
		want   string
	}{
		{nil, "6 1 7 5 4 3 2"},
		{[]State{Done, Failed}, "4 3 2"},
		{[]State{Queued, Done}, "1 7 4 2"},
		{[]State{Queued, Running}, "6 1 7"},
		{[]State{Stopped}, ""},
	} {
		for limit := 1; limit <= 8; limit++ {
			request := paging.Request{Limit: limit}
			var got []string
			for {
				page, err := e.List(t.Context(), tt.states, request)
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Items) > limit {
					t.Fatalf("a page has %d jobs, want at most %d", len(page.Items), limit)
				}
				for _, j := range page.Items {
					got = append(got, fmt.Sprint(j.ID))
				}
				if page.Next == "" {
					break
				}
				request.Cursor = page.Next
			}
			if got := strings.Join(got, " "); got != tt.want {
				t.Errorf("%v in pages of %d: %q, want %q", tt.states, limit, got, tt.want)
			}
		}
	}
	for field, f := range map[string]func() error{
		"state":  func() error { _, err := e.List(t.Context(), []State{"lost"}, paging.Request{Limit: 1}); return err },
		"cursor": func() error { _, err := e.List(t.Context(), nil, paging.Request{Limit: 1, Cursor: "x"}); return err },
	} {
		if err := f(); err == nil || !strings.HasPrefix(err.Error(), field) {
			t.Errorf("a wrong %s: error = %v", field, err)
		}
	}
}

func TestLogKeepsTheNewestLines(t *testing.T) {
	e := idle(t)
	id := addIn(t, e, Running, true)
	err := e.change(t.Context(), func(c *change) error {
		for i := range maxLogLines + 20 {
			if err := c.log(id, "line %d", i); err != nil {
				return err
			}
		}
		return c.log(id, "%s", strings.Repeat("ü", maxLogText))
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := e.Log(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != maxLogLines || lines[0].Text != "line 21" {
		t.Errorf("the log has %d lines and starts with %q", len(lines), lines[0].Text)
	}
	if last := lines[len(lines)-1].Text; len(last) > maxLogText || !strings.HasSuffix(last, "ü…") {
		t.Errorf("the long line has %d bytes and ends in %q", len(last), last[len(last)-5:])
	}
}

func TestWhatAKindMustNotReturn(t *testing.T) {
	for name, tt := range map[string]struct {
		out             Outcome
		resuming, asked bool
		ok              bool
	}{
		"nothing":                  {Outcome{}, false, false, false},
		"continue from a step":     {Continue(), false, false, false},
		"continue from resume":     {Continue(), true, false, true},
		"a pause nobody asked for": {Pause(), false, false, false},
		"a pause":                  {Pause(), false, true, true},
		"an unknown reason":        {WaitFor(Wait{Reason: "rain"}), false, false, false},
		"an unknown step":          {End("bake"), false, false, false},
		"more steps":               {End(StepFormat, StepWrite), false, false, true},
	} {
		if err := tt.out.check(tt.resuming, tt.asked); (err == nil) != tt.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Which jobs keep the tape in the drive A, where it would be ejected otherwise.
func TestWhoNeedsTheTapeInADrive(t *testing.T) {
	before := time.Unix(1000, 0)
	for _, tt := range []struct {
		name, jobs string
		// of is for each job: what it does, the number of the tape at which it is, and its tapes.
		of    []string
		tape  string // "" is a blank one
		at    int64  // for all scheduled jobs
		role  drives.Role
		needs int64
	}{
		{name: "nobody is there", tape: "T001"},
		{name: "it runs", jobs: "1:running@A", of: []string{"append 0 T002"}, tape: "T001", needs: 1},
		{name: "it asks something", jobs: "1:waiting@A/decision", of: []string{"append 0"}, tape: "T001", needs: 1},
		{name: "it waits for the folder", jobs: "1:waiting@A/source", of: []string{"append 0"}, tape: "T001", needs: 1},
		{name: "the drive is cleaned", jobs: "1:waiting@A/cleaning", of: []string{"read 0"}, tape: "T001", needs: 1},
		{name: "it is paused there", jobs: "1:paused@A", of: []string{"append 0 T002"}, tape: "T001", needs: 1},
		{name: "the next one for any tape", jobs: "1:queued", of: []string{"append 0 T002"}, tape: "T001", needs: 1},
		{name: "the next one is for another drive", jobs: "1:queued=B", of: []string{"append 0 T002"}, tape: "T001"},
		{name: "the drive may not run the next one", jobs: "1:queued", of: []string{"append 0 T002"}, tape: "T001", role: drives.RoleReadOnly},
		{name: "another drive runs", jobs: "1:running@B", of: []string{"append 0 T002"}, tape: "T001"},
		{name: "another drive waits for it", jobs: "1:waiting@B/tape", of: []string{"read 0 T001"}, tape: "T001", needs: 1},
		{name: "another drive waits for a blank one", jobs: "1:waiting@B/blank_tape", of: []string{"new 0 T009"}},
		{name: "it was skipped, for another tape", jobs: "1:waiting/tape", of: []string{"append 0 T002"}, tape: "T001"},
		{name: "it was skipped, for this tape", jobs: "1:waiting/source", of: []string{"append 0 T001"}, tape: "T001", needs: 1},
		{name: "it was skipped, for a blank one", jobs: "1:waiting/blank_tape", of: []string{"new 0 T009"}, needs: 1},
		{name: "it has stopped on this tape", jobs: "1:stopped", of: []string{"append 0 T001"}, tape: "T001", needs: 1},
		{name: "it has stopped on another one", jobs: "1:stopped", of: []string{"append 0 T002"}, tape: "T001"},
		{name: "it was paused before a blank one", jobs: "1:paused", of: []string{"new 0 T009"}, needs: 1},
		{name: "a blank one for a drive that only reads", jobs: "1:paused", of: []string{"new 0 T009"}, role: drives.RoleReadOnly},
		{name: "no job writes to the blank one", jobs: "1:paused", of: []string{"read 0 T009"}},
		{name: "the tape is full, and the job has the next one", jobs: "1:stopped", of: []string{"append 2 T001 T002"}, tape: "T001"},
		{name: "the next tape of that job", jobs: "1:stopped", of: []string{"append 2 T001 T002"}, tape: "T002", needs: 1},
		{name: "a restore still needs both", jobs: "1:stopped", of: []string{"read 1 T001 T002"}, tape: "T001", needs: 1},
		{name: "a restore has read this one", jobs: "1:stopped", of: []string{"read 2 T001 T002"}, tape: "T001"},
		{name: "a restore reads this one", jobs: "1:stopped", of: []string{"read 2 T001 T002 T003"}, tape: "T002", needs: 1},
		{name: "a restore needs this one later", jobs: "1:stopped", of: []string{"read 2 T001 T002 T003"}, tape: "T003", needs: 1},
		{name: "soon", jobs: "1:scheduled", of: []string{"append 0 T001"}, tape: "T001", at: 999, needs: 1},
		{name: "later", jobs: "1:scheduled", of: []string{"append 0 T001"}, tape: "T001", at: 1000},
		{name: "soon, on another tape", jobs: "1:scheduled", of: []string{"append 0 T002"}, tape: "T001", at: 999},
		{name: "soon, on a blank one", jobs: "1:scheduled", of: []string{"new 0"}, at: 999, needs: 1},
		{name: "the second one", jobs: "1:running@B 2:stopped", of: []string{"append 0 T002", "read 0 T001"}, tape: "T001", needs: 2},
		// A copy with two drives: A has read the original, and B reads the copy back.
		{name: "the original of a copy that is read back", jobs: "1:running@B", of: []string{"copy 0 T001 T101"}, tape: "T001", needs: 1},
		{name: "while the copy is paused", jobs: "1:paused@B", of: []string{"copy 0 T001 T101"}, tape: "T001", needs: 1},
		{name: "while it reads both", jobs: "1:running@B+A", of: []string{"read 0 T001 T101"}, tape: "T001", needs: 1},
	} {
		jobs := queueOf(t, tt.jobs)
		for i, j := range jobs {
			words := strings.Fields(tt.of[i])
			j.Access = string(map[string]Access{"append": AppendToTape, "new": WriteNewTape, "read": ReadTape, "copy": WriteCopy}[words[0]])
			j.TapeIndex, _ = strconv.ParseInt(words[1], 10, 64)
			if j.Tapes = encode(words[2:]); State(j.State) == Scheduled {
				j.ScheduledAt = &tt.at
			}
		}
		if got := needs(jobs, driveFor{"A", cmp.Or(tt.role, drives.RoleAll)}, tt.tape, tt.tape == "", before); got != tt.needs {
			t.Errorf("%s: job %d needs the tape, want %d", tt.name, got, tt.needs)
		}
	}
}

// Which scheduled job begins so soon in the drive A, with any tape, that a note on an old tape waits.
func TestWhoWantsTheDriveSoon(t *testing.T) {
	before := time.Unix(1000, 0)
	for _, tt := range []struct {
		name, jobs, of string // of is what the job does, and its tape
		at             int64
		role           drives.Role
		soon           int64
	}{
		{name: "soon, on another tape", jobs: "1:scheduled", of: "append T002", at: 999, soon: 1},
		{name: "soon, to read", jobs: "1:scheduled", of: "read T002", at: 999, soon: 1},
		{name: "later", jobs: "1:scheduled", of: "append T002", at: 1000},
		{name: "in another drive", jobs: "1:scheduled=B", of: "append T002", at: 999},
		{name: "the drive may not run it", jobs: "1:scheduled", of: "append T002", at: 999, role: drives.RoleReadOnly},
		{name: "in the queue, which is not for later", jobs: "1:queued", of: "append T002", at: 999},
	} {
		jobs := queueOf(t, tt.jobs)
		words := strings.Fields(tt.of)
		jobs[0].Access, jobs[0].Tapes = string(map[string]Access{"append": AppendToTape, "read": ReadTape}[words[0]]), encode(words[1:])
		if State(jobs[0].State) == Scheduled {
			jobs[0].ScheduledAt = &tt.at
		}
		if got := (driveFor{"A", cmp.Or(tt.role, drives.RoleAll)}).fleet().soon(jobs, "A", before); got != tt.soon {
			t.Errorf("%s: job %d begins soon, want %d", tt.name, got, tt.soon)
		}
	}
}

// Which job keeps the computer on that has the drive A. The other one, B, is somewhere else.
func TestWhoNeedsAComputer(t *testing.T) {
	before := time.Unix(1000, 0)
	for _, tt := range []struct {
		name, jobs, of string
		role           drives.Role // of A
		at             int64
		needs          int64
	}{
		{name: "nobody is there"},
		{name: "it runs", jobs: "1:running@A", of: "append", needs: 1},
		{name: "it is about to pause", jobs: "1:pausing@A", of: "append", needs: 1},
		{name: "it is paused there", jobs: "1:paused@A", of: "append", needs: 1},
		{name: "it waits for a tape", jobs: "1:waiting@A/tape", of: "read", needs: 1},
		{name: "it waits for an answer", jobs: "1:waiting@A/decision", of: "append", needs: 1},
		{name: "it has stopped there", jobs: "1:stopped@A", of: "append", needs: 1},
		{name: "it has stopped, and any drive can go on", jobs: "1:stopped", of: "append", needs: 1},
		{name: "in the queue", jobs: "1:queued", of: "append", needs: 1},
		{name: "in the queue for this one", jobs: "1:queued=A", of: "append", needs: 1},
		{name: "in the queue for the other one", jobs: "1:queued=B", of: "append"},
		{name: "in the queue, and its role does not allow it", jobs: "1:queued", of: "append", role: drives.RoleReadOnly},
		{name: "it was skipped", jobs: "1:waiting/tape", of: "read", needs: 1},
		{name: "the other drive runs", jobs: "1:running@B", of: "append"},
		{name: "the other drive waits", jobs: "1:waiting@B/tape", of: "read"},
		{name: "it uses both", jobs: "1:running@B+A", of: "copy", needs: 1},
		{name: "it asks for a tape here too", jobs: "1:waiting@B/also", of: "copy", needs: 1},
		{name: "it asks for its first tape here", jobs: "1:waiting@B/here", of: "copy", needs: 1},
		{name: "soon", jobs: "1:scheduled", of: "append", at: 999, needs: 1},
		{name: "later", jobs: "1:scheduled", of: "append", at: 1000},
		{name: "soon, in the other one", jobs: "1:scheduled=B", of: "append", at: 999},
		{name: "the second one", jobs: "1:running@B 2:queued", of: "append", needs: 2},
	} {
		jobs := queueOf(t, tt.jobs)
		for _, j := range jobs {
			j.Access, j.Tapes = string(map[string]Access{"append": AppendToTape, "read": ReadTape, "copy": WriteCopy}[tt.of]), encode([]string{"T002"})
			if State(j.State) == Scheduled {
				j.ScheduledAt = &tt.at
			}
			if w := waitOf(j); w != nil && w.Reason == "also" {
				setWait(j, &Wait{Reason: ReasonTape, Tape: "T101", Also: &Wanted{Tape: "T001", Drive: "A"}})
			} else if w != nil && w.Reason == "here" {
				setWait(j, &Wait{Reason: ReasonTape, Tape: "T001", Drive: "A"})
			}
		}
		one := func(serial string, role drives.Role) drives.Drive {
			return drives.Drive{DriveInfo: tape.DriveInfo{Serial: serial, Generation: 5}, Role: role}
		}
		f := &fleet{drives: []drives.Drive{one("A", cmp.Or(tt.role, drives.RoleAll)), one("B", drives.RoleAll)}}
		if got := f.oneOf(jobs, []string{"A"}, before); got != tt.needs {
			t.Errorf("%s: job %d needs the computer, want %d", tt.name, got, tt.needs)
		}
	}
}

// Which tapes a job names, by the place that it is at.
func TestPresentTapes(t *testing.T) {
	for _, tt := range []struct {
		tapes          string
		index          int
		present, after string
	}{
		{"", 0, "", ""},
		{"", 1, "", ""}, // the number comes later
		{"T001 T101", 0, "T001 T101", "T001 T101"}, // a copy, which does not count
		{"T001 T002 T003", 1, "T001", "T001 T002 T003"},
		{"T001 T002 T003", 2, "T002", "T002 T003"},
		{"T001 T002 T003", 3, "T003", "T003"},
		{"T001 T002", 2, "T002", "T002"}, // a write job, which knows no number of its third tape
		{"T002", 2, "T002", "T002"},      // a restore of an older version, which names what is left
	} {
		j := Job{Tapes: strings.Fields(tt.tapes), TapeIndex: tt.index}
		if present, after := strings.Join(j.PresentTapes(), " "), strings.Join(j.TapesLeft(), " "); present != tt.present || after != tt.after {
			t.Errorf("tape %d of %q: %q, then %q, want %q, then %q", tt.index, tt.tapes, present, after, tt.present, tt.after)
		}
	}
}
