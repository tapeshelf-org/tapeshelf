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
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

var threeOld = []string{"T001", "T002", "T003"}

// until is for serve: it ends when a drive is held.
func until(held <-chan struct{}) func(*job.Job) bool {
	return func(*job.Job) bool {
		select {
		case <-held:
			return true
		default:
			return false
		}
	}
}

// bothWays runs a test with one drive and with two.
func bothWays(t *testing.T, f func(t *testing.T, m *moving, two bool)) {
	t.Parallel()
	for _, two := range []bool{false, true} {
		t.Run(fmt.Sprintf("two drives %v", two), func(t *testing.T) {
			withMoves(t, two, func(t *testing.T, m *moving) { f(t, m, two) })
		})
	}
}

// last is the number of the newest tape of a job.
func (m *moving) last(id int64) string {
	all := m.get(id).Tapes
	return all[len(all)-1]
}

// The power fails after an operation of one of the drives, and the user brings the tapes again. The
// result is always one complete new tape, and the old ones are the only ones that count.
func TestPowerCutDuringAMove(t *testing.T) {
	t.Parallel()
	var adopted atomic.Int32
	for _, of := range []struct {
		drive        string
		two          bool
		from, to, by int
		spool        int64
	}{
		{"the only drive", false, 1, 60, 5, jobtest.Everywhere},
		{"the one that writes", true, 1, 34, 4, jobtest.Everywhere},
		{"the one that reads", true, 2, 18, 5, jobtest.Everywhere},
		{"the only drive, with a spool", false, 4, 60, 14, 5_000_000},
		{"the one that writes, with a spool", true, 5, 34, 5, 5_000_000},
	} {
		for n := of.from; n <= of.to; n += max(of.by*step/2, 1) {
			t.Run(fmt.Sprintf("%s %d", of.drive, n), func(t *testing.T) {
				withMovesTo(t, 7, of.two, of.spool, func(t *testing.T, m *moving) {
					m.three()
					drive := m.drive
					if of.drive == "the one that reads" {
						drive = m.second
					}
					held, release := drive.HoldAfter(n)
					id := m.start()
					if j := m.serve(id, until(held)); j.State.Finished() {
						t.Fatalf("the job has only %d operations", len(drive.Operations()))
					}
					restart := m.crash(func() {
						if of.two {
							m.other.PowerOff()
							m.other.PowerOn()
						}
					})
					go release()
					restart()
					m.done(id)
					m.wantMoved(m.last(id), threeOld)
					m.wantOld()
					m.wantEmpty()
					if strings.Contains(m.says(id), "Nothing of that is written again.") {
						adopted.Add(1)
					}
				})
			})
		}
	}
}

// Somebody cancels the job when a part of the second old tape is on the new one. Nothing is left of it,
// and the next job begins again.
func TestCancelAMove(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.three()
		id := m.start()
		m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 1 })
		m.refused(fault.Conflict, "Job 1 moves a collection already")
		_, err := m.engine.Pause(t.Context(), id)
		m.must(err)
		m.until(id, func(j *job.Job) bool { return j.State == job.Paused })
		m.wantOld()
		_, err = m.engine.Cancel(t.Context(), id)
		m.must(err)
		m.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
		m.wantEmpty()
		m.wantOld()
		if got := m.tapeOf("T004"); got.Condition != library.Retired {
			t.Errorf("T004 is %+v", got)
		}
		if left, err := m.store.Read().ListMissingFiles(t.Context(), allMissing); err != nil || len(left) > 0 {
			t.Errorf("the list still has %v, %v", left, err)
		}
		// One new tape is ready, but the other volume is only on an old one.
		m.notReplaced(id, Replacement{}, "was not done, so not everything is on new tapes", nil)

		again := m.start()
		m.done(again)
		m.wantMoved("T005", threeOld)
		m.wantOld()
	})
}

// A new tape is of no use after some of the old ones are on it. All of them are read again for the next
// one.
func TestMoveToABadTape(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.three()
		id := m.start()
		m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 2 })
		m.must(m.tape("T004").FailWritesAt(600_000))
		m.done(id)
		m.wantMoved("T005", threeOld)
		m.wantOld()
		m.wantEmpty()
		if got := m.tapeOf("T004"); got.Condition != library.Damaged {
			t.Errorf("T004 is %+v", got)
		}
		m.wantSays(id, "The job reads everything again, and writes it on the next blank tape.")
	})
}

