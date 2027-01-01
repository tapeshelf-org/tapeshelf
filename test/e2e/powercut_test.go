package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// The power fails at every step of a job. Afterwards every file is on a tape exactly once, the
// tapes and the catalog agree, and nothing that a sync has saved was written again. A normal
// run has a few of these moments, and the tier scale has all. The tests of package archiving
// do the same at every single operation of the drive, and cheaper.

// thorough is set by the tier scale.
var thorough bool

// some returns one of every few moments, beginning with first, or all for the tier scale.
func some[T any](all []T, first, every int) (chosen []T) {
	if thorough {
		return all
	}
	for i := first; i < len(all); i += every {
		chosen = append(chosen, all[i])
	}
	return chosen
}

// cut prepares a drive for a power cut.
type cut struct {
	name string
	set  func(d *drive)
}

// cutsIn returns a cut on both sides of every index that a job writes, and one after every
// step bytes of files.
func cutsIn(syncs int, bytes, step int64) (cuts []cut) {
	for n := 1; n <= syncs; n++ {
		cuts = append(cuts,
			cut{fmt.Sprintf("before index %d", n), func(d *drive) { d.PowerOffAtSync(n, fake.BeforeIndex) }},
			cut{fmt.Sprintf("after index %d", n), func(d *drive) { d.PowerOffAtSync(n, fake.AfterIndex) }})
	}
	for at := int64(1); at < bytes; at += step {
		cuts = append(cuts, cut{fmt.Sprintf("after %d bytes", at), func(d *drive) { d.PowerOffAfter(at) }})
	}
	return cuts
}

// check fails the test unless the job has asked after its power cut. It does not while the tape
// was being formatted, because then there is nothing on it.
func (c cut) check(t *testing.T, cuts, asked int) {
	t.Helper()
	want := 1
	if strings.HasSuffix(c.name, "index 1") || c.name == "after 1 bytes" {
		want = 0
	}
	if cuts != 1 || asked != want {
		t.Errorf("after %d power cuts, the job has asked %d times", cuts, asked)
	}
}

// finish follows a job to its end. It inserts the tapes when the job asks for them, starts
// everything again after each power cut, answers the question, and does then what comes next
// in after. It returns how often the power was gone and how often the job has asked.
func (s *scenario) finish(id int64, tapes []*fake.Tape, after ...func()) (cuts, asked int) {
	s.t.Helper()
	type place struct {
		tape string
		path string
	}
	saved := map[place]tape.Position{}
	next := 0
	for {
		j, err := s.follow(id, func(j api.Job) bool {
			blank := j.State == job.Waiting && j.Wait.Reason == job.ReasonBlankTape && j.TapeIndex == next+1
			return blank || j.State == job.Stopped || j.State == job.Done
		})
		switch {
		case s.process.power.Err() != nil:
			cuts++
			s.awaitPowerCut()
			for _, d := range s.differences() {
				// The tape may be ahead of the catalog now, and in the middle of a file.
				if !strings.Contains(d, "the catalog does not know the file") && !strings.Contains(d, "no tape has what follows") && !strings.Contains(d, "has made no tape") {
					s.t.Error(d)
				}
			}
			for _, t := range tapes {
				if t.State().Content != tape.ContentVolume {
					continue
				}
				files, err := t.Files()
				s.must(err)
				for _, f := range files {
					if !ontape.Own(f.Path) {
						saved[place{t.ID(), f.Path}] = f.Position
					}
				}
			}
			if cuts <= len(after) {
				after[cuts-1]()
			}
			continue
		case err != nil:
			s.t.Fatalf("the job does not end: %v\n%s", err, describeJob(j))
		}
		switch j.State {
		case job.Waiting:
			if next == len(tapes) {
				s.t.Fatalf("the job wants a tape more:\n%s", describeJob(j))
			}
			s.insert(tapes[next])
			next++
		case job.Stopped:
			asked++
			s.answer(s.problem(id, problem.PowerCut), problem.Continue)
		case job.Done:
			for _, t := range tapes {
				files, err := t.Files()
				s.must(err)
				for _, f := range files {
					if at, ok := saved[place{t.ID(), f.Path}]; ok && at == f.Position {
						delete(saved, place{t.ID(), f.Path})
					}
				}
			}
			for p := range saved {
				s.t.Errorf("%q was safe on %s at a power cut, and was written again or removed", p.path, p.tape)
			}
			if open := s.problems(); len(open) > 0 {
				s.t.Errorf("the open problems are %+v", open)
			}
			return cuts, asked
		}
	}
}

