package snapshotting

import (
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// docs is the usual beginning: the first snapshot of docs is taken at noon of a day.
func docs(r *rig, months int, at time.Time) {
	r.Helper()
	r.off(at) // see rig.to
	r.begin()
	r.create("docs", months)
	if n := r.taken("docs"); n != 1 {
		r.Fatalf("there are %d snapshots at the beginning", n)
	}
}

// A due snapshot is queued once, and the next date comes from it.
func TestOneAfterTheOther(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 1, day(2000, time.January, 3, 12))
		r.want("after the first one", 1, "scheduled docs Feb 3 02:00")
		first := r.only()
		if !first.Automatic || first.AddedBy != "" || len(first.Tapes) != 1 || first.Tapes[0] != "T002" || first.Title != "docs: snapshot → Vol. 1" {
			t.Errorf("the job is %+v", first)
		}
		r.to(day(2000, time.February, 3, 2).Add(-time.Minute))
		r.want("a minute before", 1, "scheduled docs Feb 3 02:00")
		r.pass(time.Minute)
		r.want("in time", 2, "scheduled docs Mar 3 02:00")
		r.to(day(2000, time.March, 3, 2))
		r.want("a month later", 3, "scheduled docs Apr 3 02:00")
	})
}

// The rule for the dates is in the package schedule. This is about which date the last one was.
func TestEndOfTheMonth(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 1, day(2000, time.January, 31, 23))
		r.want("on January 31", 1, "scheduled docs Feb 29 02:00")
		r.to(day(2000, time.February, 29, 2))
		r.want("on February 29", 2, "scheduled docs Mar 29 02:00")
	})
}

// However long the server was off, and whatever it missed, there is one snapshot.
func TestServerWasOff(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		until time.Time
		next  string
	}{
		{"a day", day(2000, time.April, 4, 9), "scheduled docs Jul 4 02:00"},
		{"a year", day(2001, time.May, 17, 9), "scheduled docs Aug 17 02:00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, func(r *rig) {
				docs(r, 3, day(2000, time.January, 3, 12))
				r.want("before", 1, "scheduled docs Apr 3 02:00")
				r.off(tt.until)
				r.want("afterwards", 2, tt.next)
				r.off(time.Now().Add(time.Hour))
				r.want("after another restart", 2, tt.next)
			})
		})
	}
}

// Whatever happens at the same time, there is one job.
func TestNeverTwoJobs(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		before := r.only().ID
		var all sync.WaitGroup
		for range 10 {
			all.Go(func() {
				r.bus.Publish(events.CollectionUpdated{Collection: "docs"})
				r.bus.Publish(events.ScanDone{})
			})
			// Two servers would be a mistake, but not a second job.
			all.Go(func() {
				other := Schedule{Log: slog.New(slog.DiscardHandler), Collections: r.collections, Drives: r.drives}
				if err := other.Keep(r.Context(), r.engine); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		r.settle()
		r.want("after many events", 1, "scheduled docs Apr 3 02:00")
		r.off(time.Now().Add(time.Minute))
		r.want("after a restart", 1, "scheduled docs Apr 3 02:00")
		r.stop()
		r.start(storetest.AfterCrash(r, r.store))
		r.want("after a crash", 1, "scheduled docs Apr 3 02:00")
		if after := r.only().ID; after != before {
			t.Errorf("the job %d has taken the place of %d", after, before)
		}
	})
}

// Somebody can change everything between the question and the transaction that follows from it.
func TestChangedInTheMeantime(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		asked := time.Now()
		times := must(r.collections.SnapshotTimes(r.Context(), asked))
		r.every("docs", 1)
		err := r.engine.Reschedule(r.Context(), r.only().ID, &times[0].Next, r.collections.StillNext(times[0], asked))
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
			t.Errorf("Reschedule = %v", err)
		}
		r.want("with the newer settings", 1, "scheduled docs Feb 3 02:00")
	})
}

func TestAnotherSchedule(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		id := r.only().ID
		r.every("docs", 6)
		r.want("every six months", 1, "scheduled docs Jul 3 02:00")
		r.every("docs", 1)
		r.want("every month", 1, "scheduled docs Feb 3 02:00")
		r.every("docs", 6)
		if now := r.only().ID; now != id {
			t.Errorf("the job %d has taken the place of %d", now, id)
		}
		// One that is late by the new settings does not ask for a tape in the afternoon.
		r.off(day(2000, time.May, 20, 15))
		r.every("docs", 1)
		r.want("a month is over for long", 1, "scheduled docs May 21 02:00")
		r.to(day(2000, time.May, 21, 2))
		r.want("in the next night", 2, "scheduled docs Jun 21 02:00")
	})
}

