package e2e

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// adopt gives jobs to a drive next to the others.
func (d *drive) adopt() {
	d.s.t.Helper()
	send[api.Drive](d.s, http.MethodPost, "/api/v1/drives/"+d.id+"/adopt", object{"mode": "add"})
}

// setRole changes what a drive gets from now on.
func (d *drive) setRole(role drives.Role) {
	d.s.t.Helper()
	path := "/api/v1/drives/" + d.id
	send[api.Drive](d.s, http.MethodPatch, path, object{"version": get[api.Drive](d.s, path).Version, "role": role})
}

// ranOn checks in which drive a job has ended.
func (s *scenario) ranOn(what string, id int64, d *drive) {
	s.t.Helper()
	if j := s.wait(id, "done"); j.Drive != d.id {
		s.t.Errorf("%s ended on %s, want %s:\n%s", what, j.Drive, d.id, describeJob(j))
	}
}

// An LTO-8 drive next to an LTO-5 one. Neither can use the tapes of the other, so everything has
// to go to the right one, and one job needs both.
func TestTwoGenerations(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		old, first := s.drive, s.blank()
		old.insert(first)
		s.wait(s.archive(games), "done")

		next := s.connect("NEW", 8)
		next.adopt()
		s.wantDrives("with two drives", "DRIVE1 idle finish_volumes", "NEW idle all")

		// The open volume goes on in the old drive. A new one begins in the new drive, and waits
		// there for a tape while the old drive works.
		s.nas.games("docs", 1)
		docs := s.collectSmall("Docs", collection.Archive, "docs")
		s.nas.games("games", 2)
		s.scan()
		begins := s.archive(docs)
		if j := s.waitForBlank(begins, 1); j.Drive != next.id || !slices.Equal(j.Drives, []string{"NEW"}) {
			t.Errorf("a new volume:\n%s", describeJob(j))
		}
		s.ranOn("the open volume", s.archive(games), old)
		second := s.tape(fake.TapeOptions{Generation: 8})
		next.insert(second)
		s.ranOn("the new volume", begins, next)

		// This job is to begin a new volume, because the old drive only reads. While it is in the
		// queue, that drive may write again. So it begins in the new drive, finds that the open
		// volume has room, and goes there.
		next.eject()
		s.must(next.TakeOut())
		old.setRole(drives.RoleReadOnly)
		s.nas.games("docs", 2)
		s.nas.games("games", 3)
		s.scan()
		before := s.archive(docs)
		s.waitFor(before, "tape", s.numberOf(second))
		id := s.archive(games)
		old.setRole(drives.RoleFinishVolumes)
		s.pass(time.Minute)
		if j := s.job(id); j.State != job.Queued {
			t.Errorf("a job for the new drive has begun:\n%s", describeJob(j))
		}
		next.insert(second)
		s.ranOn("the job before", before, next)
		s.ranOn("more for the open volume", id, old)
		if got := s.volumes(games); got != "open" {
			t.Errorf("the volumes are %s", got)
		}

		// Something large does not fit on the open volume, which stays open in the other drive.
		s.nas.write("games/Large/disc.iso", noise("large", 9_000_000))
		s.scan()
		id = s.archive(games)
		s.waitForBlank(id, 1)
		third := s.tape(fake.TapeOptions{Generation: 8, Capacity: 2 * tapeSize})
		next.insert2(third)
		s.ranOn("what does not fit", id, next)
		if got := s.volumes(games); got != "open open" {
			t.Errorf("the volumes are %s", got)
		}

		// A restore from both tapes asks for each one in the drive that can read it.
		for _, d := range s.drives {
			d.eject()
			s.must(d.TakeOut())
		}
		const one, two = "games/Game 01 (Europe)/disc.iso", "docs/Game 01 (Europe)/disc.iso"
		to := s.nas.path("back")
		id = s.queue("restore", object{"files": []object{{"id": s.file(games, one)}, {"id": s.file(docs, two)}}, "to": to})
		for _, want := range []struct {
			d  *drive
			on *fake.Tape
		}{{old, first}, {next, second}} {
			if j := s.waitFor(id, "tape", s.numberOf(want.on)); j.Drive != want.d.id {
				t.Errorf("%s is to go into %s, want %s", j.Wait.Tape, j.Drive, want.d.id)
			}
			want.d.insert(want.on)
		}
		if j := s.wait(id, "done"); len(j.Tapes) != 2 {
			t.Errorf("the restore:\n%s", describeJob(j))
		}
		var back []string
		s.must(filepath.WalkDir(to, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			content, err := os.ReadFile(name)
			back = append(back, string(content))
			return err
		}))
		if len(back) != 2 || !slices.Contains(back, string(s.nas.read(one))) || !slices.Contains(back, string(s.nas.read(two))) {
			t.Errorf("%d files came back, or not what was archived", len(back))
		}

		// With the old drive for reading only, its volume gets nothing more.
		old.setRole(drives.RoleReadOnly)
		s.nas.games("games", 4)
		s.scan()
		id = s.archive(games)
		j := s.waitUntil(id, "a drive", func(j api.Job) bool { return j.Drive != "" })
		if j.Drive != next.id {
			t.Errorf("a drive that only reads writes:\n%s", describeJob(j))
		}
		s.waitFor(id, "tape", s.numberOf(third))
		next.insert2(third)
		s.ranOn("the next game", id, next)
		s.checkTapes()
	})
}

