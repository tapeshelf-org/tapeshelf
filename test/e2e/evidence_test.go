package e2e

import (
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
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

// An old tape brings the catalog back, and a new tape gets the number of one that it does not know. That one is
// refused with the truth: its number is taken, by which tape, and that its files can be read by hand. Whoever does
// that and puts them into a folder of a collection has them in the catalog again.
func TestATapeWhoseNumberIsTaken(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slugs, tapes := s.onTapesOfTheirOwn("films", "games")
		content := map[string][]byte{}
		for _, name := range s.paths(slugs[1]) {
			content[name] = s.nas.read(name)
		}
		s.loseData()
		s.readCatalog(tapes[0])
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		radio, newer := s.onTapesOfTheirOwn("radio")
		s.want("with the new tape", s.states(), "T001 lto5 open", "T002 lto5 open")

		const why = "This tape is of this library, but the number T002 belongs to another tape here, radio Vol. 1. Its files were not added."
		job := s.readTape(tapes[1])
		if step := job.Steps[0]; !step.Warning || !strings.HasPrefix(step.Detail, why) || strings.Contains(step.Detail, "another tapeshelf") {
			t.Errorf("the job says %+v", step)
		}
		s.wantPage(routes.JobLog(job.ID), why)
		readme, err := tapes[1].ReadFile("_tapeshelf/README.txt")
		if s.must(err); !strings.Contains(string(readme), "T002") {
			t.Errorf("the README says %s", readme)
		}

		// The tape has every file under its name or in a tar file, as the README says; the test of the README
		// follows its commands.
		s.must(os.RemoveAll(s.nas.path("games")))
		for name, bytes := range content {
			if !s.sameOn(tapes[1], name, bytes) {
				t.Errorf("nobody can read %s from the tape", name)
			}
			s.nas.write("radio/from T002/"+name, bytes)
		}
		s.scan()
		s.insert(newer[0])
		s.wait(s.archive(radio[0]), "done")
		s.drive.eject()
		for name, bytes := range content {
			if !s.sameOn(newer[0], "radio/from T002/"+name, bytes) {
				t.Errorf("%s is on no tape that counts", name)
			}
		}

		// The page about the recovery says the same before the end of the setup.
		s.loseData()
		s.readCatalog(newer[0])
		s.insert(tapes[1])
		s.pass(time.Minute)
		send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil)
		s.pass(time.Minute)
		s.wantPage(routes.Recovery(), why, "not added")
		if kind := s.recovery().Found.Kind; kind != "other_library" {
			t.Errorf("the API calls the tape %s", kind)
		}
	})
}

// The catalog comes from an old tape, and somebody inserts the newer one when a job asks for a blank tape. The job
// asks for ERASE, and leads to the page that reads the tape instead. That page says to cancel the job first, which has
// chosen the number of this tape for its own. Then the tape is added, and the next job takes another number.
func TestReadATapeInsteadOfErasingIt(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		_, tapes := s.onTapesOfTheirOwn("films", "games")
		s.loseData()
		s.readCatalog(tapes[0])
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		s.nas.write("radio/one.flac", make([]byte, 2_000_000))
		radio := s.collectSmall("Radio", collection.Archive, "radio")
		s.scan()
		unchanged := s.untouched(tapes[1])
		waits := s.archive(radio)
		s.insert(tapes[1])
		s.waitFor(waits, "decision", "Type ERASE")
		page, err := s.process.request(http.MethodGet, routes.JobInsertTape(waits), nil)
		if s.must(err); !strings.Contains(string(page), `href="`+routes.Recovery()+`"`) {
			t.Errorf("the question does not lead to the page that reads the tape: %s", words(string(page)))
		}

		const add = "recovery-add"
		s.wantPage(routes.Recovery(), "The catalog does not know this tape.", "waits and keeps the drive", "Cancel that job", "Read this tape")
		// Whoever only skips the job is told why that is not enough.
		s.press("POST", routes.RecoveryReadTape(), add, nil, 200, "Cancel that job")
		s.press("POST", routes.JobSkip(waits), "jobs-insert-"+strconv.FormatInt(waits, 10), nil, 200, "")
		s.pass(time.Minute)
		s.wantPage(routes.Fragment(add), "keeps the number T002 for a new tape. Its files were not added. Cancel that job", "Read this tape")
		s.want("while the job has the number", s.states(), "T001 lto5 open")

		s.tell(waits, "cancel")
		s.press("POST", routes.RecoveryReadTape(), add, nil, 200, "")
		s.pass(time.Minute)
		s.wantPage(routes.Fragment(add), "T002 was read. New in the catalog:", "Show the tape")
		s.want("with the tape", s.states(), "T001 lto5 open", "T002 lto5 open")
		s.wantPage(routes.TapesWith(routes.TapesView{Tape: "T002"}), "games Vol. 1")
		s.drive.eject()
		unchanged()

		s.insert(s.blank())
		s.wait(s.archive(radio), "done")
		s.want("after the job", s.states(), "T001 lto5 open", "T002 lto5 open", "T003 lto5 open")
	})
}