func TestTheScheduleRests(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		r.must(r.collections.Stop(r.Context(), "docs"))
		r.settle()
		r.want("stopped", 1)
		r.off(day(2000, time.March, 1, 12))
		r.want("stopped, after a restart", 1)
		r.state("docs", collection.Active)
		r.want("active again", 1, "scheduled docs Apr 3 02:00")
		r.state("docs", collection.Later)
		r.want("for later", 1)
		r.off(day(2000, time.September, 1, 12))
		r.want("for later, when it was due", 1)
		r.state("docs", collection.Active)
		r.want("active again, and late", 1, "scheduled docs Sep 2 02:00")

		r.scan("docs")
		r.want("without files", 1)
		r.scan("docs", 10)
		r.want("with files", 1, "scheduled docs Sep 2 02:00")
	})
}

// Only a collection without a tape can be deleted or get another kind. It has a schedule if the
// user has cancelled its first snapshot.
func TestWithoutATape(t *testing.T) {
	t.Parallel()
	archive := collection.Archive
	for name, change := range map[string]func(*rig){
		"deleted":      func(r *rig) { r.must(r.collections.Delete(r.Context(), "docs")) },
		"another kind": func(r *rig) { r.update("docs", collection.Changes{Kind: &archive}) },
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				r.how = waits
				r.begin()
				r.create("docs", 3)
				r.want("the first one", 0, "waiting docs")
				r.to(day(2000, time.January, 3, 12))
				must(r.engine.Cancel(r.Context(), r.only().ID))
				r.settle()
				r.want("after it was cancelled", 0, "scheduled docs Apr 3 02:00")
				if one := r.only(); len(one.Tapes) != 0 {
					t.Errorf("a job months ahead has been promised %v", one.Tapes)
				}
				change(r)
				r.settle()
				if all := r.unfinished(); len(all) > 0 {
					t.Errorf("the jobs %+v are left", all)
				}
			})
		})
	}
}

// Nothing begins before the user has begun.
func TestFirstSnapshot(t *testing.T) {
	t.Parallel()
	inSetup(t, func(r *rig) {
		r.how = waits
		r.create("docs", 3)
		r.want("during the setup", 0)
		r.must(r.setup.End(r.Context()))
		r.settle()
		r.want("before the first tape", 0)
		r.must(r.library.SetBlankTapes(r.Context(), 0))
		r.begin()
		r.want("without a blank tape", 0)
		r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(r.Context()) }))
		r.must(r.library.SetBlankTapes(r.Context(), 1))
		r.settle()
		r.want("with a catalog that came back from the tapes", 0)
		layout := must(r.collections.Layout(r.Context()))
		for _, s := range layout.Sources() {
			r.must(r.catalog.SetSeen(r.Context(), []int64{s.ID}))
		}
		r.must(r.library.SetBlankTapes(r.Context(), 2))
		r.settle()
		r.want("with one", 0, "waiting docs")
		if j := r.only(); j.ScheduledAt != nil || !j.Automatic || len(j.Tapes) != 1 {
			t.Errorf("the first job is %+v", j)
		}
	})
}

// A catalog that was read back from the tapes has snapshots before the setup ends, and a date of
// one can have passed long ago.
func TestNotDuringTheSetup(t *testing.T) {
	t.Parallel()
	inSetup(t, func(r *rig) {
		r.begin()
		r.create("docs", 3)
		must(r.engine.Queue(r.Context(), archiving.SnapshotSpec("docs")))
		r.settle()
		r.want("during the setup", 1)
		r.off(day(2000, time.May, 20, 15))
		r.want("the date has passed", 1)
		r.must(r.setup.End(r.Context()))
		r.settle()
		r.want("after the setup", 1, "scheduled docs May 21 02:00")
	})
}

// A snapshot by hand counts like one of the schedule.
func TestByHand(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		r.to(day(2000, time.January, 5, 12))
		id := r.only().ID
		must(r.engine.RunNow(r.Context(), id))
		r.settle()
		r.want("run early", 2, "scheduled docs Apr 5 02:00")
		if next := r.only().ID; next == id {
			t.Error("the same job is there twice")
		}

		// Another one cannot be added next to a scheduled one; the app runs that one early.
		_, err := r.engine.Queue(r.Context(), archiving.SnapshotSpec("docs"))
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || f.Details["job"] != r.only().ID {
			t.Errorf("Queue = %v", err)
		}
	})
}

