package checking

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// all puts every file on a tape: some of their own, some in a pack, and a large one in parts.
func all(h *hand) {
	h.files("b/empty", "b/one")
	h.pack("a/pack-1.tar", "a/1", "a/2", "a/3")
	h.files("b/two")
	h.part("c/large", 0, 1_000_000)
	h.part("c/large", 1_000_000, 3_000_000)
	h.files("b/three")
}

func TestACleanCheck(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) {
			all(h)
			h.put("left/over", []byte("from a job that was interrupted"))
		})
		check := r.untouched(tp)
		id := r.check(tp, number)
		r.wantPassed(number)
		check()
		if w := r.waiting(); w != "" {
			t.Errorf("%s wait", w)
		}
		r.says(id, "T001 was read back, 9 files. Nothing is wrong.", "“left/over” is on T001, but the catalog does not know it.", "T001 does not describe itself yet.")
		if j := r.get(id); j.Title != "Check Games Vol. 1" || j.Collection != "games" || j.Progress.Done != j.Progress.Total || j.Progress.Done.Files != 9 {
			t.Errorf("the job is %+v", j)
		}
		// In one pass: every byte once, and nothing again.
		size := int64(0)
		for _, name := range files {
			size += int64(len(content(name)))
		}
		if read := r.drive.Bytes(); read < size || read > size+100_000 {
			t.Errorf("%d bytes were read of %d", read, size)
		}
		if r.away && r.cable.Bytes() > size/10 { // with everything else that was said about the drive
			t.Errorf("%d bytes have come from the other computer", r.cable.Bytes())
		}
	})
}

// noBackups stands for the copies of the catalog.
type noBackups struct{}

func (noBackups) StartAfterTape()                             {}
func (noBackups) Export(_ context.Context, w io.Writer) error { return nil }

// The catalog of a tape that was written before it knew how large the descriptions are learns it
// from the first check.
func TestTheSizeOfTheDescription(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "OTHER", Generation: 5, Speed: fake.Instant})
		r.must(err)
		r.must(errors.Join(drive.Insert(tp), drive.Load(t.Context())))
		v, err := drive.Mount(t.Context(), tape.ReadWrite)
		r.must(err)
		writer := &ontape.Writer{Catalog: r.catalog, Backups: noBackups{}, TempDir: t.TempDir(), Program: "by hand"}
		info, err := writer.Write(t.Context(), v, r.tapeOf(number), ontape.Collection{ID: "games", Name: "Games", Kind: "archive"})
		r.must(errors.Join(err, v.Unmount(), drive.Eject(), drive.TakeOut()))
		if own := r.tapeOf(number).OwnBytes; own != nil {
			t.Fatalf("the catalog knows %d bytes before the check", *own)
		}
		r.check(tp, number)
		r.wantPassed(number)
		if own := r.tapeOf(number).OwnBytes; own == nil || *own != info.OwnBytes() || *own == 0 {
			t.Errorf("after the check the catalog does not have the %d bytes of the description", info.OwnBytes())
		}
	})
}