// insert2 puts a tape in place of the one that may be in the drive.
func (d *drive) insert2(t *fake.Tape) {
	d.s.t.Helper()
	if get[api.Drive](d.s, "/api/v1/drives/"+d.id).Loaded != nil {
		d.eject()
	}
	_ = d.TakeOut()
	d.insert(t)
}

// Two drives of the same kind. The next blank tape can go into either one, and so can the tape
// of a drive that breaks.
func TestTheNextTapeIsInTheOtherDrive(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 9)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		old, next := s.drive, s.connect("NEW", 5)
		next.adopt()
		s.wantDrives("with two drives", "DRIVE1 idle all", "NEW idle all")
		tapes := s.small(3)
		next.insert(tapes[0])
		s.pass(10 * time.Second)
		id := s.archive(games)
		// A new role is for the next job, so this one keeps its drive.
		s.wait(id, "write")
		next.setRole(drives.RoleReadOnly)
		if j := s.waitForBlank(id, 2); j.Drive != next.id {
			t.Errorf("a blank tape was in the other drive:\n%s", describeJob(j))
		}
		next.setRole(drives.RoleAll)
		old.insert(tapes[1])
		s.waitUntil(id, "the other drive", func(j api.Job) bool { return j.State == job.Running && j.Drive == old.id })
		s.pass(5 * time.Second)

		// This one breaks with its tape in it, which somebody pulls out.
		old.breaks()
		s.waitFor(id, "drive", "")
		s.pass(time.Minute)
		if j := s.job(id); j.Drive != old.id {
			t.Errorf("the job has left its drive without anybody:\n%s", describeJob(j))
		}
		s.must(old.PullOut())
		next.insert2(tapes[1])
		j := s.waitUntil(id, "the first drive again", func(j api.Job) bool { return j.Drive == next.id })
		if j.Problem != nil {
			s.answer(s.problem(id, problem.PowerCut), problem.Continue)
		}
		s.waitForBlank(id, 3)
		// The new role is for the next job, and this one ends by the old one.
		next.setRole(drives.RoleReadOnly)
		s.pass(time.Minute)
		next.insert2(tapes[2])
		s.ranOn("the job", id, next)
		s.wantArchived(games)
		s.wantItemsWhole(tapes...)
	})
}

// One drive reads the original, and another one writes the copy on a newer tape, because none of
// them can do both. The second one works for another job when the copy begins, so it goes through the
// staging folder.
func TestACopyThroughTwoDrives(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // so it is full after one job
		s.scan()
		old, first := s.drive, s.blank()
		old.insert(first)
		s.wait(s.archive(games), "done")
		next := s.connect("NEW", 8)
		next.adopt()
		old.setRole(drives.RoleReadOnly)
		s.nas.games("docs", 4)
		docs := s.collect("Docs", collection.Archive, "docs")
		s.scan()
		next.insert(s.tape(fake.TapeOptions{Generation: 8, Capacity: 2 * tapeSize}))
		other := s.archive(docs)
		s.wait(other, "write")

		id := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/copy", nil).ID
		if j := s.waitFor(id, "blank_tape", ""); j.Drive != next.id {
			t.Errorf("the copy is written by another drive:\n%s", describeJob(j))
		}
		s.wait(other, "done")
		s.cutPower()
		s.waitFor(id, "blank_tape", "")
		made := s.tape(fake.TapeOptions{Generation: 8, Capacity: 2 * tapeSize})
		// The power fails while the copy is written, and the staging folder has lost its large files
		// afterwards. So the first drive reads the original again, and the second one goes on with
		// its tape.
		next.PowerOffAtSync(2, fake.BeforeIndex)
		s.dark = func() {
			s.must(filepath.WalkDir(filepath.Join(s.process.next(), "staging"), func(name string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if info, err := d.Info(); err != nil || info.Size() < 1_000_000 {
					return err
				}
				return os.Remove(name)
			}))
		}
		next.insert2(made)
		s.awaitPowerCut()
		s.answer(s.problem(id, problem.PowerCut), problem.Continue)
		if j := s.waitFor(id, "tape", "Insert the tape T001."); j.Drive != old.id {
			t.Errorf("another drive reads the original again:\n%s", describeJob(j))
		}
		old.insert2(first)
		s.ranOn("the copy", id, next)
		if list := get[[]api.Tape](s, "/api/v1/tapes"); len(list) != 3 {
			t.Errorf("there are %d tapes, so the job has begun another one", len(list))
		}
		s.wantEmptyStaging()
		if g := made.State().Generation; g != tape.Generation(8) {
			t.Errorf("the copy is on LTO-%d", g)
		}
		s.wantIdentical(first, made, s.numberOf(made), 2)
		s.checkTapes()
	})
}