// The drive with the old tapes does not come back, and the other one goes on alone. What is on the new
// tape stays there.
func TestTheOldDriveStaysAway(t *testing.T) {
	withMoves(t, true, func(t *testing.T, m *moving) {
		m.three()
		id := m.start()
		m.serve(id, func(j *job.Job) bool { // it has asked for the second old tape
			return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 1 && j.Wait != nil && j.Wait.Tape == "T002"
		})
		before, err := m.catalog.Unverified(t.Context(), m.tapeOf("T004").Row, catalog.Recorded{}, 100)
		m.must(err)
		m.other.PowerOff()
		waits := time.Now()
		m.serve(id, func(*job.Job) bool { return time.Since(waits) > 10*time.Second }) // the tape is in the other drive now
		m.wait(10 * time.Minute)
		if j := m.get(id); j.Pair == nil || j.State != job.Waiting {
			t.Errorf("the job goes on without room in the staging folder: %s", m.says(id))
		}
		m.free.Store(1e15)
		m.wait(10 * time.Minute)
		if j := m.get(id); j.Pair != nil {
			t.Errorf("the job still waits for the drive: %s", m.says(id))
		}
		m.done(id)
		m.wantMoved("T004", threeOld)
		m.wantOld()
		m.wantEmpty()
		m.wantSays(id, "The other drive is not free, so what is left goes through the staging folder")
		if len(before) == 0 {
			t.Error("nothing was on the new tape when the drive went")
		}
	})
}

// An old tape is lost when the job comes to it. What it had comes from the NAS and from its second copy.
func TestAnOldTapeIsLostMeanwhile(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.free.Store(1e15)
		m.volume(1, one("a/1"), packOf("b/one"), packOf("b/two"))
		m.volume(2, one("a/2"), one("a/3"))
		m.copy = 2
		m.volume(2, one("a/2"), one("a/3"))
		m.remember()
		m.must(os.Remove(filepath.Join(m.nas, "a/3")))
		id := m.start()
		m.serve(id, func(j *job.Job) bool {
			return j.State == job.Waiting && (j.Wait.Tape == "T002" || j.Wait.Also != nil && j.Wait.Also.Tape == "T002")
		})
		m.mark("T002", library.Lost)
		m.done(id)
		m.wantMoved("T003", []string{"T001", "T002"})
		m.wantEmpty()
		got := m.moved(id).Tapes[0].From[1]
		if got.Tape != "T002" || got.Files != 2 || got.FromNAS != 1 || got.FromOthers != 1 || !slices.Equal(got.Others, []string{"T102"}) || got.Missing != 0 {
			t.Errorf("the job says %+v", got)
		}
		m.wantSays(id, "1 file came from the NAS. 1 file came from T102.")
	})
}

// The first copy of a volume does not count any more, so the second one is read. One that only the
// first copy had is not copied.
func TestMoveFromTheSecondCopy(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"), one("a/2"))
		m.copy = 2
		m.volume(1, one("a/1"), one("a/2"))
		m.copy = 0
		m.volume(2, one("a/3"))
		m.mark("T001", library.Damaged)
		m.remember()
		id := m.start()
		m.done(id)
		if from := m.moved(id).Tapes[0].From; from[0].Tape != "T101" || from[1].Tape != "T002" {
			t.Errorf("the files come from %+v", from)
		}
		m.wantMoved("T003", []string{"T101", "T002"})
	})
}