// For each file that cannot be read, the job says where else it is. Afterwards it does not
// count any more, and "Check again" takes everything back when the fault is gone.
func TestUnreadableFiles(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var at map[string]int64
		tp, number := r.tape(1, func(h *hand) {
			h.files("b/one")
			at = h.pack("a/pack-1.tar", "a/1", "a/2", "a/3")
			h.files("b/two", "b/three", "b/empty")
		})
		r.tape(2, func(h *hand) { h.files("b/one", "b/three") })
		r.must(errors.Join(tp.Corrupt("b/one", 1000), tp.Corrupt("a/pack-1.tar", at["a/2"]+5), tp.Corrupt("b/two", 0), tp.Corrupt("b/three", 7)))
		r.gone("b/one", "a/2", "b/three")
		check := r.untouched(tp)

		id := r.check(tp, number)
		facts := problem.CheckFacts{Files: 7, Unreadable: 4, OnNAS: 1, OnTapes: 2, Lost: 1, CopyPlace: "Home"}
		r.wantFailed(number, facts, "b/one:T2 a/2:lost b/two:nas b/three:T2")
		r.drive.Set(func() {
			if r.drive.Wrong != 4 {
				t.Errorf("the history of the drive gets %d files that came back wrong, want 4", r.drive.Wrong)
			}
		})
		check()
		r.says(id, "“b/one” on T001 cannot be read", "1 file in the pack in block",
			"T001 has failed its check. 4 of 7 files cannot be read. 1 of them exists on the NAS. 2 of them exist on other tapes. 1 of them exists nowhere else.")
		// a/1 and a/3 can be read, but their pack is one file on the tape.
		if w := r.waiting(); w != "a/1 a/3 b/two c/large" {
			t.Errorf("%s wait", w)
		}
		const left = "3 read, 4 wrong, 0 not read: 1 NAS, 2 tapes, 0 only here, 1 nowhere"
		r.wantLeft(number, left)
		if _, at := r.left(number); at.Unix() != r.get(id).StartedAt.Unix() {
			t.Errorf("the tape was read at %v, and the check began at %v", at, r.get(id).StartedAt)
		}

		// The same again is the same problem.
		first, _ := r.problem(number)
		r.check(tp, number)
		if p, _ := r.problem(number); p == nil || p.ID != first.ID {
			t.Errorf("the problem is %+v, want number %d", p, first.ID)
		}
		r.wantFailed(number, facts, "b/one:T2 a/2:lost b/two:nas b/three:T2")

		r.must(tp.ClearFaults())
		r.check(tp, number)
		r.wantPassed(number)
		r.wantLeft(number, "")
		if w := r.waiting(); w != "c/large" {
			t.Errorf("%s wait after the check", w)
		}
		if p, err := problem.Get(t.Context(), r.store.Read(), first.ID); err != nil || p.ResolvedAt == nil || p.Action != "" {
			t.Errorf("the problem is %+v, %v", p, err)
		}
	})
}

// After a place that cannot be read, pack.Read leaves out what is close to it. Such files are
// tried one by one, so that only those are in the list that cannot be read.
func TestFilesNearAnUnreadablePlace(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var at map[string]int64
		tp, number := r.tape(1, func(h *hand) { at = h.pack("a/pack-1.tar", "a/1", "a/2", "a/3") })
		r.drive.Set(func() { r.drive.Spots = map[string]int64{"a/pack-1.tar": at["a/1"] + 1000} })
		r.check(tp, number)
		r.wantFailed(number, problem.CheckFacts{Files: 3, Unreadable: 1, OnNAS: 1}, "a/1:nas")
		r.wantLeft(number, "2 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
		r.drive.Set(func() {
			if r.drive.Wrong != 0 {
				t.Errorf("the history of the drive gets %d files, but the drive notices them by itself", r.drive.Wrong)
			}
		})
	})
}

// A tape that is dead from some point on does not keep the drive for weeks.
func TestADeadTapeEnds(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var names []string
		for i := range 60 {
			names = append(names, "d/"+strings.Repeat("x", i+1))
		}
		r.scan(append(names, files...)...)
		tp, number := r.tape(1, func(h *hand) { h.pack("d/pack-1.tar", names...) })
		r.must(tp.MakeUnreadable("d/pack-1.tar", 0))
		r.check(tp, number)
		if _, f := r.problem(number); f != (problem.CheckFacts{Files: 60, Unreadable: 60, OnNAS: 60}) {
			t.Errorf("the facts are %+v", f)
		}
		r.drive.Set(func() {
			if r.drive.Opens > 2*maxTries+5 {
				t.Errorf("the pack was opened %d times", r.drive.Opens)
			}
		})
	})
}

// Parts have hashes of their own, and other tapes can have other parts.
func TestAnUnreadablePart(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		second := ""
		tp, number := r.tape(1, func(h *hand) {
			h.part("c/large", 0, 1_000_000)
			second = h.part("c/large", 1_000_000, 3_000_000)
		})
		r.tape(2, func(h *hand) { h.part("c/large", 500_000, 3_000_000) })
		r.gone("c/large")
		r.must(tp.Corrupt(second, 1_500_000))
		r.check(tp, number)
		r.wantFailed(number, problem.CheckFacts{Files: 2, Unreadable: 1, OnTapes: 1, CopyPlace: "Home"}, "c/large:T2")
	})
}

