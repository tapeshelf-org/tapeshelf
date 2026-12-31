package jobtest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// Explain stands for app.Explain, which the packages with the kinds cannot import.
func Explain(err error) *fault.Error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f
	}
	return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
}

// Get returns a job as it is now.
func Get(t testing.TB, e *job.Engine, id int64) *job.Job {
	t.Helper()
	j, err := e.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// Lines is the log of a job.
func Lines(t testing.TB, e *job.Engine, id int64) string {
	t.Helper()
	log, err := e.Log(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range log {
		lines = append(lines, l.Text)
	}
	return strings.Join(lines, "\n")
}

// Says is everything that a job tells the user: its log, its steps, and what it waits for.
func Says(t testing.TB, e *job.Engine, id int64) string {
	t.Helper()
	j := Get(t, e, id)
	text := Lines(t, e, id) + "\n" + string(j.State)
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s %q", s.Name, s.State, s.Detail)
	}
	return fmt.Sprintf("%s, waits for %+v", text, j.Wait)
}

// WantSays fails the test for each of the parts that Says does not have.
func WantSays(t testing.TB, e *job.Engine, id int64, parts ...string) {
	t.Helper()
	text := Says(t, e, id)
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("the job does not say %q:\n%s", part, text)
		}
	}
}

// Until looks at a job every 50 milliseconds until there says that it is where the test wants it. It
// fails the test if the job ends or stops before that.
func Until(t testing.TB, e *job.Engine, id int64, there func(*job.Job) bool) *job.Job {
	t.Helper()
	for range 20_000 {
		j := Get(t, e, id)
		if there(j) {
			return j
		}
		if j.State.Finished() || j.State == job.Stopped {
			break
		}
		time.Sleep(50 * time.Millisecond)
		Settle()
	}
	t.Fatalf("the job does not get there: %s", Says(t, e, id))
	return nil
}

// UntilState is Until for a state.
func UntilState(t testing.TB, e *job.Engine, id int64, state job.State) *job.Job {
	t.Helper()
	return Until(t, e, id, func(j *job.Job) bool { return j.State == state })
}

// Follow calls done with a job now and after every change of its state or step, until done returns
// true or the time is over. It returns the last job. It waits for events and does not ask again and
// again, because each query takes about a millisecond under the race detector.
func Follow(t testing.TB, e *job.Engine, bus *events.Bus, id int64, most time.Duration, done func(*job.Job) bool) *job.Job {
	t.Helper()
	changes := bus.Subscribe() // before the first look, so that nothing is missed
	defer changes.Close()
	limit := time.After(most)
	for {
		Settle()
		if j := Get(t, e, id); done(j) {
			return j
		}
		for changed := false; !changed; {
			select {
			case m, ok := <-changes.C:
				if !ok {
					t.Fatal("events were lost")
				}
				changed = m.Event == events.JobUpdated{Job: id}
			case <-limit:
				return Get(t, e, id)
			}
		}
	}
}