// The staging folder loses what it has. As long as the files have no names on the new tape, only the old
// tape of the round is read again, and otherwise the job begins with another new tape. What has another
// content is found only when it is written, and the files have their names by then.
func TestStagingLosesFilesOfAMove(t *testing.T) {
	t.Parallel()
	for _, named := range []bool{false, true} {
		t.Run(fmt.Sprintf("with names %v", named), func(t *testing.T) {
			withMoves(t, false, func(t *testing.T, m *moving) {
				m.three()
				id := m.start()
				lose := func() {
					all, err := filepath.Glob(filepath.Join(m.mover.Folder(id), "[0-9]*"))
					m.must(err)
					if len(all) < 2 {
						t.Fatalf("the folder has %v", all)
					}
					for _, file := range all {
						info, err := os.Stat(file)
						m.must(err)
						size := info.Size()
						if !named {
							size = 0
						}
						m.must(os.WriteFile(file, make([]byte, size), 0o600))
						m.must(os.Chtimes(file, time.Time{}, info.ModTime()))
					}
				}
				number, says := "T004", "The staging folder does not have everything any more that was read for T002. So that is read again."
				if named {
					number, says = "T005", "T004 does not have everything that it should, so the job goes on with another tape."
					m.serve(id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Tape == "T004" })
					lose()
				} else {
					m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 1 })
					held, release := m.drive.HoldAfter(5)
					m.serve(id, until(held))
					restart := m.crash(lose)
					go release()
					restart()
				}
				m.done(id)
				m.wantSays(id, says)
				m.wantMoved(number, threeOld)
				m.wantOld()
				m.wantEmpty()
			})
		})
	}
}

// Whatever the reason is, a new tape that lacks something is never finished. The next one would lack the
// same, so the job ends, and does not take one blank tape after the other.
func TestAMoveIsNotWhole(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.three()
		id := m.start()
		m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 3 })
		written, err := m.store.Read().ListToCheck(t.Context(), gen.ListToCheckParams{Tape: m.tapeOf("T004").Row, Count: 100})
		m.must(err)
		m.must(m.catalog.Forget(t.Context(), []int64{written[0].TapeFile.ID}))
		if j := m.serve(id, nil); j.State != job.Failed || len(m.made) != 1 {
			t.Errorf("the job has used %d blank tapes: %s", len(m.made), m.says(id))
		}
		m.wantSays(id, "T004 does not have everything that is on T001: 1 file is missing, namely “b/empty”.", "the old tapes count as before.")
		m.wantOld()
		m.stillCount(threeOld...)
		m.wantEmpty()
		if got := m.tapeOf("T004"); got.Condition != library.Retired {
			t.Errorf("T004 is %+v", got)
		}

		again := m.start()
		m.done(again)
		m.wantMoved("T005", threeOld)
		m.wantOld()
	})
}

// Not everything fits on one new tape. The job ends after the first one, which stays, and the next job
// does only the rest.
func TestSeveralNewTapes(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.three()
		used := m.tapeOf("T001").Usage.Used() + m.tapeOf("T002").Usage.Used()
		m.mover.Capacity = used + 1
		id := m.start()
		m.notReplaced(id, Replacement{}, "has not read back everything on the new tapes yet", nil)
		m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).At == 1 })
		m.notReplaced(id, Replacement{}, "has not read back everything on the new tapes yet", nil)
		m.wantMoved("T004", []string{"T001", "T002"})
		if tp := m.tapeOf("T004"); tp.Name != "Games Vol. 1–2" || !tp.Full {
			t.Errorf("the first new tape is %+v", tp)
		}
		_, err := m.engine.Cancel(t.Context(), id)
		m.must(err)
		m.serve(id, nil)
		m.wantOld()
		if one, two := m.tapeOf("T004"), m.moved(id).Tapes[1].Tape; one.Condition != library.Standby || two == "" {
			t.Errorf("T004 is %+v, and the other one %q", one, two)
		}

		again := m.start()
		if j := m.get(again); !slices.Contains(j.Tapes, "T003") || slices.Contains(j.Tapes, "T001") {
			t.Errorf("the second job has the tapes %v", j.Tapes)
		}
		m.done(again)
		number := m.last(again)
		m.wantMoved("T004", []string{"T001", "T002"})
		m.wantMoved(number, []string{"T003"})
		if tp := m.tapeOf(number); tp.Name != "Games Vol. 3" || tp.Full {
			t.Errorf("the second new tape is %+v", tp)
		}
		m.wantOld()
		m.wantEmpty()
		m.refused(fault.Conflict, "Everything on the old tapes of Games was moved already.")

		m.notReplaced(again, Replacement{Missing: 1}, "Nothing is missing on the new tapes now", map[string]any{"missing_files": int64(0)})
		m.notReplaced(id, Replacement{}, "was not done", nil) // although its tape is good
		m.notReplaced(999, Replacement{}, "There is no job 999", nil)
		changed, err := m.mover.Replace(t.Context(), again, Replacement{})
		m.must(err)
		var ids []string
		for _, tp := range changed {
			ids = append(ids, tp.ID)
		}
		if want := []string{"T001", "T002", "T003", "T004", number}; !slices.Equal(ids, want) {
			t.Errorf("Replace returns %v, want %v", ids, want)
		}
		if _, err := m.mover.Replace(t.Context(), again, Replacement{}); err == nil || !strings.Contains(err.Error(), "waits for the place of an old one") {
			t.Errorf("the second time: %v", err)
		}
		for name, on := range m.counted() {
			for row := range on {
				if row <= 3 {
					t.Errorf("%s still counts on %v", name, on)
				}
			}
			if len(on) == 0 {
				t.Errorf("%s is nowhere", name)
			}
		}
		for old, by := range map[string]string{"T001": "T004", "T002": "T004", "T003": number} {
			if tp := m.tapeOf(old); tp.Condition != library.Replaced || tp.ReplacedBy != by {
				t.Errorf("%s is %+v", old, tp)
			}
		}
		m.refused(fault.Conflict, "nothing on tapes that are older than LTO-7")
	})
}

