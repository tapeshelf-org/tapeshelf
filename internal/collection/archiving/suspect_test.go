package archiving

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// away takes the folder of a collection off the NAS, as a share that is not mounted, and
// returns what brings it back.
func (r *rig) away(folder string) (back func()) {
	r.t.Helper()
	r.must(os.Rename(r.path(folder), r.path("elsewhere")))
	r.must(os.Mkdir(r.path(folder), 0o755))
	return func() {
		r.must(os.Remove(r.path(folder)))
		r.must(os.Rename(r.path("elsewhere"), r.path(folder)))
	}
}

// wantSuspect compares which tapes are suspect. Those are closed and due for a check.
func (r *rig) wantSuspect(want ...string) {
	r.t.Helper()
	var got []string
	for _, known := range r.tapes() {
		if known.Suspect {
			got = append(got, known.ID)
			if known.State != library.StateCheckDue || !known.Full || known.NextCheckAt.After(time.Now()) {
				r.t.Errorf("the suspect tape is %+v", known)
			}
		}
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("%v are suspect, want %v", got, want)
	}
}

// nothingLeft compares the tapes of a collection of which one is suspect. Such a tape can have
// an old description, and an item can have a file on the next one.
func (r *rig) nothingLeft(slug string) {
	r.t.Helper()
	r.compare(slug)
	if w := r.waiting(slug); len(w) > 0 {
		r.t.Errorf("%v wait", w)
	}
}

// The share is gone before and while the job writes, and the user does not wait for it. What
// is on the tape counts, the rest waits, and no other job asks for a tape because of it.
func TestFinishWithout(t *testing.T) {
	t.Parallel()
	t.Run("before the tape", func(t *testing.T) {
		t.Parallel()
		with(t, 1000, func(t *testing.T, r *rig) {
			r.item("g/1")
			g := r.collect("g")
			r.scan()
			id := r.queue(g)
			r.until(id, "waiting")
			back := r.away("g")
			tp := r.blank()
			r.insert(tp)
			r.follow(id, func(j *job.Job) bool { return j.Problem != nil })
			if tp.State().Content != tape.ContentBlank {
				t.Error("the tape was formatted although there is nothing to read")
			}
			var facts problem.SourceFacts
			r.must(r.problem(id).Facts(&facts))
			if facts.Items != 1 || facts.ItemsLeft != 1 || facts.Path != r.path("g") {
				t.Errorf("the facts are %+v", facts)
			}
			r.answer(id, problem.FinishWithout)
			if j := r.until(id, "done"); len(j.Tapes) > 0 || len(r.tapes()) > 0 || tp.State().Content != tape.ContentBlank {
				t.Errorf("the job is %+v", j)
			}
			back()
			r.until(r.queue(g), "done")
			r.wantAll(g)
		})
	})
	t.Run("in the middle", func(t *testing.T) {
		t.Parallel()
		with(t, 1000, func(t *testing.T, r *rig) {
			r.stop()
			r.automatic = true
			r.start(r.store)
			for n := range 5 {
				r.item(fmt.Sprintf("g/%d", n))
			}
			g := r.collect("g")
			r.scan()
			first := r.queueByHand(g) // the first job of a library is for the user
			var back func()
			var once sync.Once
			r.source = func(file string, real pipeline.Source) pipeline.Source {
				return faulty{Source: real, open: func() error {
					if strings.HasPrefix(file, "g/3/") {
						once.Do(func() { back = r.away("g") })
					}
					return nil
				}}
			}
			r.insert(r.blank())
			r.follow(first, func(j *job.Job) bool { return j.Problem != nil })
			r.answer(first, problem.FinishWithout)
			r.until(first, "done")
			left := r.waiting(g)
			if len(left) == 0 || len(left) >= 5*4 || !strings.Contains(r.lines(first), "that could not be reached") {
				t.Errorf("%v wait, and the log is\n%s", left, r.lines(first))
			}
			r.compare(g)
			r.described(g)
			r.wantSuspect()
			back()
			r.scan()
			r.wait(2 * time.Hour)
			if j := r.jobs(); len(j) != 1 {
				t.Errorf("there are %d jobs", len(j))
			}
			r.wantWhy("after that", "g unreachable 1")
			r.finish(r.queueByHand(g))
			r.wantAll(g)
		})
	})
}

// The tape cannot be written any more. It is closed with what was read back, the drive does
// not take the next blank tape before the user says so, and what is left goes there.
func TestWriteErrorAsks(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"answer", "resume", "cancel"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				for n := range 8 {
					r.item(fmt.Sprintf("g/%d", n))
				}
				g := r.collect("g")
				// What is left is not enough for a tape of its own, and goes on one all the same.
				r.setThreshold(g, 900_000)
				r.scan()
				tp := r.blank()
				r.must(tp.FailWritesAt(600_000))
				r.insert(tp)
				id := r.queue(g)
				j := r.until(id, "stopped")
				p := r.problem(id)
				var facts problem.WrittenFacts
				if p.Kind != problem.WriteError || p.Tape != "T001" || p.Drive != serial || p.Facts(&facts) != nil || facts.Bytes < 300_000 || facts.Bytes > 600_000 || facts.Volume != 1 {
					t.Errorf("the problem is %+v with %+v", p, facts)
				}
				if j.HoldsDrive || !strings.Contains(p.Message, "T001 is closed and marked as suspect") || p.Message != current(j).Detail {
					t.Errorf("the job is %s, and the problem says %q", summary(j), p.Message)
				}
				r.wantSuspect("T001")
				r.compare(g)
				left := len(r.waiting(g))
				if left == 0 || left == 32 {
					t.Errorf("%d files wait", left)
				}
				if how == "cancel" {
					must(r.engine.Cancel(t.Context(), id))
					if r.until(id, "cancelled"); len(r.waiting(g)) != left {
						t.Errorf("after the cancel, %v wait", r.waiting(g))
					}
					r.wantSuspect("T001")
					return
				}
				// The server is restarted before anybody answers.
				r.stop()
				r.start(r.store)
				r.wait(time.Minute)
				if again := r.problem(id); again.ID != p.ID {
					t.Errorf("after a restart, the job has the problem %d, want %d", again.ID, p.ID)
				}
				if how == "answer" {
					r.answer(id, problem.UseBlankTape)
				} else {
					must(r.engine.Resume(t.Context(), id))
				}
				r.follow(id, asksForBlank)
				r.wait(time.Minute)
				if in := must(r.drive.Status(t.Context())); in.Tape != nil {
					t.Error("the tape that cannot be written is still in the drive")
				}
				r.insert(r.blank())
				r.until(id, "done")
				r.wantSuspect("T001")
				r.nothingLeft(g)
			})
		})
	}
}

