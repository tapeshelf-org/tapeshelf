package rebuilding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// damaged leaves T001 with a file that only the NAS and T101 have, and with two that only T101 has:
// one in the middle of the pack, and the part.
func (r *rig) damaged() {
	r.t.Helper()
	tp := r.tape("T001")
	r.must(errors.Join(tp.Corrupt("a/2", 20_000), tp.Corrupt("b/pack-0001.tar", 40_000), tp.Corrupt("c/large.part-0", 99_999)))
	r.deletes("b/two", "c/large")
	r.suspect("T001")
}

// done waits for the end of a job that needs no other tape than a blank one from now on.
func (r *rig) done(id int64) {
	r.t.Helper()
	r.waitsFor(id, "")
	r.insert(r.blank())
	r.until(id, func(j *job.Job) bool { return j.State == job.Done })
}

// The old tape gives what it can, the NAS some of the rest, and the other copy what is left.
func TestRebuild(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		same, other := r.untouched(r.tape("T001")), r.untouched(r.tape("T101"))
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		if j := r.get(id); fmt.Sprint(j.Tapes, " ", j.Title, " ", j.Progress.Total.Files) != "[T001 T002] Rebuild Games Vol. 1 9" {
			t.Errorf("the job is %v %q %v", j.Tapes, j.Title, j.Progress.Total)
		}
		r.waitsFor(id, "T001")
		r.insert(r.tape("T001"))
		r.waitsFor(id, "T101")
		if got := r.tapeOf("T001"); got.Condition != library.OK || got.ReplacedBy != "" {
			t.Errorf("before the new tape is complete, the old one is %+v", got)
		}
		r.drive.Begins(1) // forgets what was before
		r.insert(r.tape("T101"))
		r.waitsFor(id, "")
		if n := len(r.drive.Operations()); n != 4 { // mount, the pack, the part, unmount
			t.Errorf("reading two files from T101 takes %v", r.drive.Operations())
		}
		r.done(id)
		r.wantSays(id, "1 file in the pack", "T101 has files that are still missing", "Nothing is missing.", "T002 has taken the place of T001 as copy 1 of Games Vol. 1. It has everything.")
		r.wantOn("T002")
		r.wantReplaced("T001", "T002")
		r.wantEmpty()
		same()
		other()
		if left, err := r.store.Read().ListMissingFiles(t.Context(), allMissing); err != nil || len(left) > 0 {
			t.Errorf("the list still has %v, %v", left, err)
		}
		if p := r.open(); len(p) > 0 {
			t.Errorf("there are still problems: %v", p)
		}
	})
}

// open returns the problems that are open.
func (r *rig) open() (all []string) {
	r.t.Helper()
	page, err := problem.List(r.t.Context(), r.store.Read(), true, paging.Request{Limit: 10})
	r.must(err)
	for _, p := range page.Items {
		all = append(all, string(p.Kind)+" "+p.Tape)
	}
	return all
}

// A pack with a file that cannot be read loses only that one, and only if nobody else has it.
func TestPackAnew(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		damage func(*fake.Tape) error
		gone   []string
		lacks  []string
	}{
		"the file is on the NAS": {func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 40_000) }, nil, nil},
		"a bad spot":             {func(tp *fake.Tape) error { return tp.MakeUnreadable("b/pack-0001.tar", 40_000) }, nil, nil},
		"the file is nowhere":    {func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 40_000) }, []string{"b/two"}, []string{"b/two"}},
		"the first and the last": {func(tp *fake.Tape) error {
			return errors.Join(tp.Corrupt("b/pack-0001.tar", 2_000), tp.Corrupt("b/pack-0001.tar", 120_000))
		}, []string{"b/one", "b/four"}, []string{"b/four", "b/one"}},
		"only the end of the pack": {func(tp *fake.Tape) error {
			return errors.Join(tp.MakeUnreadable("b/pack-0001.tar", 127_500), tp.Corrupt("a/2", 0))
		}, packed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.must(tt.damage(r.tape("T001")))
				r.deletes(tt.gone...)
				r.mark("T101", library.Destroyed)
				r.suspect("T001")
				id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
				r.must(err)
				r.insert(r.tape("T001"))
				r.done(id)
				r.wantOn("T002", tt.lacks...)
				r.wantReplaced("T001", "T002")
				if len(tt.lacks) > 0 {
					r.wantSays(id, "“"+tt.lacks[0]+"” is nowhere any more.", fmt.Sprintf("It still lacks %d file", len(tt.lacks)))
				}
				r.wantEmpty()
			})
		})
	}
}