// The catalog has a file where the tape has none, or another one.
func TestAFileThatIsNotThere(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) {
			h.files("b/one", "b/two", "b/three", "b/empty")
			h.r.must(h.Volume.Remove("b/two"))
			h.r.must(h.Volume.Remove("b/empty"))
			h.put("b/two", []byte("something shorter at another place"))
			h.names = h.names[:3] // the entry of b/two has the place of the new file
		})
		r.check(tp, number)
		r.wantFailed(number, problem.CheckFacts{Files: 4, Unreadable: 2, OnNAS: 2}, "b/two:nas b/empty:nas")
	})
}

// What nobody has read back does not count, so it cannot be lost either.
func TestWhatWasNeverReadBack(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) {
			h.files("b/one", "b/two")
			h.pack("a/pack-1.tar", "a/1", "a/2")
			h.unverified[1], h.unverified[2] = true, true
		})
		r.must(errors.Join(tp.Corrupt("b/two", 0), tp.Corrupt("a/pack-1.tar", 5000)))
		id := r.check(tp, number)
		r.wantPassed(number)
		r.says(id, "2 files on T001, or packs, were left out", "read back, 1 file.")
		if w := r.waiting(); w != "a/1 a/2 a/3 b/two b/three b/empty c/large" {
			t.Errorf("%s wait", w)
		}
	})
}

// A pause and a power cut cost little: what was read is not read again, and what was found
// stays.
func TestTheCheckGoesOn(t *testing.T) {
	t.Parallel()
	for name, interrupt := range map[string]func(r *rig, id int64, tp *fake.Tape){
		"pause": func(r *rig, id int64, _ *fake.Tape) {
			_, err := r.engine.Pause(r.t.Context(), id)
			r.must(err)
			r.until(id, job.Paused)
			if t := r.tapeOf("T001"); !t.Suspect || !t.Full || !strings.Contains(r.waiting(), "b/one") {
				r.t.Errorf("during the pause, the tape is %+v, and %s wait", t, r.waiting())
			}
			_, err = r.engine.Resume(r.t.Context(), id)
			r.must(err)
		},
		"restart": func(r *rig, _ int64, _ *fake.Tape) { r.stop(); r.start(r.store) },
		"drive gone": func(r *rig, _ int64, _ *fake.Tape) {
			r.drive.PowerOff()
			r.wait(time.Minute)
			r.drive.PowerOn()
		},
		"power cut": func(r *rig, _ int64, _ *fake.Tape) { r.crash()() },
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.tape(1, func(h *hand) { h.files("b/one", "b/two"); h.part("c/large", 0, 3_000_000); h.files("b/three") })
				r.must(tp.Corrupt("b/one", 5))
				reached := make(chan struct{})
				once := sync.OnceFunc(func() { close(reached) })
				r.drive.Set(func() {
					r.drive.Opened = func(name string) {
						if strings.HasPrefix(name, "c/large") {
							once()
						}
					}
				})
				r.insert(tp)
				id := r.queue(number)
				<-reached
				interrupt(r, id, tp)
				r.until(id, job.Done)
				r.wantFailed(number, problem.CheckFacts{Files: 4, Unreadable: 1, OnNAS: 1}, "b/one:nas")
				r.wantLeft(number, "3 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
				if j := r.get(id); j.Progress.Done != j.Progress.Total {
					t.Errorf("the progress is %+v", j.Progress)
				}
			})
		})
	}
}

// What was read before a pause counts for nothing if the tape had trouble during the pause.
func TestTroubleDuringAPause(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) { h.files("b/one"); h.part("c/large", 0, 3_000_000); h.files("b/two") })
		r.insert(tp)
		id := r.queue(number)
		for r.get(id).Progress.Done.Files == 0 {
			r.wait(10 * time.Millisecond)
		}
		_, err := r.engine.Pause(t.Context(), id)
		r.must(err)
		r.until(id, job.Paused)
		r.must(tp.Corrupt("b/one", 5))
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Suspect(number) }))
		_, err = r.engine.Resume(t.Context(), id)
		r.must(err)
		r.until(id, job.Done)
		r.says(id, "Something went wrong with T001 since the check has begun")
		r.wantFailed(number, problem.CheckFacts{Files: 3, Unreadable: 1, OnNAS: 1}, "b/one:nas")
		r.wantLeft(number, "2 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
		if j := r.get(id); j.Progress.Done != j.Progress.Total {
			t.Errorf("the progress is %+v", j.Progress)
		}
	})
}

