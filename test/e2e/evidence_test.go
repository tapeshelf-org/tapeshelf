package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// readTape reads the tape after the setup, and returns the job.
func (s *scenario) readTape(t *fake.Tape) api.Job {
	s.t.Helper()
	unchanged := s.untouched(t)
	s.insert(t)
	s.pass(time.Minute)
	job := s.wait(send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil).ID, "done")
	s.drive.eject()
	unchanged()
	return job
}

// wantRead checks whether reading a tape after the setup ends with a warning that says something, or without one.
func (s *scenario) wantRead(t *fake.Tape, warning string) {
	s.t.Helper()
	step := s.readTape(t).Steps[0]
	if step.Warning != (warning != "") || !strings.Contains(step.Detail, warning) {
		s.t.Errorf("the job says %q, with a warning: %t, want %q", step.Detail, step.Warning, warning)
	}
}

// No copy of the catalog can be read, so a library comes back from the list of files on one tape, and has a name of
// its own. Later the copies can be read after all, maybe in another drive. A tape is accepted when something says that
// it is of the same tapeshelf, and then the library knows the name in the copies too. A tape of really another
// tapeshelf is refused, before the end of the setup and after it.
func TestTheCopiesCanBeReadLater(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		_, theirs := s.onTapesOfTheirOwn("books", "comics")
		s.loseData()
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		_, ours := s.onTapesOfTheirOwn("films", "games", "music")
		for _, tp := range ours {
			s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
		}

		s.loseData()
		s.readCatalog(ours[1])
		s.wantRecovery(true, "T002 older")
		s.readCatalog(theirs[1]) // its catalog has another T002
		s.wantRecovery(true, "T002 older")
		s.want("before the end of the setup", s.states(), "T002 lto5 open")
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})

		for _, tp := range ours {
			s.must(tp.ClearFaults())
		}
		const other = "This tape belongs to another tapeshelf"
		s.wantRead(theirs[1], other)
		s.wantRead(ours[0], "Nothing says whether this tape belongs to this library")
		s.want("without evidence", s.states(), "T002 lto5 open")
		s.wantRead(ours[1], "") // the library knows this very tape
		s.wantRead(ours[0], "") // and now the name in its copy
		s.wantRead(theirs[0], other)
		s.want("with the first tape", s.states(), "T001 lto5 open", "T002 lto5 open")
		s.restart()
		s.wantRead(ours[2], "")
		s.want("with every tape", s.states(), "T001 lto5 open", "T002 lto5 open", "T003 lto5 open")

		// The next copies have the name of this library, and it is lost once more. Old and new tapes belong together.
		_, more := s.onTapesOfTheirOwn("radio")
		s.loseData()
		for _, tp := range slices.Concat(more, ours[:2], theirs[:1], ours[2:]) {
			s.readCatalog(tp)
		}
		s.wantRecovery(true, "T001 older, T002 older, T003 older, T004 source")
	})
}
