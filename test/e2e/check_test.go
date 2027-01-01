package e2e

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const checkURL = "/api/v1/tapes/T001/check"

// check adds the check of T001 with the button, and returns the number of its job.
func (s *scenario) check() int64 {
	s.t.Helper()
	return send[api.Job](s, http.MethodPost, checkURL, nil).ID
}

// outside does something to a tape that nobody can do while a drive has it.
func (s *scenario) outside(tp *fake.Tape, change func() error) {
	s.t.Helper()
	s.drive.eject()
	s.must(change())
	s.insert(tp)
}

// failed returns the problem that a check has opened.
func (s *scenario) failed() api.Problem {
	s.t.Helper()
	open := s.problems()
	if len(open) != 1 || open[0].Kind != app.ProblemTapeCheck || open[0].Tape != "T001" || open[0].Check == nil || !slices.Equal(open[0].Actions, []string{problem.CheckAgain}) {
		s.t.Fatalf("the open problems are %+v, want one about the check of T001", open)
	}
	return open[0]
}

// toCheck returns why tapes have to be checked that have no job for that.
func (s *scenario) toCheck() (all []string) {
	s.t.Helper()
	for _, n := range get[[]api.NotQueued](s, "/api/v1/jobs/not-queued") {
		if n.Kind == "check" {
			all = append(all, n.Tape+" "+string(n.Reason))
		}
	}
	return all
}

// A tape is right. Nothing is written to it, also when the power is cut in between.
func TestCheckOfATape(t *testing.T) {
	t.Parallel()
	onTwoGenerations(t, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		check := s.untouched(tp)
		s.pass(time.Hour)

		s.drive.eject()
		job := s.check()
		s.refused("conflict", checkURL, nil)
		s.waitFor(job, "tape", "T001")
		s.insert(tp)
		s.wait(job, "verify")
		s.cutPower()
		s.wait(job, "done")
		check()
		one := get[api.Tape](s, "/api/v1/tapes/T001")
		if one.LastCheckAt == nil || one.FailedCheckAt != nil || one.Suspect || one.State != library.StateOpen || !one.NextCheckAt.Equal(one.LastCheckAt.AddDate(1, 0, 0)) {
			t.Errorf("after the check, the tape is %+v", one)
		}
		if open := s.problems(); len(open) > 0 {
			t.Errorf("the open problems are %+v", open)
		}
		s.wantArchived(games)

		// The tape gets more as before.
		s.nas.games("games", 4)
		s.scan()
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
		s.checkTapes()
	})
}

// Moving a tape by hand is allowed while a job needs it; the job keeps waiting for that tape.
func TestMoveATapeNeededByAJob(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.write("games/disc.iso", []byte("a small disc image"))
		games := s.collectSmall("Games", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		s.drive.eject()
		send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Family house"})
		id := s.check()
		s.waitFor(id, "tape", "T001")

		move := func(place string) api.Tape {
			t.Helper()
			one := get[api.Tape](s, "/api/v1/tapes/T001")
			return send[api.Tape](s, http.MethodPatch, "/api/v1/tapes/T001", object{"version": one.Version, "place": place})
		}
		away := move("family-house")
		if away.Place != "family-house" {
			t.Fatalf("the tape was moved to %q", away.Place)
		}
		s.pass(3 * time.Second)
		waiting := s.waitFor(id, "tape", "T001")
		if waiting.Wait.Tape != "T001" || !slices.Equal(waiting.Tapes, []string{"T001"}) {
			t.Fatalf("the job no longer waits for T001: %+v", waiting)
		}
		stillAway := get[api.Tape](s, "/api/v1/tapes/T001")
		if stillAway.Place != "family-house" || !reflect.DeepEqual(stillAway.LastCheckAt, away.LastCheckAt) {
			t.Errorf("the waiting job changed the tape: before %+v, after %+v", away, stillAway)
		}
		move("home")
		s.insert(tp)
		s.wait(id, "done")
		s.wantArchived(games)
	})
}