// The NAS has another content than the catalog says, with the same size and time. It is never used.
func TestChangedOnTheNAS(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(errors.Join(r.tape("T001").Corrupt("a/2", 0), r.tape("T001").Corrupt("a/3", 0), r.tape("T001").Corrupt("b/pack-0001.tar", 40_000)))
		for _, name := range []string{"a/2", "a/3", "b/two"} {
			changed := content(name)
			changed[100]++
			r.put(name, changed)
		}
		r.mark("T101", library.Lost)
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.waitsFor(id, "")
		r.mark("T101", library.OK) // too late for this job
		r.done(id)
		r.wantSays(id, "“a/2” on the NAS is not the file any more that was archived, so it was not used.")
		r.wantOn("T002", "a/2", "a/3", "b/two")
	})
}

// The content is known under several paths, and only one of them still has it.
func TestAnotherPathOnTheNAS(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.put("e/copy", content("a/2"))
		r.scanAs("e/copy", content("a/2"))
		r.put("a/2", content("a/1"))
		r.must(r.tape("T001").Corrupt("a/2", 0))
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.wantOn("T002")
	})
}

// The catalog fails for a moment while the job reads. That says nothing about the file, so the job
// stops, and "Resume" reads the file from the same source.
func TestTheCatalogFails(t *testing.T) {
	t.Parallel()
	const stopped = "tapeshelf could not store how far the job is"
	t.Run("while a file comes from the NAS", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.must(r.tape("T001").Corrupt("a/2", 0))
			r.mark("T101", library.Lost)
			r.suspect("T001")
			works := r.kind.Settings
			r.kind.Settings = func(context.Context) (config.Settings, error) {
				return config.Settings{}, errors.New("the database is locked")
			}
			id, err := r.queue(Request{Tape: "T001"})
			r.must(err)
			r.insert(r.tape("T001"))
			r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
			r.wantSays(id, stopped)
			r.kind.Settings = works
			_, err = r.engine.Resume(t.Context(), id)
			r.must(err)
			r.done(id)
			r.wantOn("T002")
		})
	})
	t.Run("while a file comes from a tape", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.deletes(packed...)
			r.mark("T001", library.Lost)
			// The pack cannot be taken as a whole, so its files come one by one.
			r.must(r.tape("T101").Corrupt("b/pack-0001.tar", 40_000))
			works, broken := r.kind.Store, storetest.New(t)
			r.must(broken.Close())
			r.opens = func(name string) {
				if strings.HasSuffix(name, ".tar") {
					r.opens = func(string) {}
					r.kind.Store = broken
				}
			}
			id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
			r.must(err)
			r.waitsFor(id, "T101")
			r.insert(r.tape("T101"))
			r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
			r.wantSays(id, stopped)
			r.kind.Store = works
			_, err = r.engine.Resume(t.Context(), id)
			r.must(err)
			r.done(id)
			r.wantSays(id, "1 file on T101 could not be read") // the one that is damaged
			r.wantOn("T002", "b/two")
		})
	})
}

// Without wait_for_copy, the new tape is made without what only the other house has. It gets that the
// next time that tape is in the drive, also after a restart.
func TestCopyComesLater(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.wantSays(id, "“b/two” is only on T101.", "2 files are only on T101, which nobody has brought.")
		r.wantOn("T002", "b/two", "c/large")
		r.adds("")
		r.wantRefused(Request{Tape: "T002"}, fault.Conflict, "missing_only is for a tape that counts and lacks files")

		r.crash()()
		r.adds("")
		same := r.untouched(r.tape("T101"))
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		later := r.adds("Add what T002 lacks")
		r.adds("") // only one
		r.waitsFor(later, "T002")
		r.allow("T002")
		r.insert(r.tape("T002"))
		r.until(later, func(j *job.Job) bool { return j.State == job.Done })
		r.wantSays(later, "T002 has files now that it lacked. It has everything.")
		r.wantOn("T002")
		r.wantEmpty()
		same()
		r.adds("")
	})
}