func TestPowerCutAnywhere(t *testing.T) {
	t.Parallel()
	for _, c := range some(cutsIn(5, 3_600_000, 450_000), 3, 8) {
		t.Run(c.name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 3)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				tp := s.blank()
				c.set(s.drive)
				job := s.archive(games)
				cuts, asked := s.finish(job, []*fake.Tape{tp})
				c.check(t, cuts, asked)
				s.wasInterrupted(job)
				s.wantArchived(games)
			})
		})
	}
}

// The parts of a file on two tapes, with a small file behind them.
func TestPowerCutInALargeFile(t *testing.T) {
	t.Parallel()
	for _, c := range some(cutsIn(14, 7_600_000, 950_000), 21, 15) {
		t.Run(c.name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.write("video/Wedding.mkv", noise("video", 7_000_000))
				s.nas.write("video/Extras/one.mkv", noise("one", 600_000))
				video := s.collect("Video", collection.Archive, "video")
				s.change(video, object{"keep_open_above_bytes": 0})
				s.scan()
				c.set(s.drive)
				cuts, asked := s.finish(s.archive(video), s.small(2))
				c.check(t, cuts, asked)
				s.wantArchived(video)
			})
		})
	}
}

// The power fails again while the job makes good what the first time has left.
func TestPowerCutAgain(t *testing.T) {
	t.Parallel()
	for _, c := range some(cutsIn(3, 0, 1), 1, 3) {
		t.Run(c.name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 3)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				s.drive.PowerOffAtSync(2, fake.AfterIndex)
				again := func() { c.set(s.drive) }
				if cuts, asked := s.finish(s.archive(games), []*fake.Tape{s.blank()}, again, again); cuts < 2 || asked != cuts {
					t.Errorf("after %d power cuts, the job has asked %d times", cuts, asked)
				}
				s.wantArchived(games)
			})
		})
	}
}

// interrupted is a job on which the power was cut right after its third sync.
func (s *scenario) interrupted() (games string, job int64, tp *fake.Tape) {
	s.t.Helper()
	s.nas.games("games", 3)
	games = s.collectSmall("PS5", collection.Archive, "games")
	s.scan()
	tp = s.blank()
	s.insert(tp)
	s.drive.PowerOffAtSync(3, fake.AfterIndex)
	job = s.archive(games)
	s.awaitPowerCut()
	return games, job, tp
}

func TestPowerCutQuestion(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, job, tp := s.interrupted()
		p := s.problem(job, problem.PowerCut)
		now := time.Now()
		stored, err := s.process.store.Read().GetProblem(t.Context(), p.ID)
		s.must(err)
		var f problem.PowerCutFacts
		s.must(json.Unmarshal([]byte(stored.Facts), &f))
		if p.Tape != "T001" || p.Drive != s.drive.id || f.SafeUntil.After(f.StoppedAt) || now.Sub(f.SafeUntil) > 5*time.Minute || f.StoppedAt.After(now.Add(-time.Minute)) {
			t.Errorf("at %v, the problem is %+v with %+v", now, p, f)
		}
		same := s.untouched(tp)
		s.answer(p, problem.Later)
		// The job keeps its place, and the drive is free. No restart starts the job.
		s.restart()
		s.pass(10 * time.Minute)
		if j := s.job(job); j.State != "stopped" || len(s.problems()) > 0 {
			t.Errorf("ten minutes after Later, the problems are %+v, and the job is\n%s", s.problems(), describeJob(j))
		}
		same()
		s.tell(job, "resume")
		s.wait(job, "done")
		s.wantArchived(games)
	})
}

