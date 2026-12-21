package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// wantBlankIn checks that a job waits for a blank tape of the generation of a drive, and that
// everything that names the tape names this drive too.
func (s *scenario) wantBlankIn(d *drive, id int64) {
	s.t.Helper()
	g := d.Info().Generation
	j := s.waitUntil(id, "a blank tape in "+d.id, func(j api.Job) bool {
		return j.State == job.Waiting && j.Drive == d.id && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape
	})
	if j.Wait.Generation != g.String() || !slices.Equal(j.Drives, []string{d.id}) || !strings.Contains(steps(j), "a blank "+g.Printed()+" tape") {
		s.t.Errorf("it asks for an %s tape for the drives %v:\n%s", j.Wait.Generation, j.Drives, describeJob(j))
	}
	s.pass(5 * time.Second) // until then, the page shows the last message too
	ask := fmt.Sprintf("/jobs/%d/insert-tape", id)
	s.wantPage(ask, "Insert a blank "+g.Printed()+" tape")
	if len(s.drives) > 1 && j.Kind != "snapshot_copy" { // that one waits without a drive
		s.wantPage(ask, "Use this drive: ", "serial number "+d.id)
	}
	s.wantPage("/jobs", "Insert a blank "+g.Printed()+" tape")
	s.wantPage("/", "Waiting for a tape")
	for _, path := range []string{ask, "/jobs", "/"} {
		if text := s.page(path); g != 5 && strings.Contains(text, "blank LTO-5") {
			s.t.Errorf("%s still says what the old drive needs: %s", path, text)
		}
	}
}

// wantInsert checks the one message about a blank tape for a drive since the last time.
func (s *scenario) wantInsert(when string, d *drive) {
	s.t.Helper()
	s.pass(5 * time.Second)
	m := s.wantTold(when, "Insert a blank "+d.Info().Generation.Printed()+" tape")[0]
	if len(s.drives) > 1 && !strings.Contains(m.Text, d.id) {
		s.t.Errorf("%s: the message does not name %s: %s", when, d.id, m.Text)
	}
}

func withMessages() setup {
	return setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
}

// A job waits for a blank tape in the old drive, and then somebody applies the plan for a newer one.
func TestThePlanMovesAWaitingJob(t *testing.T) {
	play(t, withMessages(), func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		id := s.archive(games)
		s.wantBlankIn(s.drive, id)
		s.wantInsert("before the plan", s.drive)
		next := s.connect("NEW", 8)
		s.pass(5 * time.Second)
		s.told.Take() // about the new drive

		s.applyMove(nil)
		s.wantBlankIn(next, id)
		s.wantDrives("afterwards", "DRIVE1 idle finish_volumes", "NEW idle all")
		s.wantInsert("after the plan", next)
		s.restart()
		s.wantBlankIn(next, id)
		s.pass(time.Minute)
		s.wantTold("nothing is told twice")
		next.insert(s.tape(fake.TapeOptions{Generation: 8}))
		s.ranOn("the job", id, next)
	})
}

// The same without a plan: a drive comes next to the old one, and then the roles change. A job with
// the snapshot for the second chain, which waits without a drive, follows too.
func TestNewRolesMoveAWaitingJob(t *testing.T) {
	play(t, withMessages(), func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		old := s.drive
		old.insert(s.blank())
		docs := s.keepTwo("Docs", "docs")
		s.wait(s.snapshot(docs), "done")
		chain := s.second(docs).ID
		s.waitForBlank(chain, 1)
		old.eject()
		s.must(old.TakeOut())
		id := s.archive(games)
		s.wantBlankIn(old, id)
		next := s.connect("NEW", 8)
		s.pass(5 * time.Second)
		s.told.Take()

		next.adopt()
		s.wantBlankIn(next, id)
		s.wantBlankIn(next, chain)
		s.pass(5 * time.Second)
		s.wantTold("with two drives", "Insert a blank LTO-8 tape") // the one for the chain waits until the morning

		next.setRole(drives.RoleFinishVolumes)
		old.setRole(drives.RoleAll)
		s.wantBlankIn(old, id)
		s.wantBlankIn(old, chain)
		s.tell(chain, "cancel") // it would take the tape
		old.insert(s.blank())
		s.wait(id, "write")

		// Now it has begun, and ends where it is.
		next.setRole(drives.RoleAll)
		old.setRole(drives.RoleReadOnly)
		s.ranOn("the job that had begun", id, old)

		// A new volume would be needed only as long as nobody adds to the open one, whose tape is
		// still in the old drive.
		s.nas.games("games", 2)
		s.scan()
		id = s.archive(games)
		s.wantBlankIn(next, id)
		old.setRole(drives.RoleFinishVolumes)
		s.ranOn("more for the open volume", id, old)
	})
}

// The copy of a snapshot waits for the open tape of its chain, with the tape of the first chain in
// the drive, and then both chains are to begin again.
func TestThePlanMovesAWaitingSnapshotCopy(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		s.scan()
		first := s.blank()
		s.insert(first)
		docs := s.keepTwo("Docs", "docs")
		s.wait(s.snapshot(docs), "done")
		id := s.second(docs).ID
		s.waitForBlank(id, 1)
		s.swap(s.blank())
		s.wait(id, "done")
		s.swap(first)
		s.nas.write("docs/plan.txt", noise("another plan", 30_000))
		s.scan()
		s.wait(s.snapshot(docs), "done")
		id = s.second(docs).ID
		s.waitFor(id, "tape", "T101")
		next := s.connect("NEW", 8)
		s.applyMove(nil)
		s.wantBlankIn(next, id)
	})
}

// A job waits for a blank tape in a drive that only begins new volumes. Then the drive may add to
// open volumes too. It may still run the job, so the job keeps it, and asks for the tape of the open
// volume in place of a blank one.
func TestNewRolesOpenAVolumeForAWaitingJob(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		first := s.blank()
		s.insert(first)
		s.wait(s.archive(games), "done")
		s.drive.eject()
		s.must(s.drive.TakeOut())

		s.drive.setRole(drives.RoleNewVolumes)
		s.nas.games("games", 2)
		s.scan()
		id := s.archive(games)
		s.waitUntil(id, "a blank tape", func(j api.Job) bool {
			return j.State == job.Waiting && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape
		})
		s.drive.setRole(drives.RoleAll)
		if j := s.waitFor(id, "tape", s.numberOf(first)); j.Drive != s.drive.id {
			t.Errorf("the job asks in another drive:\n%s", describeJob(j))
		}
		s.insert(first)
		if j := s.wait(id, "done"); !slices.Equal(j.Tapes, []string{s.numberOf(first)}) {
			t.Errorf("the job has written to %v", j.Tapes)
		}
		if got := s.volumes(games); got != "open" {
			t.Errorf("the volumes are %s", got)
		}
		s.wantArchived(games)
	})
}