// The tape has what it lacked, and says so, and only then the drive reports an error. The job does not say
// that the files are still missing.
func TestLastUnmountFailsAfterCopyComesLater(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		later := r.adds("Add what T002 lacks")
		r.waitsFor(later, "T002")
		r.allow("T002")
		failed := false
		r.unmounts = func(mode tape.MountMode) error {
			if failed || mode == tape.ReadOnly || r.tapeOf("T002").Missing > 0 {
				return nil
			}
			failed = true
			return tape.ErrMedia
		}
		r.insert(r.tape("T002"))
		r.until(later, func(j *job.Job) bool { return j.State.Finished() })
		if says := jobtest.Says(t, r.engine, later); !failed || strings.Contains(says, "still lacks") || !strings.Contains(says, "it should be checked as a whole") {
			t.Errorf("an unmount has failed: %v. The job says %s", failed, says)
		}
		if got := r.tapeOf("T002"); got.Missing != 0 || !got.Suspect || !got.Full {
			t.Errorf("T002 is %+v", got)
		}
	})
}

// The copy gives one of the two files, and the other one is wrong there too. It is not asked again and
// again, until somebody has checked it.
func TestCopyIsBadToo(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		r.must(r.tape("T101").Corrupt("c/large.part-0", 500))
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		later := r.adds("Add what T002 lacks")
		r.waitsFor(later, "T002")
		r.allow("T002")
		r.insert(r.tape("T002"))
		r.until(later, func(j *job.Job) bool { return j.State == job.Done })
		r.wantSays(later, "1 file on T101 could not be read", "It still lacks 1 file")
		r.wantOn("T002", "c/large")
		if got := r.tapeOf("T101"); !got.Suspect {
			t.Errorf("T101 is %+v", got)
		}
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		r.adds("")
	})
}

// The tape that gets what it lacked can have the only copy of other files. The job asks before it adds to it. It has no
// blank tape to offer, because the volume goes on elsewhere.
func TestAddsToTheOnlyCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		r.must(r.tape("T101").Corrupt("c/large.part-0", 500)) // so nobody relies on T101 until it is checked
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.deletes("a/1")
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		later := r.adds("Add what T002 lacks")
		j := r.until(later, func(j *job.Job) bool { return j.State == job.Stopped })
		p, err := problem.Get(t.Context(), r.store.Read(), *j.Problem)
		r.must(err)
		if p.Kind != problem.OnlyCopy || p.Tape != "T002" || !slices.Equal(p.Actions(), []string{problem.Continue}) {
			t.Fatalf("the problem is %+v", p)
		}
		_, err = r.engine.Answer(t.Context(), p.ID, problem.Continue, nil)
		r.must(err)
		r.waitsFor(later, "T002") // nobody had to bring it for the question
		r.allow("T002")
		r.insert(r.tape("T002"))
		r.until(later, func(j *job.Job) bool { return j.State == job.Done })
		r.wantOn("T002", "c/large")
		if r.tapeOf("T002").AddingAgreedAt == nil {
			t.Error("the answer is not kept with the tape")
		}
	})
}

// adds lets the kind add jobs, and returns the one that is new. title is "" if there must be none.
func (r *rig) adds(title string) int64 {
	r.t.Helper()
	list := func() []job.Job {
		all, err := r.engine.List(r.t.Context(), nil, paging.Request{Limit: 100})
		r.must(err)
		return all.Items
	}
	before := list()
	r.must(r.kind.Add(r.t.Context(), r.engine))
	var id int64
	got := ""
	for _, j := range list() {
		if !slices.ContainsFunc(before, func(b job.Job) bool { return b.ID == j.ID }) {
			id, got = j.ID, j.Title
		}
	}
	if got != title {
		r.t.Fatalf("the job %q was added, want %q", got, title)
	}
	return id
}

