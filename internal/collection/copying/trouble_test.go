package copying

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// staged brings the job to the point where it has everything and wants a blank tape.
func (r *rig) staged(tp *fake.Tape, number string) int64 {
	r.t.Helper()
	id, err := r.queue(Request{Tape: number, Copy: 2})
	r.must(err)
	r.waitsFor(id, number)
	r.insert(tp)
	r.waitsFor(id, "")
	return id
}

func (r *rig) problem(kind problem.Kind, number string) *problem.Problem {
	r.t.Helper()
	open, err := problem.List(r.t.Context(), r.store.Read(), true, paging.Request{Limit: 10})
	r.must(err)
	for _, p := range open.Items {
		if p.Kind == kind && p.Tape == number {
			return &p
		}
	}
	return nil
}

// wantRefused asks for a job that there must not be.
func (r *rig) wantRefused(request Request, code fault.Code, says string) {
	r.t.Helper()
	_, err := r.queue(request)
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
		r.t.Errorf("%+v gets %v, want %s with %q", request, err, code, says)
	}
}

// A copy that lacks a file is none, so the job does not even ask for a blank tape.
func TestUnreadableOriginal(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(*fake.Tape) error{
		"a file":           func(tp *fake.Tape) error { return tp.MakeUnreadable("a/2", 20_000) },
		"a file in a pack": func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 2_000) },
		"a part":           func(tp *fake.Tape) error { return tp.Corrupt("c/large.part-0", 99_999) },
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				same := r.untouched(tp)
				r.must(damage(tp))
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.insert(tp)
				r.until(id, func(j *job.Job) bool { return j.State == job.Failed })
				r.wantSays(id, "T001 was not copied, because 1 file on it cannot be read", "No blank tape was used.")
				if made := r.tapeOf(number); !made.Suspect || r.problem(problem.TapeCheck, number) == nil {
					t.Errorf("the original is %+v", made)
				}
				r.wantEmpty()
				same()
				if _, err := r.library.Tape(t.Context(), "T101"); err == nil {
					t.Error("T101 exists")
				}
				r.wantNotQueued("T001/2 suspect")
				r.wantRefused(Request{Tape: number, Copy: 2}, fault.Conflict, "T001 is suspect, so it has to be checked first.")
				// A check that finds nothing wrong makes it possible again.
				r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { _, err := tx.CheckPassed(number); return err }))
				r.wantNotQueued("T001/2 soon")
			})
		})
	}
}

// Whatever is wrong with the new tape, the files are in the staging folder, and the original is
// not needed again.
func TestBadCopyTape(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		damage func(*fake.Tape) error
		kind   problem.Kind
		says   string
		is     library.Condition
	}{
		{"no room", func(tp *fake.Tape) error { return tp.EndAt(120_000) }, problem.WriteError, "T101 has no room for everything that is on T001. So it does not become the copy", library.Retired},
		{"writing fails", func(tp *fake.Tape) error { return tp.FailWritesAt(100_000) }, problem.WriteError, "The drive reported an error on T101.", library.Damaged},
		{"wrong content", func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 100) }, problem.VerifyFailed, "T101 does not have what was written to it.", library.Damaged},
		{"unreadable", func(tp *fake.Tape) error { return tp.MakeUnreadable("a/3", 0) }, problem.VerifyFailed, "T101 does not have what was written to it.", library.Damaged},
	} {
		eitherWay(t, tt.name, func(t *testing.T, spool int64) {
			withSpool(t, spool, func(t *testing.T, r *rig) {
				tp, number := r.original()
				same := r.untouched(tp)
				id := r.staged(tp, number)
				bad := r.blank()
				r.must(tt.damage(bad))
				r.insert(bad)
				r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
				r.wantSays(id, tt.says)
				if p := r.problem(tt.kind, "T101"); p == nil || !strings.Contains(p.Message, "T001 is fine") {
					t.Errorf("the problem is %+v", p)
				}
				if got := r.tapeOf("T101").Condition; got != tt.is {
					t.Errorf("T101 is %s, want %s", got, tt.is)
				}
				_, err := r.engine.Resume(t.Context(), id)
				r.must(err)
				r.waitsFor(id, "")
				good := r.blank()
				r.insert(good)
				j := r.until(id, func(j *job.Job) bool { return j.State == job.Done })
				// The number of the first one is used up.
				r.wantCopyOf(tp, number, good, j.Tapes[1])
				r.wantEmpty()
				same()
			})
		})
	}
}