// What was found stays after a cancel: the tape is suspect, but nothing says that it was
// checked as a whole.
func TestCancel(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) { h.files("b/one"); h.part("c/large", 0, 3_000_000); h.files("b/two") })
		r.must(tp.Corrupt("b/one", 5))
		r.insert(tp)
		id := r.queue(number)
		for r.get(id).Progress.Done.Files == 0 {
			r.wait(10 * time.Millisecond)
		}
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, job.Cancelled)
		if p, _ := r.problem(number); p != nil {
			t.Errorf("there is the problem %+v", p)
		}
		if one := r.tapeOf(number); !one.Suspect || one.CheckedAt != nil || r.unreadable(number) != "b/one:nas" {
			t.Errorf("the tape is %+v with %q", one, r.unreadable(number))
		}

		// What it has read is known, and nothing else.
		r.gone("c/large", "b/two")
		_, at := r.left(number)
		r.wantLeft(number, "0 read, 1 wrong, 2 not read: 1 NAS, 0 tapes, 2 only here, 0 nowhere")

		// A check to the end knows everything, and the next one takes that back only as far as
		// it comes.
		r.wait(time.Hour)
		r.check(tp, number)
		r.wantLeft(number, "2 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
		_, whole := r.left(number)
		r.must(tp.ClearFaults())
		r.insert(tp)
		id = r.queue(number)
		for r.get(id).Progress.Done.Files == 0 {
			r.wait(10 * time.Millisecond)
		}
		_, err = r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, job.Cancelled)
		r.wantLeft(number, "3 read, 0 wrong, 0 not read: 0 NAS, 0 tapes, 0 only here, 0 nowhere")
		if _, now := r.left(number); !now.Equal(whole) || !at.Before(whole) {
			t.Errorf("the tape was read at %v, then at %v and %v", at, whole, now)
		}
	})
}

func TestWhichTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		other, _ := r.tape(2, func(h *hand) { h.files("b/one") })
		blank, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5})
		r.must(err)
		untouched := r.untouched(other)

		id := r.queue(number)
		r.until(id, job.Waiting)
		r.says(id, "Insert the tape T001.")
		// A tape of the catalog stays in the drive, any other one is ejected.
		for _, wrong := range []struct {
			tape  *fake.Tape
			says  string
			stays bool
		}{{other, "It was left in the drive, and nothing was written to it.", true}, {blank, "It was ejected, and nothing was written to it.", false}} {
			r.insert(wrong.tape)
			for range 100 {
				r.wait(time.Second)
				if w := r.get(id).Wait; w != nil && w.WrongTape != "" && (w.Kept != "") == wrong.stays {
					break
				}
			}
			r.says(id, wrong.says, "nothing was written")
			if wrong.tape.State().Ejected == wrong.stays {
				t.Errorf("%s: the tape is %+v", wrong.says, wrong.tape.State())
			}
			r.insert(nil)
		}
		untouched()
		r.must(tp.SetWriteProtected(true))
		r.insert(tp)
		r.until(id, job.Done)
		r.wantPassed(number)
	})
}

// After a power cut during writing, LTFS would repair the tape, which writes to it.
func TestATapeThatNeedsARepair(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		r.drive.Set(func() { r.drive.MountError = tape.ErrNeedsRepair })
		check := r.untouched(tp)
		r.insert(tp)
		id := r.queue(number)
		r.until(id, job.Waiting)
		r.says(id, "close its write-protect tab", "Then insert T001 again.")

		r.insert(tp) // and the tab is still open
		r.wait(time.Minute)
		r.until(id, job.Waiting)
		r.insert(nil)
		r.must(tp.SetWriteProtected(true))
		r.drive.Set(func() { r.drive.MountError = nil })
		r.insert(tp)
		r.until(id, job.Done)
		r.wantPassed(number)
		check()
	})
}