// A job for what is missing that somebody cancels, or that finds nothing, leaves the tape as it was,
// and no other one comes by itself.
func TestLaterIsCancelled(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]int{"before anything": 0, "with files on the tape": 6, "when they were read back": 10} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.done(id)
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				later := r.adds("Add what T002 lacks")
				r.waitsFor(later, "T002")
				if at > 0 {
					r.allow("T002")
					held, release := r.drive.HoldAfter(at)
					r.insert(r.tape("T002"))
					<-held
					if ops := r.drive.Operations(); ops[len(ops)-1] != "unmount" {
						t.Fatalf("the job has done %v", ops)
					}
					release()
				}
				_, err = r.engine.Cancel(t.Context(), later)
				r.must(err)
				r.wait(time.Second)
				if at == 0 {
					r.wantOn("T002", "b/two", "c/large")
				} else if got := r.tapeOf("T002"); got.Missing != map[int]int64{6: 2, 10: 0}[at] || !got.Full || got.Suspect {
					t.Errorf("after the cancel, T002 is %+v", got)
				}
				r.wantEmpty()
				if at == 10 {
					r.wantOn("T002")
					return
				}
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				r.adds("")

				// By hand it goes on.
				r.allow("T002")
				again, err := r.queue(Request{Tape: "T002", Adds: true})
				r.must(err)
				r.waitsFor(again, "T002")
				r.insert(r.tape("T002"))
				r.until(again, func(j *job.Job) bool { return j.State == job.Done })
				if at == 0 { // otherwise the tape has some files twice
					r.wantOn("T002")
				} else if got := r.tapeOf("T002"); got.Missing != 0 || !got.Full || got.Suspect {
					t.Errorf("T002 is %+v", got)
				}
			})
		})
	}
}

// A tape that nobody has any more is not asked for, and neither is one that is marked meanwhile.
func TestWithoutTheOldTape(t *testing.T) {
	t.Parallel()
	for _, is := range []library.Condition{library.Lost, library.Destroyed} {
		t.Run(string(is), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.deletes("a/1", "b/one", "b/empty")
				r.mark("T001", is)
				id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
				r.must(err)
				r.waitsFor(id, "T101")
				r.insert(r.tape("T101"))
				r.done(id)
				r.wantSays(id, "T001 is marked as "+string(is)+", so nothing is read from it.")
				r.wantOn("T002")
				r.wantReplaced("T001", "T002")
			})
		})
	}
	t.Run("marked while the job waits", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.suspect("T001")
			id, err := r.queue(Request{Tape: "T001"})
			r.must(err)
			r.waitsFor(id, "T001")
			r.mark("T001", library.Lost)
			r.done(id)
			r.wantOn("T002")
			r.wantReplaced("T001", "T002")
		})
	})
	t.Run("the other one is lost while the job waits", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.deletes("a/1")
			r.mark("T001", library.Lost)
			id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
			r.must(err)
			r.waitsFor(id, "T101")
			r.mark("T101", library.Lost)
			r.done(id)
			r.wantOn("T002", "a/1")
		})
	})
}

// Another copy than the first one is rebuilt in the same way.
func TestSecondCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.deletes(files...)
		r.mark("T101", library.Damaged)
		id, err := r.queue(Request{Tape: "T101"})
		r.must(err)
		if j := r.get(id); j.Title != "Rebuild copy 2 of Games Vol. 1" {
			t.Errorf("the job is %q", j.Title)
		}
		r.must(r.tape("T101").MakeUnreadable("a/1", 0))
		r.insert(r.tape("T101"))
		r.waitsFor(id, "T001")
		r.insert(r.tape("T001"))
		r.done(id)
		made := r.get(id).Tapes[2]
		r.wantOn(made)
		r.wantReplaced("T101", made)
	})
}

// The old tape turns out to be fine, so no blank tape is used up.
func TestNothingWrong(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantSays(id, "nothing is wrong with it", "No blank tape was used.")
		if got := r.tapeOf("T001"); got.Suspect || got.Condition != library.OK {
			t.Errorf("T001 is %+v", got)
		}
		if _, err := r.library.Tape(t.Context(), "T002"); err == nil {
			t.Error("there is a T002")
		}
		r.wantEmpty()
	})
}