func TestMoveIsRefused(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.refused(fault.Conflict, "Games has nothing on tapes that are older than LTO-7")
		_, err := m.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "docs", Name: "Docs", Kind: "snapshot", LabelName: "Docs", Copies: 1, CreatedAt: time.Now()})
		m.must(err)
		m.three()
		for slug, code := range map[string]fault.Code{"docs": fault.Conflict, "nothing": fault.NotFound, "": fault.BadRequest} {
			_, err := m.engine.Queue(t.Context(), MoveRequest{Collection: slug}.Spec())
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
				t.Errorf("%q gets %v", slug, err)
			}
		}
		m.free.Store(1000)
		m.refused(fault.Conflict, "With one drive, each old tape goes through the staging folder.")
		m.free.Store(1e15)
		m.mover.Capacity = 10_000
		m.refused(fault.Conflict, "A volume is always on one tape.")
		m.mover.Capacity = capacity
		m.mover.c.PreviewsOn = func(_ context.Context, volume string) (all, missing int64, err error) { return 5, 2, nil }
		m.refused(fault.Conflict, "T001 has 2 previews that tapeshelf does not keep itself")
		m.mover.c.PreviewsOn = nil
		m.drives.SetRole("HU1", drives.RoleFinishVolumes)
		m.refused(fault.Conflict, "No connected drive here begins new volumes")
		m.drives.SetRole("HU1", drives.RoleReadOnly)
		m.refused(fault.Conflict, "No connected drive here begins new volumes")
	})
}

// A drive of a generation that cannot read the old tapes needs the old drive next to it.
func TestMoveNeedsTheOldDrive(t *testing.T) {
	withMovesTo(t, 9, true, jobtest.Everywhere, func(t *testing.T, m *moving) {
		m.three()
		m.drives.Set(m.drive)
		m.refused(fault.Conflict, "The LTO-9 drive cannot read T001, which is an LTO-5 tape")
		m.drives.Set(m.drive, m.second)
		id := m.start()
		m.done(id)
		m.wantMoved("T004", threeOld)
		m.wantOld()
	})
}