// Two files cannot be read. The NAS has one of them, and the other one is nowhere else. It was
// only the drive, so the next check takes everything back.
func TestCheckFindsUnreadableFiles(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const one, two = "games/Game 01 (Europe)/disc.iso", "games/Game 02 (Europe)/disc.iso"
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp, lost := s.first(games), s.file(games, two)
		s.must(os.Remove(s.nas.path(two)))
		s.scan()
		s.outside(tp, func() error { return tp.MakeUnreadable(one, 700_000) })
		s.outside(tp, func() error { return tp.Corrupt(two, 500_000) })
		check := s.untouched(tp)

		s.wait(s.check(), "done")
		check()
		p := s.failed()
		if *p.Check != (api.CheckFacts{Files: 61, Unreadable: 2, OnNAS: 1, Lost: 1}) {
			t.Errorf("the problem says %+v", *p.Check)
		}
		list := func(query string) (all []string) {
			for _, f := range get[struct{ Items []api.UnreadableFile }](s, "/api/v1/tapes/T001/unreadable"+query).Items {
				all = append(all, fmt.Sprintf("%s %v %d", strings.TrimPrefix(f.Path, s.nas.root+"/"), f.OnNAS, len(f.Tapes)))
			}
			return all
		}
		if got := list(""); !slices.Equal(got, []string{one + " true 0", two + " false 0"}) {
			t.Errorf("the list is %v", got)
		}
		if got := list("?lost=true"); !slices.Equal(got, []string{two + " false 0"}) {
			t.Errorf("nowhere else are %v", got)
		}
		s.wantSuspect("T001")
		failedAt := func() *time.Time {
			t.Helper()
			return get[api.Tape](s, "/api/v1/tapes/T001").FailedCheckAt
		}
		first := failedAt()
		if first == nil {
			t.Error("the tape does not say that its check has failed")
		}
		if got := s.waiting(games); !slices.Equal(got, []string{one}) {
			t.Errorf("after the check, %v wait", got)
		}
		if got := s.toCheck(); !slices.Equal(got, []string{"T001 suspect"}) {
			t.Errorf("to check are %v", got)
		}
		if plan := send[api.ArchivePlan](s, http.MethodPost, "/api/v1/collections/"+games+"/archive?dry_run=true", object{"force": true}); plan.Volume.Tape == nil || *plan.Volume.Tape == "T001" {
			t.Errorf("the file that cannot be read would go to the same tape again: %+v", plan.Volume)
		}

		// Whoever gives up on the tape need not read it again: the plan for a new one knows what
		// the check has found.
		left := func() api.TapeDamage {
			t.Helper()
			plan := get[api.RecoveryPlan](s, "/api/v1/tapes/T001/recovery-plan")
			d := plan.Damage
			if d == nil || d.Readable.Files != plan.Files.Files-2 || d.Unreadable.Files != 2 || d.NotRead.Files != 0 || d.OnNAS.Files != 1 || d.Nowhere.Files != 1 || d.OnlyHere.Files+d.OnTapes.Files != 0 {
				t.Fatalf("of %d files on the tape, the plan says %+v", plan.Files.Files, d)
			}
			return *d
		}
		found := left()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": library.Damaged})
		if now := left(); !reflect.DeepEqual(now, found) {
			t.Errorf("after the tape was marked as damaged, the plan says %+v, want %+v", now, found)
		}
		if now := failedAt(); !reflect.DeepEqual(now, first) {
			t.Errorf("after the tape was marked as damaged, its check failed at %v, want %v", now, first)
		}

		// The next check is the answer, and has to find the same as long as the fault is there.
		again := func() int64 {
			t.Helper()
			send[api.Problem](s, http.MethodPost, resolve(p.ID), object{"action": problem.CheckAgain})
			s.refused("conflict", resolve(p.ID), object{"action": problem.CheckAgain})
			jobs := s.unfinished()
			if len(jobs) != 1 || jobs[0].Kind != "check" || len(s.toCheck()) > 0 {
				t.Fatalf("after Check again, there are the jobs %+v", jobs)
			}
			return jobs[0].ID
		}
		s.wait(again(), "done")
		if next := s.failed(); next.ID == p.ID || *next.Check != *p.Check {
			t.Errorf("the second check says %+v", *next.Check)
		}
		if now := failedAt(); now == nil || !now.After(*first) {
			t.Errorf("the second check failed at %v, the first one at %v", now, first)
		}
		p = s.failed()
		s.outside(tp, tp.ClearFaults)
		s.wait(again(), "done")
		if open := s.problems(); len(open) > 0 {
			t.Errorf("after the last check, the open problems are %+v", open)
		}
		if got := list(""); len(got) > 0 {
			t.Errorf("after the last check, the list is %v", got)
		}
		s.wantSuspect()
		s.wantArchived(games)
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != library.StateFull || one.LastCheckAt == nil || one.FailedCheckAt != nil {
			t.Errorf("the tape that was closed is %+v", one)
		}
		s.restore(object{"files": []object{{"id": lost}}, "to": s.nas.root})
		s.checkTapes()
	})
}