// The new tape is bad, so the next one gets everything. No old tape is needed again.
func TestBadNewTape(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(*fake.Tape) error{
		"writing fails": func(tp *fake.Tape) error { return tp.FailWritesAt(100_000) },
		"wrong content": func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 100) },
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.must(r.tape("T001").Corrupt("b/pack-0001.tar", 40_000))
				r.suspect("T001")
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.waitsFor(id, "")
				bad := r.blank()
				r.must(damage(bad))
				r.insert(bad)
				r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
				if got := r.tapeOf("T001"); got.Condition != library.OK || got.ReplacedBy != "" {
					t.Errorf("T001 is %+v", got)
				}
				_, err = r.engine.Resume(t.Context(), id)
				r.must(err)
				r.done(id)
				r.wantOn("T003")
				r.wantReplaced("T001", "T003")
				r.wantEmpty()
			})
		})
	}
}

// A job that somebody cancels takes everything back, and the next one begins from the start.
func TestCancel(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.waitsFor(id, "")
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "Job 1 rebuilds Games Vol. 1 already.")
		held, release := r.drive.HoldAfter(8) // some files are on the tape
		r.insert(r.blank())
		<-held
		_, err = r.engine.Cancel(t.Context(), id)
		r.must(err)
		release()
		r.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
		r.wantEmpty()
		if got := r.tapeOf("T002"); got.Condition != library.Retired {
			t.Errorf("T002 is %+v", got)
		}
		if got := r.tapeOf("T001"); got.Condition != library.OK || got.ReplacedBy != "" || got.Missing != 0 {
			t.Errorf("T001 is %+v", got)
		}
		if left, err := r.store.Read().ListMissingFiles(t.Context(), allMissing); err != nil || len(left) > 0 {
			t.Errorf("the list still has %v, %v", left, err)
		}
		again, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.waitsFor(again, "T001")
		r.insert(r.tape("T001"))
		r.waitsFor(again, "T101")
		r.insert(r.tape("T101"))
		r.done(again)
		r.wantOn("T003")
		r.wantReplaced("T001", "T003")
	})
}

// The share of the NAS is not mounted. The job waits for it, and goes on without it only if the user
// says so.
func TestShareIsMissing(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]bool{"it comes back": true, "without it": false} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.must(r.tape("T001").Corrupt("a/2", 0))
				r.mark("T101", library.Lost)
				r.suspect("T001")
				away := r.nas + "-away"
				r.must(os.Rename(r.nas, away))
				r.must(os.Mkdir(r.nas, 0o755))
				r.mounted = "the disk below"
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.until(id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Reason == job.ReasonSource })
				if p := r.open(); !slices.Contains(p, "source_unreachable T002") {
					t.Errorf("the problems are %v", p)
				}
				if back {
					r.must(errors.Join(os.Remove(r.nas), os.Rename(away, r.nas)))
					r.mounted = "nas"
					r.wait(20 * time.Minute)
					r.done(id)
					r.wantOn("T002")
					return
				}
				_, err = r.engine.Answer(t.Context(), *r.get(id).Problem, problem.FinishWithout, nil)
				r.must(err)
				r.done(id)
				r.wantOn("T002", "a/2")
				r.must(errors.Join(os.RemoveAll(away)))
			})
		})
	}
}

// What the staging folder has lost is read again, and what it returns wrong never counts.
func TestStagingLosesFiles(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.tape("T001").Corrupt("b/pack-0001.tar", 40_000))
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.waitsFor(id, "")
		file := filepath.Join(r.kind.Folder(id), "2")
		before, err := os.ReadFile(file)
		r.must(err)
		before[0]++
		r.must(os.WriteFile(file, before, 0o600))
		r.insert(r.blank())
		r.waitsFor(id, "T001")
		r.wantSays(id, "The staging folder does not have everything any more as it was read.")
		r.insert(r.tape("T001"))
		r.done(id)
		r.wantOn("T003")
		r.wantReplaced("T001", "T003")
		if got := r.tapeOf("T002"); got.Condition != library.Retired {
			t.Errorf("T002 is %+v", got)
		}
	})
}

