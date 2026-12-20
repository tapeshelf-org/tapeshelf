package e2e

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	wizard "github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const (
	setupURL    = "/api/v1/setup"
	completeURL = "/api/v1/setup/complete"
)

// wantStep checks where the setup goes on, or with "" that it has ended, and what Overview does
// meanwhile.
func (s *scenario) wantStep(want wizard.Step) {
	s.t.Helper()
	got := get[api.SetupState](s, setupURL)
	if got.Done != (want == "") || want != "" && (got.Step == nil || *got.Step != want) {
		s.t.Errorf("the setup is at %+v, want %q", got, want)
	}
	// The client follows a redirect, as a browser does.
	answer, err := s.process.client.Get(address + "/")
	s.must(err)
	s.must(answer.Body.Close())
	if page := answer.Request.URL.Path; (page == "/") != (want == "") {
		s.t.Errorf("at the step %q, Overview leads to %s", want, page)
	}
}

// plan makes two collections and puts the second one first.
func (s *scenario) plan() (films, games string) {
	s.t.Helper()
	s.wantStep(wizard.StepDrive)
	s.nas.games("films", 2)
	s.nas.games("games", 1)
	s.scan()
	films = s.collect("Films", collection.Archive, "films")
	games = s.collect("Games", collection.Archive, "games")
	for _, slug := range []string{films, games} { // both are enough for a tape
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{
			"version": s.collection(slug).Version, "archive": object{"start_volume_at_bytes": 1_000_000},
		})
	}
	s.wantStep(wizard.StepPlan)
	p := get[api.Plan](s, "/api/v1/plan")
	if len(p.Order) != 2 || p.Order[0].Collection != films {
		s.t.Fatalf("the plan is %+v", p)
	}
	send[api.Plan](s, http.MethodPut, "/api/v1/plan", object{"version": p.Version, "order": []string{games, films}, "later": []string{}})
	s.wantStep(wizard.StepFirstTape)
	return films, games
}

// TestSetupUntilTheFirstTape goes from a new data folder to the first tape. What has begun goes
// on after a restart, and the rest of the plan follows by itself. That works with a drive of
// every generation that tapeshelf supports.
func TestSetupUntilTheFirstTape(t *testing.T) {
	t.Parallel()
	for _, g := range tape.Generations {
		t.Run(g.Printed(), func(t *testing.T) { play(t, setup{fresh: true, generation: g}, setupUntilTheFirstTape) })
	}
}

func setupUntilTheFirstTape(t *testing.T, s *scenario) {
	films, games := s.plan()
	// However much waits and whatever is in the drive, nothing begins before the user says so.
	tp := s.blank()
	s.insert(tp)
	s.restart()
	s.scan()
	s.pass(time.Minute) // until the drive knows what the tape is
	s.wantStep(wizard.StepFirstTape)
	if jobs := s.unfinished(); len(jobs) != 0 {
		t.Fatalf("during the setup there are the jobs %+v", jobs)
	}
	s.refused("setup_incomplete", "/api/v1/collections/"+games+"/archive", object{"force": true})

	j := *send[struct{ Job *api.Job }](s, http.MethodPost, completeURL, object{"start_first_tape": true, "collection": games}).Job
	if j.Collection != games || !slices.Equal(j.Tapes, []string{"T001"}) {
		t.Errorf("the first job is %+v", j)
	}
	s.wantStep("")
	s.wait(j.ID, "write")
	s.restart()
	s.wantStep("")
	s.wait(j.ID, "done")
	s.wantArchived(games)

	// From now on, nobody has to ask.
	next := s.unfinished()
	if len(next) != 1 || next[0].Collection != films || !next[0].Automatic {
		t.Fatalf("after the first tape there are the jobs %+v, want one for %s", next, films)
	}
	s.waitFor(next[0].ID, "blank_tape", "Insert a blank "+s.generation.Printed()+" tape. It becomes T002.")
	s.insert(s.blank())
	s.wait(next[0].ID, "done")
	s.wantArchived(films)
}

// TestSkipTheFirstTape ends the setup without a tape. A blank tape that somebody inserts later
// stays blank until the user starts the first one.
func TestSkipTheFirstTape(t *testing.T) {
	play(t, setup{fresh: true}, func(t *testing.T, s *scenario) {
		_, games := s.plan()
		s.refused("conflict", completeURL, object{"start_first_tape": true})
		s.wantStep(wizard.StepFirstTape)

		if j := send[struct{ Job *api.Job }](s, http.MethodPost, completeURL, object{"start_first_tape": false}).Job; j != nil {
			t.Errorf("without a tape there is the job %+v", j)
		}
		send[api.SetupState](s, http.MethodPost, setupURL+"/checklist/hide", nil)
		s.restart()
		s.wantStep("")
		if state := get[api.SetupState](s, setupURL); state.Checklist == nil || !state.Checklist.Hidden {
			t.Errorf("after a restart, the checklist is %+v", state.Checklist)
		}
		tp := s.blank()
		unchanged := s.untouched(tp)
		s.insert(tp)
		s.scan()
		s.pass(time.Minute)
		if jobs := s.unfinished(); len(jobs) != 0 {
			t.Errorf("there are the jobs %+v", jobs)
		}
		unchanged()

		s.wait(send[struct{ Job *api.Job }](s, http.MethodPost, completeURL, object{"start_first_tape": true}).Job.ID, "done")
		s.wantArchived(games)
	})
}