// If LTFS cannot open the right tape, nothing on it can be read. But an error that says nothing
// about the tape stops the job.
func TestATapeThatCannotBeMounted(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		r.drive.Set(func() { r.drive.MountError = errors.New("no such program") })
		r.insert(tp)
		id := r.queue(number)
		r.until(id, job.Stopped)
		if p, _ := r.problem(number); p != nil || r.tapeOf(number).Suspect {
			t.Errorf("there is the problem %+v", p)
		}
		r.drive.Set(func() { r.drive.MountError = tape.ErrMedia })
		r.zips.fail = errors.New("no room") // which is no reason to end the job
		_, err := r.engine.Resume(t.Context(), id)
		r.must(err)
		r.until(id, job.Done)
		r.wantFailed(number, problem.CheckFacts{Files: 9, Unreadable: 9, OnNAS: 9, Description: true},
			"b/empty:nas b/one:nas a/1:nas a/2:nas a/3:nas b/two:nas c/large:nas c/large:nas b/three:nas")
		r.wantLeft(number, "0 read, 9 wrong, 0 not read: 9 NAS, 0 tapes, 0 only here, 0 nowhere")
		if !slices.Equal(r.zips.told, []string{"0:no"}) {
			t.Errorf("about the previews, the job says %q", r.zips.told)
		}

		r.drive.Set(func() { r.drive.MountError = nil })
		r.check(tp, number)
		r.wantPassed(number)
	})
}

// A tape that somebody has marked as damaged counts again if everything can be read.
func TestADamagedTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		mark := func(is library.Condition) {
			_, err := r.library.Mark(t.Context(), number, is)
			r.must(err)
		}
		// What has damaged it came after this check.
		r.check(tp, number)
		mark(library.Damaged)
		r.wantLeft(number, "")
		if r.waiting() == "" {
			t.Error("a damaged tape counts")
		}
		r.must(tp.Corrupt("b/one", 5))
		r.check(tp, number)
		if one := r.tapeOf(number); one.Condition != library.Damaged || r.unreadable(number) != "b/one:nas" {
			t.Errorf("the tape is %+v", one)
		}
		r.wantLeft(number, "8 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
		r.must(tp.ClearFaults())
		r.check(tp, number)
		r.wantPassed(number)
		if w := r.waiting(); w != "" {
			t.Errorf("%s wait", w)
		}

		// Whoever loses the tape can do nothing about what its check has found.
		r.must(tp.Corrupt("b/one", 5))
		r.check(tp, number)
		mark(library.Lost)
		if p, _ := r.problem(number); p != nil {
			t.Errorf("the lost tape has the problem %+v", p)
		}
		mark(library.OK)
		if w := r.waiting(); w != "b/one" {
			t.Errorf("%q waits after the tape was found", w)
		}

		// A failed check is how people find out that a tape is damaged. They need not read it
		// again.
		const left = "8 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere"
		r.wantLeft(number, left)
		mark(library.Damaged)
		r.wantLeft(number, left)
	})
}

// A tape without an end of data can be read completely, and stays damaged all the same.
func TestATapeWithoutAnEndOfData(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		jobtest.LoseEnd(t, r.shelf, tp)
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.NoEnd(number) }))
		before := r.waiting()
		if before == "" {
			t.Error("a tape without an end of data counts")
		}
		id := r.check(tp, number)
		r.says(id, "9 files", "no end of data", "no check makes it count again")
		one := r.tapeOf(number)
		if one.Condition != library.Damaged || one.NoEndAt == nil || one.CheckedAt != nil || one.CheckFailedAt != nil || r.waiting() != before {
			t.Errorf("after the check, the tape is %+v, and %q waits", one, r.waiting())
		}
		if p, _ := r.problem(number); p != nil {
			t.Errorf("there is the problem %+v", p)
		}
		r.wantLeft(number, "9 read, 0 wrong, 0 not read: 0 NAS, 0 tapes, 0 only here, 0 nowhere")
	})
}

func TestWhatIsRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		_, number := r.tape(1, all)
		refused := func(params string, code fault.Code, says string) {
			t.Helper()
			_, err := r.queueRaw(params)
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
				t.Errorf("%s: %v, want %s with %q", params, err, code, says)
			}
		}
		one := `{"tape":"` + number + `"}`
		refused(`{}`, fault.BadRequest, "tape")
		refused(`{"tape":"T001","force":true}`, fault.BadRequest, "has the parameter tape")
		refused(`{"tape":"T099"}`, fault.NotFound, "T099")
		id := r.queue(number)
		refused(one, fault.Conflict, "is being checked already")
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, job.Cancelled)
		_, err = r.library.Mark(t.Context(), number, library.Lost)
		r.must(err)
		refused(one, fault.Conflict, "mark it as found first")
		_, err = r.library.Mark(t.Context(), number, library.Destroyed)
		r.must(err)
		refused(one, fault.Conflict, "nobody relies on it")
	})
}

