package e2e

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// formatting waits until a drive has begun to format a tape.
func (s *scenario) formatting(tp *fake.Tape) {
	s.t.Helper()
	for range 10_000 {
		if tp.State().Content == tape.ContentOther {
			return
		}
		s.pass(100 * time.Millisecond)
	}
	s.t.Fatal("nobody formats the tape " + tp.ID())
}

// usedElsewhere makes a volume of somebody else out of a tape that is in no drive, with a file that
// exists nowhere else.
func (s *scenario) usedElsewhere(tp *fake.Tape) {
	s.t.Helper()
	ctx := s.t.Context()
	other, err := s.shelf.AddDrive(fake.DriveOptions{Serial: "ELSEWHERE", Generation: s.generation, Speed: fake.Instant})
	s.must(err)
	s.must(errors.Join(other.Insert(tp), other.Load(ctx)))
	status, err := other.Status(ctx)
	s.must(err)
	s.must(errors.Join(other.Erase(ctx, status.Tape.Cartridge), other.Format(ctx, tape.FormatOptions{Name: "HOLIDAYS", Barcode: "HOLI00L5"})))
	v, err := other.Mount(ctx, tape.ReadWrite)
	s.must(err)
	w, err := v.Create(ctx, "holidays.jpg", time.Time{})
	s.must(err)
	_, err = w.Write([]byte("the only copy"))
	s.must(errors.Join(err, w.Close(), v.Unmount(), other.Eject(), other.TakeOut()))
}

// Something else ends LTFS while a job formats its tape. The job goes on, but it erases nothing without
// a question: it cannot know who has written what is on the tape now.
func TestLTFSEndsDuringTheFormat(t *testing.T) {
	t.Parallel()
	for _, inside := range []string{"the same tape", "a foreign volume on the same cartridge", "another cartridge", "another blank cartridge"} {
		t.Run(inside, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				games := s.games()
				tp := s.blank()
				s.insert(tp)
				id := s.archive(games)
				s.formatting(tp)
				s.drive.EndLTFS()
				now := tp // in the drive when the job goes on
				if inside != "the same tape" {
					s.must(s.drive.PullOut())
				}
				switch inside {
				case "a foreign volume on the same cartridge":
					s.usedElsewhere(tp)
				case "another cartridge":
					now = s.someoneElses()
				case "another blank cartridge":
					now = s.blank()
				}
				left, first := s.untouched(now), s.untouched(tp)
				if now != tp || inside == "a foreign volume on the same cartridge" {
					s.insert(now)
				}
				if inside == "another blank cartridge" {
					s.wait(id, "done") // as with every blank tape
					first()
					s.wantArchived(games)
					return
				}
				j := s.waitFor(id, "decision", "Type ERASE")
				s.pass(10 * time.Minute)
				left()
				first()
				if inside == "the same tape" {
					s.wantLog(id, "was interrupted, so it is not blank any more.")
					send[api.Problem](s, "POST", resolve(*j.Problem), erase)
				} else {
					s.drive.eject()
					s.insert(s.blank())
				}
				s.wait(id, "done")
				if inside != "the same tape" {
					left()
				}
				s.wantArchived(games)
			})
		})
	}
}

// LTFS ends three times at the same place, in the NAS or in another computer. The job stops, and the
// pages say what has happened and do not blame the cable of the drive.
func TestLTFSEndsThreeTimes(t *testing.T) {
	t.Parallel()
	for _, where := range []string{"in the NAS", "in another computer"} {
		t.Run(where, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				d := s.drive
				if where == "in another computer" {
					garage := s.computerWith("GARAGE")
					s.onlyThere(garage)
					d = garage.drive
				}
				games := s.games()
				d.insert(s.blank())
				id := s.archive(games)
				for range 3 {
					s.waitUntil(id, "the beginning of write", func(j api.Job) bool {
						return j.State == job.Running && slices.ContainsFunc(j.Steps, func(at api.JobStep) bool {
							return at.Name == job.StepWrite && at.State == job.StepRunning
						})
					})
					d.EndLTFS()
					jobtest.Settle()
				}
				p := s.problem(id, problem.DriveGone)
				const says = "LTFS, the program that works with the tape, ended 3 times at the same place of the job"
				if !strings.Contains(p.Message, says) || strings.Contains(p.Message, "cable") {
					t.Errorf("the problem says %q", p.Message)
				}
				s.wantPage("/jobs", says)
				s.wantPage("/problems", "LTFS ended several times", says)
				s.answer(p, problem.Continue)
				s.wait(id, "done")
				s.wantArchived(games)
			})
		})
	}
}