// Nothing but a blank tape that is large enough gets into the job, and nobody writes to another.
// A tape of the catalog stays in the drive until somebody ejects it.
func TestWrongTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		other, second := r.original()
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.insert(other)
		r.until(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.WrongNumber == "T002" })
		r.insert(tp)
		r.waitsFor(id, "")
		for wrong, its := range map[*fake.Tape]string{tp: number, other: second} {
			same := r.untouched(wrong)
			r.insert(wrong)
			r.until(id, func(j *job.Job) bool {
				return j.State == job.Waiting && j.Wait.WrongNumber == its && j.Wait.Kept != ""
			})
			r.wait(time.Minute)
			if wrong.State().Ejected {
				t.Errorf("%s was ejected", its)
			}
			same()
		}
		r.kind.ThisOne = 100_000
		small := r.blank()
		r.insert(small)
		r.until(id, func(j *job.Job) bool { return j.State == job.Waiting && small.State().Ejected })
		r.wantSays(id, "The tape has room for 100 kB, and T001 has ")
		if small.State().Content != tape.ContentBlank {
			t.Error("a tape that is too small was formatted")
		}
		r.kind.ThisOne = 0
		good := r.blank()
		r.insert(good)
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantCopyOf(tp, number, good, "T101")
	})
}

// After a cancel, the tape that was begun counts for nothing. The next job goes on with it, also
// when the files are gone from the staging folder.
func TestCancel(t *testing.T) {
	t.Parallel()
	for _, step := range []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify} {
		t.Run(step, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				office, err := r.library.AddPlace(t.Context(), library.PlaceChanges{Name: new("Office")})
				r.must(err)
				id, err := r.queue(Request{Tape: number, Copy: 2, Place: office.ID})
				r.must(err)
				r.insert(tp)
				blank := r.blank()
				begin := func() {
					r.waitsFor(id, "")
					r.insert(blank)
				}
				switch step {
				case job.StepRead:
					<-r.drive.Begins(5)
				case job.StepFormat:
					r.waitsFor(id, "")
				case job.StepWrite:
					held, release := r.drive.HoldAfter(19)
					begin()
					<-held
					defer release()
					go func() { time.Sleep(time.Second); release() }()
				case job.StepVerify:
					begin()
					r.until(id, func(j *job.Job) bool {
						return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State != job.StepPending })
					})
				}
				if files, err := os.ReadDir(r.kind.Folder(id)); err != nil || len(files) == 0 {
					t.Fatalf("the staging folder has %v, %v", files, err)
				}
				if _, err := r.engine.Cancel(t.Context(), id); err != nil {
					t.Fatal(err)
				}
				r.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
				r.wantEmpty()
				r.wantNotQueued("T001/2 cancelled")
				for _, v := range must(r.library.Volumes(t.Context(), "games")) {
					if v.GoodCopies() != 1 {
						t.Errorf("there are %d copies of %+v", v.GoodCopies(), v)
					}
				}
				goesOn := step == job.StepWrite || step == job.StepVerify
				p, err := r.kind.Plan(t.Context(), Request{Tape: number})
				if err != nil || p.GoesOn != goesOn || p.To != "T101" || p.Copy != 2 {
					t.Fatalf("the next job would do %+v, %v", p, err)
				}
				// The tape that was begun still belongs where somebody has chosen.
				if place := map[bool]string{true: office.ID}[goesOn]; p.Place != place || p.PlaceIsSet {
					t.Errorf("the copy belongs to %q, set %t, want %q", p.Place, p.PlaceIsSet, place)
				}
				id, err = r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				if steps := r.get(id).Steps; goesOn == slices.ContainsFunc(steps, func(s job.Step) bool { return s.Name == job.StepFormat }) {
					t.Errorf("the next job has the steps %+v", steps)
				}
				if j := r.serve(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], "T101")
				r.wantEmpty()
				if goesOn && len(r.copies) != 1 {
					t.Errorf("it took %d blank tapes", len(r.copies))
				}
			})
		})
	}
}

// The staging folder is on a disk, too. What it has lost or changed is read again, and nothing
// wrong ever counts.
func TestStagingLosesFiles(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(file string) error{
		"a file is gone": os.Remove,
		"one is shorter": func(file string) error { return os.Truncate(file, 10) },
		"one is another": func(file string) error {
			info, err := os.Stat(file)
			if err != nil || info.Size() == 0 {
				return fmt.Errorf("%v, %w", info, err)
			}
			return os.WriteFile(file, make([]byte, info.Size()), 0o600)
		},
		"everything went": func(file string) error { return os.RemoveAll(filepath.Dir(file)) },
	} {
		eitherWay(t, name, func(t *testing.T, spool int64) {
			withSpool(t, spool, func(t *testing.T, r *rig) {
				tp, number := r.original()
				id := r.staged(tp, number)
				r.must(change(filepath.Join(r.kind.Folder(id), "2"))) // the first one is empty
				tape := r.blank()
				r.insert(tape)
				r.waitsFor(id, number)
				r.wantSays(id, "So T001 is read again.")
				if j := r.serve(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, tape, "T101")
				r.wantEmpty()
			})
		})
	}
}

// Another job has trouble with the original while this one is paused in the middle of it. So the
// tape is read from its beginning, and the copy has every file once.
func TestTroubleDuringAPause(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.insert(tp)
		for r.get(id).Progress.Done.Files == 0 {
			r.wait(10 * time.Millisecond)
		}
		must(r.engine.Pause(t.Context(), id))
		r.until(id, func(j *job.Job) bool { return j.State == job.Paused })
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect(number) }))
		must(r.engine.Resume(t.Context(), id))
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		r.wantSays(id, "Something went wrong with T001 since the check has begun")
		r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], "T101")
		r.wantEmpty()
	})
}

