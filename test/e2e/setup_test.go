package e2e

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	wizard "github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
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

// TestTheFirstTapeIsAUsedOne begins with a tape of another tapeshelf in the drive. The job for tape 1
// asks about it, and an answer about a tape that was taken out erases nothing.
func TestTheFirstTapeIsAUsedOne(t *testing.T) {
	play(t, setup{fresh: true}, func(t *testing.T, s *scenario) {
		_, games := s.plan()
		s.scan()
		// These lead to no job, because the job would eject them.
		for _, options := range []fake.TapeOptions{
			{Content: tape.ContentVolume, WriteProtected: true}, {WriteProtected: true}, {Generation: 7, Content: tape.ContentVolume},
		} {
			refused := s.tape(options)
			unchanged := s.untouched(refused)
			s.insert(refused)
			s.pass(time.Minute)
			if _, err := s.process.request(http.MethodPost, completeURL, object{"start_first_tape": true}); err == nil || !strings.Contains(err.Error(), "No blank tape is ready.") {
				t.Errorf("with the tape %+v, the start is answered with %v", options, err)
			}
			s.wantStep(wizard.StepFirstTape)
			unchanged()
			s.drive.eject()
		}

		theirs := s.someoneElses()
		s.describeElsewhere(theirs)
		unchanged := s.untouched(theirs)
		s.insert(theirs)
		s.pass(time.Minute)
		s.wantPage("/setup/first-tape", "Decide about this tape", "Nothing is erased unless you type ERASE.")
		s.press("POST", "/setup/complete", "setup-first-tape", url.Values{"ask": {games}}, 200, "T001")
		s.wantStep("")
		jobs := s.unfinished()
		if len(jobs) != 1 || jobs[0].Collection != games {
			t.Fatalf("the jobs are %+v", jobs)
		}
		id := jobs[0].ID
		old := *s.waitFor(id, "decision", "tapeshelf has written it").Problem
		s.wantPage("/setup/first-tape", "If it is yours, do not erase it", "Read this tape", "type ERASE")

		s.drive.eject()
		s.insert(s.tape(fake.TapeOptions{ID: "SECOND", Content: tape.ContentVolume}))
		s.refusedAny(resolve(old), erase)
		next := s.waitUntil(id, "a question about the second tape", func(j api.Job) bool { return j.State == "waiting" && j.Problem != nil && *j.Problem != old })
		s.refused("conflict", resolve(old), erase)
		unchanged()
		send[api.Problem](s, http.MethodPost, resolve(*next.Problem), erase)
		s.wait(id, "done")
		s.wantArchived(games)
		unchanged()
	})
}

// describeElsewhere writes what a tape of tapeshelf has, with the drive of another computer.
func (s *scenario) describeElsewhere(tp *fake.Tape) {
	s.t.Helper()
	ctx := s.t.Context()
	other, err := s.shelf.AddDrive(fake.DriveOptions{Serial: "ELSEWHERE", Generation: 5, Speed: fake.Instant})
	s.must(err)
	s.must(errors.Join(other.Insert(tp), other.Load(ctx)))
	v, err := other.Mount(ctx, tape.ReadWrite)
	s.must(err)
	w, err := v.Create(ctx, "_tapeshelf/tape.json", time.Time{})
	s.must(err)
	_, err = w.Write([]byte("{}"))
	s.must(errors.Join(err, w.Close(), v.Unmount(), other.Eject(), other.TakeOut()))
}

// refusedAny is refused for an answer whose code depends on what the drive has done meanwhile.
func (s *scenario) refusedAny(path string, body any) {
	s.t.Helper()
	if _, err := s.process.request(http.MethodPost, path, body); err == nil {
		s.t.Errorf("POST %s %v is not refused", path, body)
	}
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
