package app

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// A check is due a year after the tape was written or checked, and at once for a suspect one.
// Nobody checks a tape that is lost.
func TestChecksDue(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, bus := storetest.New(t), events.New()
		tapes := newLibrary(t, st, bus)
		cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_CHECK_EVERY_MONTHS=12"})
		if err != nil {
			t.Fatal(err)
		}
		current, err := settings.Open(t.Context(), cfg, st)
		if err != nil {
			t.Fatal(err)
		}
		a := &App{library: tapes, jobs: job.New(job.Config{Store: st, Bus: bus}), catalog: catalogUse{catalog: catalog.New(st)}, settings: current}
		do := func(change func(*library.Tx) error) {
			t.Helper()
			if err := tapes.Change(t.Context(), change); err != nil {
				t.Fatal(err)
			}
		}
		want := func(when string, want ...string) {
			t.Helper()
			due, err := a.ChecksDue(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range due {
				got = append(got, c.ID)
				if c.At != "" || c.Takes < 2*time.Minute || c.Every != 12 {
					t.Errorf("%s: the check is %+v", when, c)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s, the checks of %v are due, want %v", when, got, want)
			}
		}
		begin := time.Now()
		want("at first")
		time.Sleep(time.Until(begin.AddDate(1, 0, 0)) - time.Minute)
		want("a minute before")
		time.Sleep(time.Minute)
		want("after a year", "T001")
		do(func(tx *library.Tx) error { return tx.Checked("T001") })
		want("after the check")
		time.Sleep(time.Until(begin.AddDate(2, 0, 0)) + time.Minute)
		want("after another year", "T001")

		do(func(tx *library.Tx) error { return tx.Lose("T001") })
		want("while it is lost")
		do(func(tx *library.Tx) error { return tx.Find("T001") })
		want("when it is found", "T001")
		do(func(tx *library.Tx) error { return tx.Checked("T001") })

		// Another tape is written now, and suspect a day later, so it comes first.
		do(func(tx *library.Tx) error {
			begun, err1 := tx.Begin(2, tape.Tape{Generation: 5})
			_, err2 := tx.Formatted(2, tape.VolumeInfo{UUID: "v", Barcode: begun.Barcode}, tape.Usage{Capacity: 1500, Free: 100})
			return errors.Join(err1, err2, tx.Written("T002", tape.Usage{Capacity: 1500, Free: 100}))
		})
		time.Sleep(24 * time.Hour)
		do(func(tx *library.Tx) error { return tx.CheckFailed("T002") })
		want("with a suspect tape", "T002")
		time.Sleep(366 * 24 * time.Hour)
		want("with both", "T002", "T001")
	})
}

func TestDueChecks(t *testing.T) {
	long, longer := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	due := func(id, place string, since *time.Time, suspect bool) library.Tape {
		return library.Tape{ID: id, Place: place, State: library.StateCheckDue, NextCheckAt: since, Suspect: suspect, Generation: 5, Usage: tape.Usage{Capacity: 1_400_000_000_000}}
	}
	all := []library.Tape{
		due("T001", "home", &long, false), {ID: "T002", State: library.StateOpen}, due("T003", "home", &longer, false),
		due("T101", "office", &long, true), due("T005", "home", &longer, false),
	}
	places := []library.Place{{ID: "home", Name: "Home", HasDrive: true}, {ID: "office", Name: "Office"}}
	jobs := []job.Job{{Kind: checking.Name, Tapes: []string{"T005"}}, {Kind: "restore", Tapes: []string{"T001"}}}
	var got []string
	for _, c := range DueChecks(all, jobs, places) {
		got = append(got, fmt.Sprint(c.ID, " ", c.At, " ", c.Takes.Round(time.Hour)))
	}
	if want := []string{"T101 Office 3h0m0s", "T003  3h0m0s", "T001  3h0m0s"}; !slices.Equal(got, want) {
		t.Errorf("due are %q, want %q", got, want)
	}
}

// A large failed check keeps its recorded facts; exactly 20,000 still gets current facts.
func TestLargeFailedCheckKeepsStoredFacts(t *testing.T) {
	t.Parallel()
	for _, unreadable := range []int64{20_000, 20_001} {
		t.Run(fmt.Sprint(unreadable), func(t *testing.T) {
			t.Parallel()
			st, bus := storetest.New(t), events.New()
			a := &App{store: st, library: newLibrary(t, st, bus)}
			// The catalog has no unreadable files now, so a fresh lookup differs from the check.
			facts := problem.CheckFacts{Files: 30_000, Unreadable: unreadable, OnNAS: unreadable - 1, Lost: 1}
			var id int64
			if err := st.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
				id, err = problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: "T001", Facts: facts}, time.Now())
				return err
			}); err != nil {
				t.Fatal(err)
			}
			p, err := a.Problem(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if p.ResolvedAt != nil || p.Check != facts {
				t.Fatalf("the open problem is %+v, want the stored facts %+v", p, facts)
			}
			if unreadable > 20_000 {
				if p.CheckNow != nil {
					t.Errorf("the large check looked up current facts: %+v", p.CheckNow)
				}
			} else if p.CheckNow == nil || p.CheckNow.Unreadable != 0 {
				t.Errorf("at the limit, current facts are %+v, want no unreadable files in this catalog", p.CheckNow)
			}
		})
	}
}