// A disk that never returns what it got does not keep somebody changing tapes for ever.
func TestStagingIsBroken(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		spoil := func() { r.must(os.WriteFile(filepath.Join(r.kind.Folder(id), "1"), make([]byte, 30_000), 0o600)) }
		blank := r.blank()
		for range maxAgain {
			spoil()
			r.insert(blank)
			r.waitsFor(id, number)
			r.insert(tp)
			r.waitsFor(id, "T101")
		}
		spoil()
		r.insert(blank)
		r.until(id, func(j *job.Job) bool { return j.State == job.Failed })
		r.wantSays(id, "does not keep what is written to it")
		r.wantEmpty()
	})
}

// The room can be gone when the job begins.
func TestNoRoomInStaging(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		used := r.tapeOf(number).Usage.Used()
		r.free = relay.Needs(used) - 1
		r.wantRefused(Request{Tape: number, Copy: 2}, fault.Conflict, "The staging folder must take everything that is on T001.")
		r.wantNotQueued("T001/2 staging")
		r.free++
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.free--
		r.insert(tp)
		r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
		r.wantSays(id, "Make room there. Then resume the job.")
		r.free++
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
	})
}

// Files that nobody knows are on no copy, so a tape with them cannot become one.
func TestForeignFilesOnTheCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		blank := r.blank()
		held, release := r.drive.HoldAfter(5) // it is formatted, and nothing is written yet
		r.insert(blank)
		<-held
		restart := r.crash()
		go release()
		restart()
		r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
		r.inside = nil
		other, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "OTHER", Generation: 5, Speed: fake.Instant})
		r.must(err)
		r.must(errors.Join(other.Insert(blank), other.Load(t.Context())))
		v, err := other.Mount(t.Context(), tape.ReadWrite)
		r.must(err)
		f, err := v.Create(t.Context(), "holiday.jpg", time.Now())
		r.must(err)
		r.must(errors.Join(f.Close(), v.Unmount(), other.Eject(), other.TakeOut()))
		if j := r.serve(id, tp, nil); j.State != job.Failed {
			t.Error("the tape became a copy")
		}
		r.wantSays(id, "T101 has files that are not on T001, such as “holiday.jpg”.")
	})
}

func TestRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		_, number := r.original()
		first := Request{Tape: number, Copy: 2}
		change := func(f func(*library.Tx) error) { r.must(r.library.Change(t.Context(), f)) }
		r.wantRefused(Request{Tape: "T099", Copy: 2}, fault.NotFound, "T099")
		r.wantRefused(Request{Tape: number}, fault.BadRequest, "copy must be 2 or 3.")
		r.wantRefused(Request{Tape: number, Copy: 1}, fault.BadRequest, "copy must be 2 or 3.")
		r.wantRefused(Request{Tape: number, Copy: 4}, fault.BadRequest, "copy must be 2 or 3.")
		r.wantRefused(Request{Tape: number, Copy: 2, Place: "moon"}, fault.BadRequest, "moon")
		r.kind.Capacity = 10
		r.wantRefused(first, fault.Conflict, "A copy is always on one tape.")
		r.wantNotQueued("T001/2 too_large")
		r.kind.Capacity = capacity
		r.drives.Set()
		r.wantRefused(first, fault.Conflict, "No drive here can read T001 and write its copy.")
		r.wantNotQueued("T001/2 no_drive")
		r.drives.Set(r.drive)

		id, err := r.queue(first)
		r.must(err)
		r.wantRefused(first, fault.Conflict, "makes copy 2 of Games Vol. 1 already.")
		r.wantNotQueued("")
		if p, err := r.kind.Plan(t.Context(), Request{Tape: number}); err != nil || p.Copy != 2 || p.Job != id {
			t.Errorf("asking twice would make %+v, %v", p, err)
		}
		_, err = r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
		change(func(tx *library.Tx) error { _, err := tx.Mark(number, library.Destroyed); return err })
		r.wantRefused(Request{Tape: number, Copy: 3}, fault.Conflict, "T001 is destroyed, so it cannot be copied.")
	})
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A folder of a job that the catalog does not know is from before a recovery. Nobody else would
// ever delete it.
func TestSweep(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		foreign, others := filepath.Join(r.staging, "tapeshelf-copy-999"), filepath.Join(r.staging, "tapeshelf-123")
		r.must(errors.Join(os.Mkdir(foreign, 0o700), os.Mkdir(others, 0o700)))
		r.must(r.kind.Add(t.Context(), r.engine))
		var left []string
		for _, e := range must(os.ReadDir(r.staging)) {
			left = append(left, e.Name())
		}
		if want := []string{"tapeshelf-123", filepath.Base(r.kind.Folder(id))}; !slices.Equal(left, want) {
			t.Errorf("the staging folder has %v, want %v", left, want)
		}
	})
}
