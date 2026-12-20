package buffer

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func open(t *testing.T) (*Records, *store.Store, *events.Bus, *bytes.Buffer) {
	t.Helper()
	st, bus, log := storetest.New(t), events.New(), &bytes.Buffer{}
	return New(slog.New(slog.NewTextHandler(log, nil)), st, bus, func(context.Context) string { return "device sdb" }), st, bus, log
}

func addJob(t *testing.T, st *store.Store) (id int64) {
	t.Helper()
	err := st.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
		id, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "write", Tapes: "[]", Params: "{}", State: "done"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Every number comes back as it was stored, and what is stored later is added, also by another
// process.
func TestKeep(t *testing.T) {
	r, st, bus, log := open(t)
	job := addJob(t, st)
	changes := bus.Subscribe()
	defer changes.Close()
	first := pipeline.Flow{
		Bytes: 1, Staged: 2, Refused: 3, Obstacle: pipeline.NoRoom, Largest: 40, Took: 5 * time.Millisecond, Stops: 6, Idle: 7 * time.Second,
		Refills: 8, Cramped: 9, Filling: 10 * time.Minute, Read: 11, ReadTime: 12 * time.Second, Spooled: 13, SpoolTime: 14 * time.Second,
	}
	second := first
	second.Obstacle, second.Largest = "", 30
	cancelled, cancel := context.WithCancel(t.Context())
	cancel() // a job that stops has counted too
	r.Keep(cancelled, job, TapeFor(5), map[string]pipeline.Flow{"/storage/a": first, "/storage/b": {Bytes: 1}})
	New(slog.New(slog.DiscardHandler), st, bus, func(context.Context) string { return "device sdc" }).Keep(t.Context(), job, TapeFor(6), map[string]pipeline.Flow{"/storage/a": second})

	got, err := r.OfJob(t.Context(), job)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	want := first
	want.Add(second)
	if a := got[0]; a.Job != job || a.Source != "/storage/a" || a.Tape != TapeFor(6) || a.Disk != "device sdc" || time.Since(a.At) > time.Minute || !reflect.DeepEqual(a.Flow, want) {
		t.Errorf("%+v\nwant %+v", a, want)
	}
	if want.Obstacle != pipeline.NoRoom || want.Largest != 40 {
		t.Errorf("%+v", want)
	}
	if all, err := r.Since(t.Context(), time.Now().Add(-time.Hour)); err != nil || len(all) != 2 {
		t.Errorf("%+v, %v", all, err)
	}
	if later, err := r.Since(t.Context(), time.Now().Add(time.Hour)); err != nil || len(later) != 0 {
		t.Errorf("%+v, %v", later, err)
	}
	if m := <-changes.C; m.Event != (events.BufferUpdated{}) {
		t.Errorf("%+v", m)
	}
	if log.Len() > 0 {
		t.Error(log)
	}

	if err := st.WriteTx(t.Context(), func(q *gen.Queries) error { return q.DeleteJob(t.Context(), job) }); err != nil {
		t.Fatal(err)
	}
	if n := storetest.Rows(t, st, "job_flows"); n != 0 {
		t.Errorf("%d rows are left of a job that was removed", n)
	}
}

// A source that keeps the tape running is nothing to tell the pages with every sync.
func TestNothingToTell(t *testing.T) {
	r, st, bus, _ := open(t)
	changes := bus.Subscribe()
	defer changes.Close()
	r.Keep(t.Context(), addJob(t, st), TapeFor(5), map[string]pipeline.Flow{"/storage/a": {Bytes: 1}})
	r.Keep(t.Context(), 0, TapeFor(5), nil)
	select {
	case m := <-changes.C:
		t.Errorf("%+v", m)
	default:
	}
}

// Nothing here is worth a job: an error is in the log, and that is all.
func TestKeepCannotStore(t *testing.T) {
	r, _, _, log := open(t)
	r.Keep(t.Context(), 4711, TapeFor(5), map[string]pipeline.Flow{"/storage/a": {Bytes: 1, Stops: 1}}) // there is no such job
	if !strings.Contains(log.String(), "cannot store how steadily a tape was written") {
		t.Errorf("the log: %s", log)
	}
}

func TestSetAnswer(t *testing.T) {
	r, _, bus, _ := open(t)
	changes := bus.Subscribe()
	defer changes.Close()
	for _, a := range []Answer{NotNow, Never, ""} {
		if err := r.SetAnswer(t.Context(), "/storage/a", a); err != nil {
			t.Fatal(err)
		}
		all, err := r.Answers(t.Context())
		if err != nil || all["/storage/a"].Answer != a || (a == "") != (len(all) == 0) || a != "" && time.Since(all["/storage/a"].At) > time.Minute {
			t.Errorf("after %q: %+v, %v", a, all, err)
		}
		if m := <-changes.C; m.Event != (events.BufferUpdated{}) {
			t.Errorf("%+v", m)
		}
	}
}