// Whatever the reason is, a tape that lacks an entry in the catalog never takes the place of the old
// one. The next tape would lack the same, so the job ends, and somebody can try it again.
func TestNewTapeIsNotWhole(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.mark("T001", library.Lost)
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.waitsFor(id, "")
		held, release := r.drive.HoldAfter(14) // everything is on the new tape, and is read back next
		defer release()
		r.insert(r.blank())
		<-held
		written, err := r.store.Read().ListToCheck(t.Context(), gen.ListToCheckParams{Tape: r.tapeOf("T002").Row, Count: 100})
		r.must(err)
		if len(written) != 6 {
			t.Fatalf("the catalog has %d entries of T002", len(written))
		}
		r.must(r.catalog.Forget(t.Context(), []int64{written[0].TapeFile.ID}))
		release()
		r.until(id, func(j *job.Job) bool { return j.State == job.Failed })
		if old, left := r.tapeOf("T001"), r.tapeOf("T002"); old.ReplacedBy != "" || left.Condition != library.Retired {
			t.Errorf("T001 is %+v, and T002 is %+v", old, left)
		}
		r.wantSays(id, "T002 does not have everything that belongs on T001: 1 file is missing, namely “b/empty”.")
		r.wantEmpty()
		id, err = r.queue(Request{Tape: "T001"})
		r.must(err)
		if j := r.serve(id, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		r.wantOn("T003")
		r.wantReplaced("T001", "T003")
		r.wantEmpty()
	})
}

func TestRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "T001 counts, and nothing is missing on it, so there is nothing to rebuild.")
		r.wantRefused(Request{Tape: "T099"}, fault.NotFound, "T099")
		r.wantRefused(Request{}, fault.BadRequest, "tape")
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Retire("T101") }))
		r.wantRefused(Request{Tape: "T101"}, fault.Conflict, "T101 is retired")
		r.mark("T001", library.Lost)
		r.free.Store(1000)
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "All files go through the staging folder.")
		r.free.Store(1e15)
		r.kind.Capacity = 10_000
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "a tape that this drive writes has room for 10 KB.")
		r.kind.Capacity = capacity
		r.drives.Set()
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "No drive here can write the tape.")
	})
}

// After a recovery of the catalog, a newer tape can lack files of an older copy, so the answer does not say
// that it has all of them. A first copy is an older one only for that reason.
func TestRefusesAnOlderCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tapes, err := q.ListTapes(t.Context())
			if err != nil {
				return err
			}
			for _, one := range tapes {
				other := tapes[slices.IndexFunc(tapes, func(o gen.Tape) bool { return o.ID != one.ID })].ID
				err = errors.Join(err, q.SetTape(t.Context(), gen.SetTapeParams{
					ID: one.ID, Copy: one.Copy, UsedBytes: one.UsedBytes, CapacityBytes: one.CapacityBytes, WrittenAt: one.WrittenAt,
					FullAt: one.FullAt, Condition: one.Condition, PartOf: &other, Place: one.Place, Version: one.Version,
				}))
			}
			return err
		}))
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "T001 is an older copy of T101, and older copies are not rebuilt. The catalog does not have every file of T001 on T101, so it is still needed.")
		r.wantRefused(Request{Tape: "T101"}, fault.Conflict, "T101 is an older copy of T001, and older copies are not rebuilt. If the collection needs another copy, copy T001 when it is full.")
		_, err := r.library.Mark(t.Context(), "T101", library.Lost)
		r.must(err)
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "T001 is an older copy of T101, and older copies are not rebuilt. T101 is lost, so rebuild that one.")
	})
}

// Room that was there when the job was added can be gone when it begins.
func TestNoRoom(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.tape("T001").Corrupt("a/1", 0))
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.waitsFor(id, "T001")
		r.free.Store(1000)
		r.insert(r.tape("T001"))
		r.until(id, func(j *job.Job) bool { return j.State == job.Stopped })
		r.wantSays(id, "to take what belongs on T001, and it has 1 KB. Make room there.")
		r.free.Store(1e15)
		_, err = r.engine.Resume(t.Context(), id)
		r.must(err)
		r.done(id)
		r.wantOn("T002")
	})
}

// Nothing that the volume had can be found, so no blank tape is used up.
func TestNothingLeft(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.deletes(slices.DeleteFunc(slices.Clone(files), func(name string) bool { return name == "b/empty" })...)
		r.mark("T001", library.Destroyed)
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.until(id, func(j *job.Job) bool { return j.State.Finished() })
		r.wantSays(id, "are only on T101")
		if j := r.get(id); j.State != job.Failed {
			t.Error(r.says(id))
		}
		r.wantEmpty()
	})
}