// A snapshot that does not come about neither begins again at once nor ends the schedule.
func TestWithoutASnapshot(t *testing.T) {
	t.Parallel()
	due := day(2000, time.April, 3, 2)
	cancel := func(r *rig) { must(r.engine.Cancel(r.Context(), r.only().ID)); r.settle() }
	for _, tt := range []struct {
		name string
		how  ending
		do   func(*rig)
		want string
		// skipped is the time without a snapshot that the page names, to the minute.
		skipped time.Time
	}{
		{"cancelled on its day", waits, func(r *rig) { r.to(due); cancel(r) }, "scheduled docs Jul 3 02:00", due},
		{"cancelled days later", waits, func(r *rig) { r.to(due); r.off(day(2000, time.April, 10, 9)); cancel(r) }, "scheduled docs Jul 10 02:00", day(2000, time.April, 10, 9)},
		{"failed", fails, func(r *rig) { r.to(due) }, "scheduled docs Jul 3 02:00", due},
		{"done without one", none, func(r *rig) { r.to(due) }, "scheduled docs Jul 3 02:00", due},
		// The turn is skipped, and the next one is three months after it.
		{"cancelled before its day", takes, cancel, "scheduled docs Jul 3 02:00", due},
		{"removed before its day", takes, func(r *rig) { r.must(r.engine.Remove(r.Context(), r.only().ID)); r.settle() }, "scheduled docs Jul 3 02:00", due},
		// This one was additional, so the date stays.
		{"run early and cancelled", waits, func(r *rig) {
			r.to(day(2000, time.January, 8, 12))
			must(r.engine.RunNow(r.Context(), r.only().ID))
			r.settle()
			cancel(r)
		}, "scheduled docs Apr 3 02:00", time.Time{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, func(r *rig) {
				docs(r, 3, day(2000, time.January, 3, 12))
				r.how = tt.how
				tt.do(r)
				r.want("at once", 1, tt.want)
				r.off(time.Now().Add(48 * time.Hour))
				r.want("after a restart", 1, tt.want)
				skipped := func(when string, want time.Time) {
					if got, err := r.collections.SkippedSnapshot(r.Context(), "docs"); err != nil || got.Sub(want).Abs() > time.Minute {
						t.Errorf("%s, the turn without a snapshot is %v, %v, want %v", when, got, err, want)
					}
				}
				skipped("after a restart", tt.skipped)
				r.how = takes
				next := *r.only().ScheduledAt
				r.to(next)
				r.want("the next time", 2, "scheduled docs "+next.AddDate(0, 3, 0).Format("Jan 2 15:04"))
				skipped("after the next snapshot", time.Time{})
			})
		})
	}
}

// Whoever removes one turn after the other, gets what he wants.
func TestRemovedAgainAndAgain(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 6, day(2000, time.January, 3, 12))
		for range 4 {
			r.must(r.engine.Remove(r.Context(), r.only().ID))
			r.settle()
		}
		if at := r.only().ScheduledAt; !at.Equal(day(2002, time.July, 3, 2)) {
			t.Errorf("the next one is at %v", at)
		}
	})
}

// A snapshot from a clock that was years ahead does not keep the next one away.
func TestWrongClock(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		r.ahead = 30 * 365 * 24 * time.Hour
		must(r.engine.RunNow(r.Context(), r.only().ID))
		r.settle()
		r.want("the last one is from the future", 2, "scheduled docs Apr 3 02:00")
	})
}

// The job says what it would do now, also months ahead, and reserves nothing.
func TestTheJobFollows(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		is := func(when, title string, bytes int64, tapes ...string) {
			t.Helper()
			j := r.only()
			if j.Title != title || j.Progress == nil || j.Progress.Total.Bytes != bytes*gb || len(j.Tapes) != len(tapes) || len(tapes) > 0 && j.Tapes[0] != tapes[0] {
				t.Errorf("%s: %q with %v of %+v", when, j.Title, j.Tapes, j.Progress)
			}
		}
		r.scan("docs", 10, 20, 31)
		waiting := r.get("docs").Statistics.WaitingBytes / gb
		is("after a scan", "docs: snapshot → Vol. 1", waiting, "T002")
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Fill("T002") }))
		r.settle()
		is("without room", "docs: snapshot → Vol. 2", 61)
		if blank, err := r.library.BlankTapes(r.Context()); err != nil || blank.Promised != 0 {
			t.Errorf("%d blank tapes are promised, %v", blank.Promised, err)
		}

		// Another job has the drive, so this one only joins the queue. It gets the number that
		// nobody could promise it before.
		id := r.only().ID
		r.how = waits
		r.create("media", 3)
		must(r.engine.RunNow(r.Context(), id))
		r.settle()
		if j := must(r.engine.Get(r.Context(), id)); j.State != job.Queued || !slices.Equal(j.Tapes, []string{"T004"}) {
			t.Errorf("in the queue, the job is %s with %v", j.State, j.Tapes)
		}
	})
}

// A drive that writes nothing is no reason to forget the date.
func TestWithoutADrive(t *testing.T) {
	with(t, func(r *rig) {
		docs(r, 3, day(2000, time.January, 3, 12))
		r.must(r.collections.Stop(r.Context(), "docs"))
		r.settle()
		r.drives.Set()
		r.state("docs", collection.Active)
		if all := r.unfinished(); len(all) != 0 {
			t.Errorf("without a drive there are %+v", all)
		}
		if at := r.get("docs").NextSnapshot; !at.Equal(day(2000, time.April, 3, 2)) {
			t.Errorf("the next one is at %v", at)
		}
		r.drives.Set(r.drive)
		r.bus.Publish(events.DriveUpdated{})
		r.settle()
		r.want("with a drive", 1, "scheduled docs Apr 3 02:00")
	})
}
