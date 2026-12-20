package e2e

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	wizard "github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

const recoveryURL = "/api/v1/recovery"

// loseData puts an empty data folder in the place of the one that there was, as after the loss
// of a disk. The NAS, the tapes and the drive are still there.
func (s *scenario) loseData() {
	s.t.Helper()
	s.drive.eject()
	s.must(s.process.stop())
	dir := s.process.next()
	s.process = newProcess(s, dir)
	storetest.OtherOwner(s.t, filepath.Join(dir, "data"))
	s.process.start()
	s.pass(3 * time.Second)
}

// readCatalog reads a tape and ejects it, and checks that nothing was written to it.
func (s *scenario) readCatalog(t *fake.Tape) {
	s.t.Helper()
	unchanged := s.untouched(t)
	s.insert(t)
	s.pass(time.Minute) // until the drive knows what the tape is
	send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil)
	// Everything may start again meanwhile, so the number of the job does not say anything.
	s.pass(time.Minute)
	if state := s.recovery(); state.Job != nil {
		s.t.Fatalf("the tape is still read:\n%s", describeJob(*state.Job))
	}
	s.drive.eject()
	unchanged()
}

func (s *scenario) recovery() api.RecoveryState {
	s.t.Helper()
	return get[api.RecoveryState](s, recoveryURL)
}

// wantRecovery checks what the recovery says about the tapes.
func (s *scenario) wantRecovery(needed bool, want string) {
	s.t.Helper()
	got := s.recovery()
	var all []string
	for _, t := range slices.Concat(got.Seen, got.Missing) {
		all = append(all, fmt.Sprint(t.Tape, " ", t.State))
	}
	if strings.Join(all, ", ") != want || got.Needed != needed || got.Problem != "" {
		s.t.Errorf("the recovery says %t, %q, %q, want %t, %q", got.Needed, strings.Join(all, ", "), got.Problem, needed, want)
	}
}

func (s *scenario) dump() map[string][]string {
	s.t.Helper()
	return storetest.Dump(s.t, filepath.Join(s.process.dir, "data"))
}

// onTapesOfTheirOwn makes a collection of each name, with one game on a tape of its own.
func (s *scenario) onTapesOfTheirOwn(names ...string) (slugs []string, tapes []*fake.Tape) {
	s.t.Helper()
	for _, name := range names {
		s.nas.games(name, 1)
		slug, tp := s.collectSmall(name, collection.Archive, name), s.blank()
		s.scan()
		s.insert(tp)
		s.wait(s.archive(slug), "done")
		s.drive.eject()
		slugs, tapes = append(slugs, slug), append(tapes, tp)
	}
	return slugs, tapes
}

// notOnTape are the tables that differ after a recovery, and why.
var notOnTape = map[string]string{
	"jobs":           "the copy on a tape is from a moment when the job that has written it was not done yet",
	"job_steps":      "as jobs",
	"job_log":        "as jobs",
	"catalog_backup": "as jobs: the job makes the backup on the NAS after that",
	"drive_reads":    "as jobs",
	"drives":         "the drive has loaded the tapes once more",
	"notices":        "nobody has to be told what was before",
	"notices_since":  "as notices: that begins again at the end of the setup",
	"setup_state":    "the user looks at everything before the setup ends once more",
	"recovery_state": "it says that the catalog was recovered",
}

// The data folder is lost. Three tapes bring the catalog back, the oldest one first, with a
// power cut meanwhile. Then everything goes on as if nothing had happened.
func TestRecoverTheCatalog(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slugs, tapes := s.onTapesOfTheirOwn("films", "games", "music")
		want := s.dump()
		s.loseData()
		s.wantStep(wizard.StepDrive)

		s.readCatalog(tapes[0])
		s.wantStep(wizard.StepRecovery)
		s.wantRecovery(true, "T001 source")
		unchanged := s.untouched(tapes[1])
		s.insert(tapes[1])
		s.pass(time.Minute)
		s.wait(send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil).ID, "read")
		s.cutPower()
		s.pass(time.Minute)
		s.wantRecovery(true, "T001 older, T002 source")
		s.drive.eject()
		unchanged()
		s.readCatalog(tapes[2])
		s.wantRecovery(true, "T001 older, T002 older, T003 source")

		got := s.dump()
		for table := range want {
			if _, ok := notOnTape[table]; !ok && !slices.Equal(want[table], got[table]) {
				t.Errorf("the table %s has\n%s\nwant\n%s", table, strings.Join(got[table], "\n"), strings.Join(want[table], "\n"))
			}
		}
		for _, slug := range slugs {
			s.wantArchived(slug)
		}

		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.wantStep("")
		s.wantRecovery(false, "")
		s.restart()
		if found := s.scan().Changes; found != (api.ScanChanges{}) {
			t.Errorf("a scan has found other files than the tapes have: %+v", found)
		}
		// The open volumes go on, and new tapes get new numbers.
		s.nas.games("films/more", 1)
		s.scan()
		s.insert(tapes[0])
		s.wait(s.archive(slugs[0]), "done")
		s.wantArchived(slugs[0])
		s.drive.eject()
		s.onTapesOfTheirOwn("books")
		if tape := get[api.Tape](s, "/api/v1/tapes/T004"); tape.ID != "T004" {
			t.Errorf("the next tape is %+v", tape)
		}
	})
}

// The newest copy knows that something can have been written to T001 later. Somebody goes on
// without that tape, and finds it after the setup.
func TestRecoverWithoutATape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slugs, tapes := s.onTapesOfTheirOwn("films", "games")
		s.nas.games("films/more", 1)
		s.scan()
		s.insert(tapes[0])
		s.wait(s.archive(slugs[0]), "done")
		written := len(s.files(slugs[0]))

		s.loseData()
		s.refused("conflict", recoveryURL+"/skip-tape", object{"tape": "T001"})
		s.readCatalog(tapes[1])
		s.wantRecovery(true, "T002 source, T001 wanted")
		s.wantStep(wizard.StepRecovery)
		s.refused("conflict", completeURL, object{"start_first_tape": false})
		send[api.RecoveryState](s, http.MethodPost, recoveryURL+"/skip-tape", object{"tape": "T001"})
		s.pass(time.Minute)
		s.wantRecovery(true, "T002 source, T001 skipped")
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		if n := len(s.waiting(slugs[0])); n == 0 || n == written {
			t.Errorf("without T001, %d of %d files wait for a tape", n, written)
		}

		s.readCatalog(tapes[0])
		s.wantRecovery(false, "")
		s.scan()
		for _, slug := range slugs {
			s.wantArchived(slug)
		}
	})
}

// A new user with a used tape in the drive is not trapped in the recovery.
func TestStartFreshWithAUsedTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		_, tapes := s.onTapesOfTheirOwn("films")
		unchanged := s.untouched(tapes[0])
		s.loseData()
		s.insert(tapes[0])
		s.pass(time.Minute)
		s.wantStep(wizard.StepRecovery)
		for _, word := range []string{"", "fresh", "ERASE"} {
			s.refused("bad_request", recoveryURL+"/start-fresh", object{"confirm": word})
		}
		s.wantStep(wizard.StepRecovery)
		send[api.RecoveryState](s, http.MethodPost, recoveryURL+"/start-fresh", object{"confirm": "FRESH"})
		s.wantStep(wizard.StepDrive)
		s.restart()
		s.pass(time.Minute)
		s.wantStep(wizard.StepDrive)
		s.wantRecovery(false, "")
		unchanged()
	})
}