// The job has written everything but the last item, and the tape takes nothing more, or the
// second tape is the bad one. The first one is described already.
func TestWriteErrorOnTheSecondTape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		for n := range 18 {
			r.put(fmt.Sprintf("g/%02d/a", n), 170_000)
		}
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.untilNext(id)
		bad := r.blank()
		r.must(bad.FailWritesAt(500_000))
		r.insert(bad)
		r.until(id, "stopped")
		if p := r.problem(id); p.Tape != "T002" {
			t.Errorf("the problem is %+v", p)
		}
		r.wantSuspect("T002")
		r.compare(g)
		r.answer(id, problem.UseBlankTape)
		j := r.finish(id)
		if fmt.Sprint(j.Tapes) != "[T001 T002 T003]" || j.TapeCount != 3 {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.wantSuspect("T002")
		r.nothingLeft(g)
	})
}

// The drive cannot even format the tape.
func TestABlankTapeThatCannotBeFormatted(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/1")
		g := r.collect("g")
		r.scan()
		r.drive.set(func() { r.drive.formatError = tape.ErrMedia })
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, "stopped")
		if p := r.problem(id); p.Kind != problem.WriteError || p.Tape != "" || !strings.Contains(p.Message, "could not format the blank tape") {
			t.Errorf("the problem is %+v", p)
		}
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.insert(r.blank())
		r.until(id, "done")
		if all := r.tapes(); len(all) != 1 || all[0].ID != "T002" {
			t.Errorf("the tapes are %+v", all)
		}
		r.wantSuspect()
		r.wantAll(g)
	})
}

// A file is not what was written. It goes on the same tape once more. If that does not help,
// the tape is suspect, and the file goes on the next one.
func TestWriteAgainWhatIsWrong(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"once", "twice", "everything"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				if how != "everything" {
					for n := range 4 {
						r.item(fmt.Sprintf("g/%d", n))
					}
				}
				r.put("g/0/b", 150_000)
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					return faulty{Source: real, open: func() error {
						if file == "g/0/b" && how != "once" && len(r.tapes()) < 2 {
							return tp.MakeUnreadable(file, 10) // also what is written the second time
						}
						return nil
					}}
				}
				r.insert(tp)
				id := r.queue(g)
				r.until(id, "verify")
				if how == "once" {
					r.must(tp.Corrupt("g/0/b", 10))
					r.until(id, "done")
					if log := r.lines(id); !strings.Contains(log, "1 file of T001 will be written to it once more.") || !strings.Contains(log, "1 file had to be written a second time.") {
						t.Errorf("the log is\n%s", log)
					}
					r.wantSuspect()
					if found := r.wantAll(g)["T001"]; len(found.unknown) > 0 || r.full(g) != "T001 open" {
						t.Errorf("the tape has %+v, and the registry %s", found, r.full(g))
					}
					return
				}
				r.until(id, "stopped")
				p := r.problem(id)
				if p.Kind != problem.VerifyFailed || p.Tape != "T001" || !strings.Contains(p.Message, "also when it was written again") {
					t.Errorf("the problem is %+v", p)
				}
				r.wantSuspect("T001")
				r.compare(g)
				r.described(g)
				if w := r.waiting(g); !slices.Equal(w, []string{"g/0/b"}) {
					t.Errorf("%v wait", w)
				}
				r.answer(id, problem.UseBlankTape)
				r.finish(id)
				r.wantSuspect("T001")
				r.nothingLeft(g)
			})
		})
	}
}

// A pack is one file on the tape, and all files in it wait again. So each of them counts, also when what is
// written the second time is wrong too.
func TestWrongPackCountsItsFiles(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/one/large", 150_000)
		for n := range 5 {
			r.put(fmt.Sprintf("g/one/%d", n), 1000)
		}
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		id := r.queue(g)
		corrupt := func() {
			r.until(id, "verify")
			files := must(tp.Files())
			i := slices.IndexFunc(files, func(f tape.File) bool { return strings.HasSuffix(f.Path, ".tar") })
			content := must(tp.ReadFile(files[i].Path))
			r.must(tp.Corrupt(files[i].Path, int64(bytes.Index(content, must(os.ReadFile(r.path("g/one/3")))))))
		}
		corrupt()
		r.until(id, "write")
		corrupt()
		r.until(id, "stopped")
		log := r.lines(id)
		for _, says := range []string{
			"5 files of T001 will be written to it once more.", "5 files had to be written a second time.",
			"5 files on the tape were not right, so they do not count and go on waiting.",
		} {
			if !strings.Contains(log, says) {
				t.Errorf("the log does not say %q:\n%s", says, log)
			}
		}
		if w := r.waiting(g); len(w) != 5 {
			t.Errorf("%v wait", w)
		}
	})
}
