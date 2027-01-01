package e2e

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// These scenarios are about jobs that stop or wait because something went wrong. After every
// answer, the catalog and all tapes agree.

// problems returns the open ones, the newest first.
func (s *scenario) problems() []api.Problem {
	s.t.Helper()
	return get[struct{ Items []api.Problem }](s, "/api/v1/problems?open=true").Items
}

// problem waits until a job has a problem of a kind, and checks that it can be answered.
func (s *scenario) problem(id int64, kind problem.Kind) api.Problem {
	s.t.Helper()
	j := s.waitUntil(id, fmt.Sprintf("a problem %s", kind), func(j api.Job) bool {
		return j.Problem != nil && (j.State == "stopped" || j.State == "waiting")
	})
	p := get[api.Problem](s, fmt.Sprint("/api/v1/problems/", *j.Problem))
	if p.Kind != app.ProblemKind(kind) || p.Job == nil || *p.Job != id || p.ResolvedAt != nil || p.Message == "" || !slices.Equal(p.Actions, kind.Actions()) {
		s.t.Fatalf("job %d has the problem %+v, want %s", id, p, kind)
	}
	if open := s.problems(); !slices.ContainsFunc(open, func(one api.Problem) bool { return one.ID == p.ID }) {
		s.t.Errorf("the list of open problems is %+v, without %d", open, p.ID)
	}
	return p
}

// answer sends an action, and the same one from a second window.
func (s *scenario) answer(p api.Problem, action string) {
	s.t.Helper()
	for _, other := range []string{problem.ActionErase, problem.CheckAgain, "cancel"} {
		s.refused("bad_request", resolve(p.ID), object{"action": other, "confirm": "ERASE"})
	}
	if after := send[api.Problem](s, http.MethodPost, resolve(p.ID), object{"action": action}); after.ResolvedAt == nil || after.Action != action || len(after.Actions) > 0 {
		s.t.Errorf("after %s, the problem is %+v", action, after)
	}
	for _, late := range p.Actions {
		s.refused("conflict", resolve(p.ID), object{"action": late})
	}
}

// addsToOnlyCopy waits until a job asks whether it may add to a tape with files that exist nowhere else, and lets it. The
// next jobs do not ask about this tape.
func (s *scenario) addsToOnlyCopy(id int64, tape string) {
	s.t.Helper()
	p := s.problem(id, problem.OnlyCopy)
	if p.Tape != tape || p.OnlyCopy == nil || p.OnlyCopy.Files == 0 {
		s.t.Errorf("the question is %+v with %+v, want it for %s", p, p.OnlyCopy, tape)
	}
	s.answer(p, problem.Continue)
}

// unmount leaves an empty folder where a share was, until mount is called.
func (s *scenario) unmount(folder string) (mount func()) {
	s.t.Helper()
	s.must(os.Rename(s.nas.path(folder), s.nas.path("elsewhere")))
	s.must(os.Mkdir(s.nas.path(folder), 0o755))
	return func() {
		s.t.Helper()
		s.must(os.Remove(s.nas.path(folder)))
		s.must(os.Rename(s.nas.path("elsewhere"), s.nas.path(folder)))
	}
}

// wantSuspect compares the tapes that a check has to read before restores rely on them.
func (s *scenario) wantSuspect(want ...string) {
	s.t.Helper()
	var got []string
	for _, k := range get[[]api.Tape](s, "/api/v1/tapes") {
		if k.Suspect {
			got = append(got, k.ID)
			if k.State != library.StateCheckDue || k.NextCheckAt == nil {
				s.t.Errorf("the suspect tape is %+v", k)
			}
		}
	}
	if !slices.Equal(got, want) {
		s.t.Errorf("%v are suspect, want %v", got, want)
	}
}

// The share does not come back for a whole night. The job has stopped by then, and the user
// finishes it without the files. They wait, and nothing asks for a tape because of them.
func TestFinishWithoutAShare(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		one := s.nas.games("games", 1).Bytes
		s.nas.games("more", 1)
		games := s.collectSmall("PS5", collection.Archive, "games", "more")
		// From now on, each new game is enough for a job that begins by itself.
		s.change(games, object{"start_volume_at_bytes": one / 2})
		s.scan()
		tp := s.first(games)
		s.wantArchived(games)

		s.nas.games("games", 3)
		s.nas.games("more", 3)
		s.drive.eject()
		s.scan()
		jobs := s.unfinished()
		if len(jobs) != 1 || !jobs[0].Automatic {
			t.Fatalf("after the scan, there are the jobs %+v", jobs)
		}
		job := jobs[0].ID
		mount := s.unmount("more") // and the other folder of the collection is there
		s.insert(tp)
		p := s.problem(job, problem.Source)
		if !strings.Contains(p.Message, s.nas.path("more")+" is not there or empty") {
			t.Errorf("the problem is %+v", p)
		}
		s.pass(5 * time.Hour)
		if j := s.job(job); j.State != "waiting" {
			t.Errorf("after five hours, the job is %s", j.State)
		}
		s.restart()
		s.pass(time.Hour)
		s.wait(job, "stopped")
		if same := s.problem(job, problem.Source); same.ID != p.ID || !strings.Contains(same.Message, "has tried again for 6 hours") {
			t.Errorf("after the last try, the problem is %+v, and was %+v", same, p)
		}
		s.answer(p, problem.FinishWithout)
		s.wait(job, "done")
		s.wantLog(job, "Finished without", "that could not be reached")
		s.checkTapes()
		s.checkDescribed()
		s.wantSuspect()
		const left = 2 * 20 // of the folder that is gone; an empty file is on the tape already
		s.wantWaiting(games, left)

		mount()
		s.drive.eject()
		s.scan()
		s.pass(12 * time.Hour)
		s.restart()
		s.pass(12 * time.Hour)
		s.wantNotQueued(games, collection.NotReached)
		s.wantWaiting(games, left)
		s.insert(tp)
		s.wait(s.archive(games), "done")
		s.wantArchived(games)
	})
}

