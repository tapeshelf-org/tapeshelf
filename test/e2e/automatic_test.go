package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// unfinished returns the jobs of the queue and those at work.
func (s *scenario) unfinished() []api.Job {
	s.t.Helper()
	return get[struct{ Items []api.Job }](s, "/api/v1/jobs?state=queued,scheduled,waiting,running,pausing,paused,stopped").Items
}

// wantNotQueued checks that no job is there for a collection, and why.
func (s *scenario) wantNotQueued(slug string, reason collection.WhyNot) {
	s.t.Helper()
	if jobs := s.unfinished(); len(jobs) > 0 {
		s.t.Errorf("there is the job %q, but %s has to wait: %s", jobs[0].Title, slug, reason)
	}
	all := get[[]api.NotQueued](s, "/api/v1/jobs/not-queued")
	if len(all) != 1 || all[0].Collection != slug || all[0].Reason != reason {
		s.t.Errorf("what is not queued is %+v, want %s: %s", all, slug, reason)
	}
}

// TestAJobForWhatScansFind goes from the files on the NAS to the files on tape, without
// anybody who asks for a job after the first one.
func TestAJobForWhatScansFind(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		one := s.nas.games("games", 1).Bytes
		games := s.collectSmall("Games", collection.Archive, "games")
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{
			"version": s.collection(games).Version, "archive": object{"start_volume_at_bytes": 2*one - 1000},
		})
		s.scan()
		s.wantNotQueued(games, collection.NotEnough)
		s.nas.games("games", 2)
		s.scan()
		// Somebody has to start the first job, after a look at the plan.
		s.wantNotQueued(games, collection.NotBegun)
		tp := s.first(games)
		s.wantArchived(games)

		s.nas.games("games", 3)
		s.scan()
		s.wantNotQueued(games, collection.NotEnough)
		s.nas.games("games", 4)
		s.drive.eject() // so that the job waits for the tape
		s.scan()
		jobs := s.unfinished()
		if len(jobs) != 1 || !jobs[0].Automatic || jobs[0].Title != "Games: 2 new items → Vol. 1" || strings.Join(jobs[0].Tapes, " ") != "T001" {
			t.Fatalf("after the scan there are the jobs %+v, want one for T001", jobs)
		}
		id := jobs[0].ID

		// Neither another scan nor a restart adds a second one.
		s.scan()
		s.restart()
		s.scan()
		if jobs := s.unfinished(); len(jobs) != 1 || jobs[0].ID != id {
			t.Fatalf("then there are the jobs %+v, want only job %d", jobs, id)
		}
		s.insert(tp)
		s.wait(id, "done")
		s.wantArchived(games)
		if jobs := s.unfinished(); len(jobs) != 0 {
			t.Errorf("after it there are the jobs %+v", jobs)
		}

		s.cancelled(games, tp)
	})
}

// cancelled goes on with a job that the user does not want.
func (s *scenario) cancelled(games string, tp *fake.Tape) {
	s.t.Helper()
	s.nas.games("games", 6)
	s.drive.eject()
	s.scan()
	jobs := s.unfinished()
	if len(jobs) != 1 {
		s.t.Fatalf("there are the jobs %+v", jobs)
	}
	s.tell(jobs[0].ID, "cancel")
	s.scan()
	s.restart()
	s.scan()
	s.wantNotQueued(games, collection.NotCancelled)

	// The dry run says what "Add to queue" does then.
	plan := send[api.ArchivePlan](s, http.MethodPost, "/api/v1/collections/"+games+"/archive?dry_run=true", object{"force": true})
	s.wantNotQueued(games, collection.NotCancelled)
	j := send[api.Job](s, http.MethodPost, "/api/v1/collections/"+games+"/archive", object{"force": true})
	if plan.Title != j.Title || plan.Volume.Tape == nil || *plan.Volume.Tape != j.Tapes[0] || plan.Volume.Items != 2 || plan.Volume.New {
		s.t.Errorf("the dry run says %+v, and the job is %q for %v", plan, j.Title, j.Tapes)
	}
	s.insert(tp)
	s.wait(j.ID, "done")
	s.wantArchived(games)
}
