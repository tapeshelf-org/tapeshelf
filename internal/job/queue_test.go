package job

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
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
// ranks: id, state, the drive it holds, what it waits for, and after "=" the only
// drive that may run it.
func queueOf(t *testing.T, text string) []*gen.Job {
	t.Helper()
	var jobs []*gen.Job
	for word := range strings.FieldsSeq(text) {
		word, only, _ := strings.Cut(word, "=")
		word, reason, _ := strings.Cut(word, "/")
		word, drive, holds := strings.Cut(word, "@")
		id, state, _ := strings.Cut(word, ":")
		j := &gen.Job{State: state, Drive: drive, OnlyDrive: only, Rank: int64(len(jobs))}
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