// The power fails after every single operation of the drive, and the user brings the tapes again.
// The result is always the same: one complete tape in place of the old one.
func TestPowerCutAnywhere(t *testing.T) {
	t.Parallel()
	var ended, adopted atomic.Int32
	t.Cleanup(func() {
		if ended.Load() >= operations/int32(step) && adopted.Load() == 0 {
			t.Error("no job has found files on the tape that the catalog did not know")
		}
	})
	for n := 1; n <= operations; n += step {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				same, other := r.untouched(r.tape("T001")), r.untouched(r.tape("T101"))
				held, release := r.drive.HoldAfter(n)
				id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
				r.must(err)
				if j := r.serve(id, held); j.State.Finished() {
					t.Fatalf("the job has only %d operations", len(r.drive.Operations()))
				}
				restart := r.crash()
				go release()
				restart()
				j := r.serve(id, nil)
				if j.State != job.Done {
					t.Fatal(r.says(id))
				}
				made := j.Tapes[len(j.Tapes)-1]
				r.wantOn(made)
				r.wantReplaced("T001", made)
				r.wantEmpty()
				same()
				other()
				ended.Add(1)
				if strings.Contains(r.says(id), "Nothing of that is written again.") {
					adopted.Add(1)
				}
			})
		})
	}
}

// step is 2, so that both tests together take at most 30 seconds of the processor with the race
// detector. `make test-scale` has every operation.
var step = 2

// operations is how many the drive has in the rebuild of rig.damaged.
const operations = 51

// The same for the job that adds later what was missing. The tape counts all the time.
func TestPowerCutLater(t *testing.T) {
	t.Parallel()
	for n := 1; n <= laterOperations; n += step {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.serve(id, nil)
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				r.allow("T002")
				held, release := r.drive.HoldAfter(n)
				later := r.adds("Add what T002 lacks")
				if j := r.serve(later, held); j.State.Finished() {
					t.Fatalf("the job has only %d operations", len(r.drive.Operations()))
				}
				restart := r.crash()
				go release()
				restart()
				if got := r.tapeOf("T002"); got.Condition != library.OK || !got.Full {
					t.Errorf("after the power cut, T002 is %+v", got)
				}
				if j := r.serve(later, nil); j.State != job.Done {
					t.Fatal(r.says(later))
				}
				r.wantOn("T002")
				r.wantEmpty()
			})
		})
	}
}

// laterOperations is how many the drive has in the job that adds what T101 has.
const laterOperations = 29

// A copy of a tape that lacks files lacks the same, and its list says so. No tape of the volume
// has them, so a copy cannot bring them back.
func TestACopyLacksWhatItsOriginalLacks(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.tape("T001").Corrupt("b/pack-0001.tar", 40_000))
		r.deletes("b/two")
		r.mark("T101", library.Destroyed)
		r.suspect("T001")
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.wantOn("T002", "b/two")

		same := r.untouched(r.tape("T002"))
		all, err := r.copies.NotQueued(t.Context())
		if err != nil || len(all) != 1 || all[0].From.ID != "T002" || all[0].Copy != 2 {
			t.Fatalf("without a job are %+v, %v", all, err)
		}
		j, err := r.engine.Queue(t.Context(), copying.Request{Tape: "T002", Copy: 2}.Spec())
		r.must(err)
		if j := r.serve(j.ID, nil); j.State != job.Done {
			t.Fatal(r.says(j.ID))
		}
		r.wantOn(j.Tapes[1], "b/two")
		if c := r.tapeOf(j.Tapes[1]); c.Copy != 2 {
			t.Errorf("the copy is %+v", c)
		}
		same()
		r.wantEmpty()
	})
}

// A tape with snapshots is not rebuilt. The next snapshot puts what is on the NAS on a new tape.
func TestATapeOfSnapshots(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			all, err := tx.Collections()
			if err != nil {
				return err
			}
			all[0].Kind = string(collection.Snapshot)
			return tx.Set(all[0])
		}))
		r.mark("T001", library.Lost)
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "T001 is a tape of snapshots, and these are not rebuilt. What is on the NAS goes on a tape with the next snapshot, and the older ones can be restored from every tape that still has them.")
		if p, err := r.kind.Plan(t.Context(), "T001"); err != nil || p.Refused() == nil {
			t.Errorf("the plan is %+v, %v", p, err)
		}
	})
}