// Not one file of the old tapes can be read, the NAS has none of them any more, and only a copy at
// another place has one. The job fails as a rebuild does, before it has formatted a blank tape: no new
// tape is left, and the old tapes are the ones that count.
func TestNothingToMove(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.free.Store(1e15)
		m.volume(1, one("a/1"), one("a/2"), packOf("b/one"), packOf("b/two"))
		m.volume(2, one("a/3"))
		m.copy = 2
		m.volume(2, one("a/3"))
		m.copy = 0
		_, err := m.library.AddPlace(t.Context(), library.PlaceChanges{Name: new("Family house")})
		m.must(err)
		_, err = m.library.Edit(t.Context(), "T102", m.tapeOf("T102").Version, library.Changes{Place: new("family-house")})
		m.must(err)
		m.must(errors.Join(m.tape("T001").MakeUnreadable("a/1", 0), m.tape("T001").MakeUnreadable("a/2", 0),
			m.tape("T001").MakeUnreadable("b/pack-0001.tar", 0), m.tape("T002").MakeUnreadable("a/3", 0)))
		m.deletes("a/1", "a/2", "a/3", "b/one", "b/two")
		id := m.start()
		if j := m.serve(id, nil); j.State != job.Failed {
			t.Fatalf("the job has not failed: %s", m.says(id))
		}
		m.wantSays(id, "Nothing that is on T001 could be read now. 4 files are nowhere any more.", "Nothing that is on T002 could be read now. 1 file is only on T102",
			"Nothing that is on T001 and T002 could be read now, so there is nothing to move. 1 file is only on T102, which nobody has brought. 4 files are nowhere any more. No blank tape was used, and the old tapes count as before.")
		if two { // and the second one after the round of the first one has found nothing
			m.wantSays(id, "The first file of T001 could not be read, so nothing goes straight to the new tape.", "The first file of T002 could not be read")
		}
		m.wantEmpty()
		m.wantOld()
		all, err := m.library.Tapes(t.Context())
		m.must(err)
		for _, tp := range all {
			if tp.Generation == m.to {
				t.Errorf("a new tape is left: %+v", tp)
			}
		}
		if want := map[bool]int{false: 0, true: 1}[two]; len(m.made) != want { // two drives look at both tapes
			t.Errorf("the job has asked for %d blank tapes, want %d", len(m.made), want)
		}
		for _, tp := range m.made {
			if tp.State().Content != tape.ContentBlank {
				t.Errorf("a blank tape has %v now", tp.State().Content)
			}
		}
		if left, err := m.store.Read().ListMissingFiles(t.Context(), allMissing); err != nil || len(left) > 0 {
			t.Errorf("the list still has %v, %v", left, err)
		}
	})
}

// The first old tape gives nothing, and the second one does. The new tape is formatted only then, and
// lacks what the first one had.
func TestMoveBeginsWithNothing(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.free.Store(1e15)
		m.volume(1, one("a/1"), one("a/2"))
		m.volume(2, one("a/3"), packOf("b/one"), packOf("b/two"))
		m.must(errors.Join(m.tape("T001").MakeUnreadable("a/1", 0), m.tape("T001").MakeUnreadable("a/2", 0)))
		m.deletes("a/1", "a/2")
		id := m.start()
		m.done(id)
		m.wantMoved("T003", []string{"T001", "T002"}, "a/1", "a/2")
		m.wantOld() // their conditions only: a/1 and a/2 do not count any more, because they cannot be read
		m.wantEmpty()
		m.wantSays(id, "Nothing that is on T001 could be read now. 2 files are nowhere any more.", "Everything on T002 is on T003: 3 files.",
			"T003 has what could be read of T001 and T002, and all of it was read back. 2 files are missing")
		if len(m.made) != 1 {
			t.Errorf("the job has asked for %d blank tapes", len(m.made))
		}
		for i, want := range []MovedFrom{{Tape: "T001", Volume: 1, Files: 2, Missing: 2}, {Tape: "T002", Volume: 2, Files: 3}} {
			if got := m.moved(id).Tapes[0].From[i]; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("the job says %+v, want %+v", got, want)
			}
		}
		_, err := m.mover.Replace(t.Context(), id, Replacement{Missing: 2})
		m.must(err)
		if tp := m.tapeOf("T003"); tp.Condition != library.OK || tp.Missing != 2 {
			t.Errorf("the new tape is %+v", tp)
		}
	})
}

// With two drives, the first file of the old tape cannot be read, so nothing would go straight to the new
// tape. The rest of the old tape goes through the staging folder, and only then is a blank tape formatted.
func TestMoveWithoutTheFirstFile(t *testing.T) {
	withMoves(t, true, func(t *testing.T, m *moving) {
		m.free.Store(1e15)
		m.volume(1, one("a/1"), one("a/2"), packOf("b/one"), packOf("b/two"))
		m.volume(2, one("a/3"))
		m.must(m.tape("T001").MakeUnreadable("a/1", 0))
		m.deletes("a/1")
		id := m.start()
		m.done(id)
		m.wantMoved("T003", []string{"T001", "T002"}, "a/1")
		m.wantEmpty()
		m.wantSays(id, "The first file of T001 could not be read, so nothing goes straight to the new tape.", "3 files of T001 are on T003.", "Everything on T002 is on T003: 1 file.")
		if len(m.made) != 1 {
			t.Errorf("the job has asked for %d blank tapes", len(m.made))
		}
	})
}