// The first tape is described already when the second one cannot be written any more. A new
// process gets the answer.
func TestWriteErrorOnTheSecondTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 8) // three on the first tape, two before the error, three on the last one
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tapes := s.small(3)
		s.must(tapes[1].FailWritesAt(2_600_000))
		s.insert(tapes[0])
		job := s.archive(games)
		s.waitForBlank(job, 2)
		s.checkTapes()
		s.insert(tapes[1])
		p := s.problem(job, problem.WriteError)
		if p.Tape != "T002" || p.Drive != s.drive.id {
			t.Errorf("the problem is %+v", p)
		}
		s.claimsNothingWrong()
		s.wantSuspect("T002")
		s.restart()
		s.scan() // and no other job begins meanwhile
		if jobs := s.unfinished(); len(jobs) != 1 || jobs[0].ID != job {
			t.Errorf("there are the jobs %+v", jobs)
		}

		s.answer(p, problem.UseBlankTape)
		s.waitForBlank(job, 3)
		s.insert(tapes[2])
		s.wait(job, "done")
		s.wantWaiting(games, 0)
		s.claimsNothingWrong()
		s.wantSuspect("T002")
	})
}

// A file is wrong on the tape, and again when it was written a second time. A cancelled job
// takes the question with it.
func TestTapeDoesNotKeepAFile(t *testing.T) {
	t.Parallel()
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel %v", cancel), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				const disc = "games/Game 02 (Europe)/disc.iso"
				s.nas.games("games", 3)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				tp := s.blank()
				s.must(tp.MakeUnreadable(disc, 1_000_000))
				s.insert(tp)
				job := s.archive(games)
				s.wait(job, "verify")
				s.waitUntil(job, "the second try", func(j api.Job) bool {
					return len(j.Steps) == 7 && j.Steps[4].State == "running" && strings.HasPrefix(j.Steps[4].Detail, "Writing")
				})
				s.must(tp.MakeUnreadable(disc, 1_000_000))
				p := s.problem(job, problem.VerifyFailed)
				if p.Tape != "T001" || !strings.Contains(p.Message, "also when it was written again") {
					t.Errorf("the problem is %+v", p)
				}
				s.wantWaiting(games, 1)
				s.wantSuspect("T001")
				s.checkDescribed()
				if cancel {
					s.tell(job, "cancel")
					s.wait(job, "cancelled")
					s.refused("conflict", resolve(p.ID), object{"action": problem.UseBlankTape})
					s.wantWaiting(games, 1)
					s.wantSuspect("T001")
					return
				}
				s.answer(p, problem.UseBlankTape)
				s.waitForBlank(job, 2)
				s.insert(s.blank())
				s.wait(job, "done")
				s.wantWaiting(games, 0)
				s.checkDescribed()
				s.wantSuspect("T001")
			})
		})
	}
}

// A drive that asks for cleaning is a problem that nobody can answer. It is over when the
// drive was cleaned, with a job or without one.
func TestDirtyDriveIsAProblem(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.drive.RaiseAlert(tape.AlertCleanNow)
		s.pass(time.Minute)
		open := s.problems()
		if len(open) != 1 || open[0].Kind != app.ProblemDriveDirty || open[0].Drive != s.drive.id || open[0].Job != nil || len(open[0].Actions) > 0 {
			t.Fatalf("the open problems are %+v", open)
		}
		s.refused("conflict", resolve(open[0].ID), object{"action": "clean"})
		s.restart()
		s.pass(time.Minute)
		if again := s.problems(); len(again) != 1 || again[0].ID != open[0].ID {
			t.Errorf("after a restart, the open problems are %+v", again)
		}
		s.insert(s.tape(fake.TapeOptions{Cleaning: true}))
		s.pass(10 * time.Minute)
		if open := s.problems(); len(open) > 0 {
			t.Errorf("after the cleaning, the open problems are %+v", open)
		}
	})
}