// Somebody was at the drive while the power was off. The job asks, whatever it finds there,
// and Continue waits for the right tape.
func TestPowerCutAndAnotherTape(t *testing.T) {
	t.Parallel()
	for _, what := range some([]string{"no tape", "another tape", "write-protected"}, 1, 3) {
		t.Run(what, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 3)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				tp, other := s.blank(), s.someoneElses()
				same := s.untouched(other)
				s.insert(tp)
				s.drive.PowerOffAtSync(3, fake.AfterIndex)
				job := s.archive(games)
				s.dark = func() {
					s.must(s.drive.PullOut())
					switch what {
					case "another tape":
						s.must(s.drive.Insert(other))
					case "write-protected":
						s.must(tp.SetWriteProtected(true))
						s.must(s.drive.Insert(tp))
					}
				}
				s.awaitPowerCut()
				s.answer(s.problem(job, problem.PowerCut), problem.Continue)
				s.waitFor(job, "tape", "Insert the tape T001")
				s.pass(time.Minute)
				same()
				if what == "write-protected" {
					s.must(s.drive.TakeOut())
					s.must(tp.SetWriteProtected(false))
				}
				s.insert(tp)
				s.wait(job, "done")
				s.wantArchived(games)
			})
		})
	}
}

// The end of a full tape can take an hour to find. The job says so, and does not have to be
// waited for.
func TestPowerCutDuringTheRepair(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"cancel", "power cut"} {
		t.Run(what, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				games, job, _ := s.interrupted()
				s.answer(s.problem(job, problem.PowerCut), problem.Continue)
				s.waitUntil(job, "the repair", func(j api.Job) bool { return strings.Contains(steps(j), "its end is checked first") })
				s.pass(time.Second)
				if what == "cancel" {
					s.tell(job, "cancel")
					s.wait(job, "cancelled")
					job = s.archive(games) // it finds what the first one has left
					s.wait(job, "done")
				} else {
					s.cutPower()
					s.finish(job, nil)
				}
				s.wantArchived(games)
			})
		})
	}
}

// What the last sync has saved is kept, also if the NAS has something else by now.
func TestPowerCutAndChangedFiles(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.dark = func() {
			s.must(os.RemoveAll(s.nas.path("games/Game 01 (Europe)")))
			s.nas.write("games/Game 02 (Europe)/disc.iso", noise("another disc", 900_000))
			s.must(os.RemoveAll(s.nas.path("games/Game 03 (Europe)")))
		}
		games, job, tp := s.interrupted()
		before := s.written(tp)
		s.finish(job, []*fake.Tape{tp})
		s.scan()
		if len(s.waiting(games)) > 0 {
			id := s.archive(games)
			s.addsToOnlyCopy(id, "T001") // what was deleted and changed in the dark
			s.wait(id, "done")
		}
		s.wantArchived(games)
		after := strings.Join(s.written(tp), "\n")
		for _, name := range before {
			if !strings.Contains(after, name) {
				t.Errorf("%q is not on the tape any more", name)
			}
		}
	})
}

// Erasing leaves neither a blank tape nor the old one when it does not end.
func TestPowerCutDuringErase(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.someoneElses()
		job := s.archive(games)
		s.insert(tp)
		j := s.waitFor(job, "decision", "Type ERASE")
		send[api.Problem](s, "POST", resolve(*j.Problem), erase)
		for tp.State().Content != tape.ContentOther {
			s.pass(100 * time.Millisecond)
		}
		s.cutPower()
		for s.job(job).State != "done" {
			j := s.waitUntil(job, "the end or a question", func(j api.Job) bool {
				return j.State == "done" || j.State == "waiting" && j.Wait.Reason == "decision" && j.Problem != nil
			})
			if j.State != "done" {
				send[api.Problem](s, "POST", resolve(*j.Problem), erase)
			}
		}
		s.wantArchived(games)
	})
}