func TestCheckAndTakes(t *testing.T) {
	now := time.Now()
	full := library.Tape{ID: "T001", UUID: "x", WrittenAt: &now, Generation: 5, Condition: library.OK, Usage: tape.Usage{Capacity: 1500e9, Free: 0}}
	if got := Takes(full, 140e6); got < 2*time.Hour || got > 4*time.Hour {
		t.Errorf("a full LTO-5 tape takes %v", got)
	}
	if err := Check(full, nil); err != nil {
		t.Error(err)
	}
	if err := Check(library.Tape{ID: "T002", Condition: library.OK}, nil); err == nil {
		t.Error("a tape that nobody has written can be checked")
	}
}

// The catalog can have several files at one place.
func TestPlaces(t *testing.T) {
	at := func(block int64) tape.Position { return tape.Position{Partition: "b", Block: block} }
	list := []tape.File{{Path: "_tapeshelf/tape.json", Size: 9, Position: at(1)}, {Path: "empty"}, {Path: "empty-2"}, {Path: "one", Size: 5, Position: at(2)}, {Path: "x", Size: 5, Position: at(3)}, {Path: "two", Size: 5, Position: at(4)}, {Path: "y", Size: 5, Position: at(5)}}
	file := func(id, block, size int64) catalog.ToCheck {
		return catalog.ToCheck{Unverified: catalog.Unverified{Recorded: catalog.Recorded{ID: id, Partition: "b", Block: block, Size: size}}}
	}
	empty := catalog.ToCheck{Unverified: catalog.Unverified{Recorded: catalog.Recorded{ID: 1}, Path: "empty"}}
	p := newPlaces(append([]tape.File{}, list...), catalog.Recorded{})
	for i, want := range []struct {
		file    catalog.ToCheck
		there   bool
		unknown int64
	}{{empty, true, 0}, {file(2, 2, 5), true, 1}, {file(3, 2, 5), true, 0}, {file(4, 4, 5), true, 1}, {file(5, 4, 6), false, 0}, {file(6, 9, 5), false, 1}} {
		if e := p.next(want.file); e.there != want.there || e.unknown != want.unknown || int64(len(e.names)) != want.unknown {
			t.Errorf("file %d is %+v", i, e)
		}
	}
	if n, _ := p.rest(); n != 0 {
		t.Errorf("%d files are left", n)
	}
	// After a pause, the next one can have the place of the last one.
	p = newPlaces(append([]tape.File{}, list...), file(2, 2, 5).Recorded)
	if e := p.next(file(3, 2, 5)); !e.there || e.unknown != 0 {
		t.Errorf("after a pause, the file is %+v", e)
	}
	if n, names := p.rest(); n != 3 || names[0] != "x" {
		t.Errorf("after a pause, %d files are left: %q", n, names)
	}
}

// Nobody has to bring a tape that was lost meanwhile, or that another drive cannot read.
func TestTheTapeIsNotNeededAnyMore(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do   func(r *rig, number string)
		says string
	}{
		"lost": {func(r *rig, number string) {
			_, err := r.library.Mark(r.t.Context(), number, library.Lost)
			r.must(err)
		}, "is lost"},
		"another drive": {func(r *rig, _ string) {
			newer, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1-NEWER", Generation: 8})
			r.must(err)
			r.drive = &jobtest.ReadOnly{Drive: newer, T: r.t}
			r.stop()
			r.start(r.store)
			page, err := r.engine.List(r.t.Context(), []job.State{job.Waiting}, paging.Request{Limit: 1})
			r.must(err)
			_, err = r.engine.Skip(r.t.Context(), page.Items[0].ID) // so that any drive can have it
			r.must(err)
		}, "T001 is an LTO-5 tape, which this drive cannot read."},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				_, number := r.tape(1, all)
				id := r.queue(number)
				r.until(id, job.Waiting)
				tt.do(r, number)
				r.wait(time.Minute)
				if j := r.get(id); j.State != job.Failed && j.State != job.Stopped {
					t.Errorf("the job is %s", r.get(id).State)
				}
				r.says(id, tt.says)
			})
		})
	}
}