// The folder in which the tape describes itself is checked too. No file is in danger then.
func TestCheckFindsADamagedDescription(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		s.outside(tp, func() error { return tp.Corrupt("_tapeshelf/manifest.csv.zst", 20) })
		job := s.check()
		s.wait(job, "done")
		if p := s.failed(); !p.Check.Description || p.Check.Unreadable != 0 {
			t.Errorf("the problem says %+v", *p.Check)
		}
		s.wantLog(job, "The description of T001", "is not what was written")
		s.wantSuspect("T001")
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.FailedCheckAt == nil {
			t.Errorf("the tape does not say that its check has failed: %+v", one)
		}
		s.wantWaiting(games, 0)
	})
}

// A check becoming due is a reminder, even while the tape is already in the drive.
func TestDueCheckWaitsForTheUser(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("Games", collection.Archive, "games")
		s.scan()
		s.first(games)
		before := get[api.Tape](s, "/api/v1/tapes/T001")
		if before.NextCheckAt == nil || len(s.toCheck()) != 0 {
			t.Fatalf("before the due date the tape is %+v, reminders %v", before, s.toCheck())
		}
		// Stop pollers during the long jump; the full server catches up when it starts again.
		s.must(s.process.stop())
		time.Sleep(time.Until(*before.NextCheckAt) + time.Minute)
		s.process = newProcess(s, s.process.dir)
		s.process.start()
		s.pass(10 * time.Second)
		after := get[api.Tape](s, "/api/v1/tapes/T001")
		if after.State != library.StateCheckDue || after.LastCheckAt != nil {
			t.Errorf("the due tape was checked by itself: %+v", after)
		}
		if got := s.toCheck(); !slices.Equal(got, []string{"T001 check_due"}) {
			t.Errorf("the reminders are %v, want T001 check_due", got)
		}
		// Look at the queue and the history: an automatic check could already have ended.
		for _, j := range get[struct{ Items []api.Job }](s, "/api/v1/jobs").Items {
			if j.Kind == "check" {
				t.Errorf("a check was added without the user: %+v", j)
			}
		}
		s.wantArchived(games)
	})
}

// The power was gone while a tape was written, and the tape has no end of data. It is damaged as soon as it is
// in the drive, and a check that reads everything on it changes nothing about that.
func TestCheckOfATapeWithoutAnEndOfData(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		s.drive.eject()
		s.must(s.drive.TakeOut())
		jobtest.LoseEnd(t, s.shelf, tp)
		s.insert(tp)
		s.pass(time.Minute)
		want := func(when string) {
			t.Helper()
			if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "damaged" || !one.NoEnd || one.LastCheckAt != nil {
				t.Errorf("%s, the tape is %+v", when, one)
			}
		}
		want("in the drive")
		check := s.untouched(tp)
		s.wait(s.check(), "done")
		want("after a check")
		check()
	})
}

// The power was gone during a session that the catalog knows nothing about, and a check finds a file of it. The file
// counts and can be restored, and the next files go to another tape, so no repair of this one can cost it.
func TestACheckClosesATapeThatWasNotUnmounted(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		s.drive.eject()
		s.must(s.drive.TakeOut())
		content, changed := []byte("synced, and never unmounted"), time.Now().Add(-time.Hour).Truncate(time.Second)
		jobtest.NotUnmounted(t, s.shelf, tp, func(h *jobtest.Hand) {
			h.Put("games/late.txt", changed, content)
			s.must(h.Volume.Sync())
		})
		s.must(tp.SetWriteProtected(true))
		s.must(s.library().Change(t.Context(), func(tx *library.Tx) error { return tx.SetUnlisted("T001", true) }))
		s.insert(tp)
		check := s.untouched(tp)
		id := s.check()
		s.wait(id, "done")
		s.wantLog(id, "So T001 is closed: it gets no more files")
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != "full" {
			t.Errorf("after the check, the tape is %+v", one)
		}
		known, err := catalog.New(s.process.store).FilesAt(t.Context(), games, []string{"games/late.txt"})
		s.must(err)
		s.restore(object{"files": []object{{"id": known["games/late.txt"].ID}}, "to": s.nas.path("restore/mine")})
		s.wantSame("restore/mine/games/late.txt", content, changed)

		s.drive.eject()
		s.must(s.drive.TakeOut())
		check()
		s.must(tp.SetWriteProtected(false))
		check = s.untouched(tp)
		s.nas.games("games", 3)
		s.scan()
		s.insert(tp)
		write := s.archive(games)
		s.waitFor(write, "blank_tape", "")
		check()
		s.swap(s.blank())
		s.wait(write, "done")
		check()
	})
}
