package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// The old drive is to make a copy, because the new one only would fill a small part of a tape. Then
// it may only read, and for a while no drive may make the copy.
func TestARoleMovesACopy(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 5)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		write := s.archive(games)
		originals := s.small(2)
		for i, tp := range originals {
			s.waitForBlank(write, i+1)
			s.insert(tp)
		}
		s.wait(write, "done")
		old, original := s.drive, originals[0]
		old.eject()
		s.must(old.TakeOut())
		next := s.connect("NEW", 7)
		s.pass(5 * time.Second)
		next.adopt()
		old.setRole(drives.RoleFinishVolumes)
		id := s.queue("copy", object{"tape": "T001", "copy": 2})
		s.waitUntil(id, "its tapes", func(j api.Job) bool { return j.State == job.Waiting })

		next.setRole(drives.RoleReadOnly)
		old.setRole(drives.RoleReadOnly)
		j := s.waitUntil(id, "a drive that may write", func(j api.Job) bool { return j.State == job.Queued })
		if len(j.Drives) != 0 || !strings.Contains(j.Blocked, "No drive may write") {
			t.Errorf("%v can run it, and it says %q", j.Drives, j.Blocked)
		}
		why := j.Blocked
		s.wantPage("/jobs", why)

		next.setRole(drives.RoleAll)
		if j := s.job(id); j.Blocked != "" || !slices.Contains(j.Drives, "NEW") {
			t.Errorf("%v can run it, and it says %q", j.Drives, j.Blocked)
		}
		made := s.tape(fake.TapeOptions{Generation: 7})
		old.insert(original)
		next.insert(made)
		s.ranOn("the copy", id, next)
		s.wantIdentical(original, made, "T101", 2)
	})
}
