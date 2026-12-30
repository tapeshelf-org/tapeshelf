package e2e

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	wizard "github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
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
	"scans":          "the catalog was compared with the NAS",
	"folders":        "as scans: the last one that has seen the folder",
	"folder_stats":   "as scans",
}

// The data folder is lost. Three tapes bring the catalog back, the oldest one first, with a
// power cut meanwhile. One of the folders is not mounted at that moment, and that collection
// begins a job for the smallest new file. Nothing begins all the same, and nothing counts as
// deleted. Then everything goes on as if nothing had happened.
func TestRecoverTheCatalog(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slugs, tapes := s.onTapesOfTheirOwn("films", "games")
		for _, slug := range slugs {
			s.change(slug, object{"start_volume_at_bytes": 0})
		}
		slug, tp := s.onTapesOfTheirOwn("music")
		slugs, tapes = append(slugs, slug...), append(tapes, tp...)
		want := s.dump()
		s.must(os.Rename(s.nas.path("games"), s.nas.path("not mounted")))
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
		// T003 was written once more after its copy of the catalog was made, so a second may have
		// begun between the two. docs/product.md says so.
		last := regexp.MustCompile(`(written_at|full_at)=\d+`)
		for _, tapes := range [][]string{want["tapes"], got["tapes"]} {
			tapes[2] = last.ReplaceAllString(tapes[2], "$1=about then")
		}
		for table := range want {
			if _, ok := notOnTape[table]; !ok && !slices.Equal(want[table], got[table]) {
				t.Errorf("the table %s has\n%s\nwant\n%s", table, strings.Join(got[table], "\n"), strings.Join(want[table], "\n"))
			}
		}
		for _, slug := range slugs {
			s.wantArchived(slug)
		}
		state := s.recovery()
		if !state.Ready || state.Match != app.MatchDone || state.Waiting.Files != 0 || state.Matched.Files == 0 || !slices.Equal(state.NotFound, []string{s.nas.path("games")}) {
			t.Errorf("the comparison says %+v", state)
		}
		if found := get[api.ScanStatus](s, "/api/v1/scan"); found.Read.Files != 0 || found.Changes != (api.ScanChanges{}) {
			t.Errorf("the comparison has read files, or changed something: %+v", found)
		}

		blank := s.blank()
		s.insert(blank)
		nothing := func(when string) {
			t.Helper()
			s.pass(time.Hour)
			if jobs := s.unfinished(); len(jobs) > 0 {
				t.Errorf("%s, the job %q begins", when, jobs[0].Title)
			}
			for _, slug := range slugs {
				s.wantArchived(slug)
			}
		}
		nothing("before Finish")
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		nothing("after Finish")
		s.scan()
		nothing("after another scan")
		s.must(os.Rename(s.nas.path("not mounted"), s.nas.path("games")))
		s.scan()
		nothing("with all folders")
		s.drive.eject()
		s.wantStep("")
		s.wantRecovery(false, "")
		// The job that has made the copy of the catalog on T003 was in its last step then.
		if j := s.job(3); j.State != job.Done || j.FinishedAt == nil || time.Since(*j.FinishedAt) < 3*time.Hour {
			t.Errorf("the job that wrote T003 is %+v", j)
		}
		s.wantPage("/jobs", "on T003. This is what the copy of the catalog on T003 says, which the job made at its end.", "✓ verified")
		s.wantPage("/jobs/3/log", "The data folder was lost, and the catalog comes from T003.", "add a check of T003 to the queue")
		s.wantPage("/tapes?tape=T003", "none of the whole tape yet; each file was read back after it was written")
		s.restart()
		if found := s.scan().Changes; found != (api.ScanChanges{}) {
			t.Errorf("a scan has found other files than the tapes have: %+v", found)
		}
		// The open volumes go on, and new tapes get new numbers.
		s.nas.games("films/more", 1)
		s.scan()
		s.insert(tapes[0])
		jobs := s.unfinished()
		if len(jobs) != 1 || !jobs[0].Automatic {
			t.Fatalf("for a new game there are the jobs %+v", jobs)
		}
		s.wait(jobs[0].ID, "done")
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
			s.refused("confirm_required", recoveryURL+"/start-fresh", object{"confirm": word})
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

// Two volumes have moved to a new tape, and then the catalog is lost. No tape has a copy of it that can be
// read, and the list of the files on an old tape is damaged too. The recovery ends all the same, says which
// tape that is, and lets it count, because nobody knows what else is on it. When its list can be read after
// all, the new tape has taken its place.
func TestRecoverWithADamagedListOfAnOldTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // full after one job
		var tapes []*fake.Tape
		for i := range 2 {
			s.nas.games("games", i+1)
			s.scan()
			tp := s.blank()
			s.drive.insert2(tp)
			s.wait(s.archive(games), "done")
			tapes = append(tapes, tp)
		}
		s.must(s.drive.PullOut())
		next := s.connect("NEW", 6)
		next.adopt()
		s.drive.breaks()
		s.pass(10 * time.Second)
		s.plugging.Lock()
		s.drive, s.drives = next, []*drive{next}
		s.plugging.Unlock()
		made := s.tape(fake.TapeOptions{Generation: 6, Capacity: 3 * tapeSize})
		s.feed(send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil).ID, tapes, made)
		tapes = append(tapes, made)
		for _, tp := range tapes {
			s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
		}
		s.must(tapes[0].Corrupt("_tapeshelf/manifest.csv.zst", 100))

		s.loseData()
		for _, tp := range tapes {
			s.readCatalog(tp)
		}
		s.wantRecovery(true, "T002 older, T003 older, T001 damaged")
		if state := s.recovery(); !state.Ready {
			t.Errorf("the recovery is %+v", state)
		}
		s.wantPage("/recovery", "The list of the files on T001 is damaged, so the catalog may lack files that are on it.", "Damaged · may have more files")
		s.want("the tapes", s.states(), "T001 lto5 full", "T002 lto5 replaced", "T003 lto6 open")
		s.restart()
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		if all := s.waiting(games); len(all) > 0 {
			t.Errorf("these files wait for a tape, although T003 has them: %+v", all)
		}
		s.wantRecovery(false, "T001 damaged")

		s.must(errors.Join(tapes[0].ClearFaults(), tapes[0].Corrupt("_tapeshelf/catalog.db.zst", 100)))
		s.insert(tapes[0])
		s.pass(time.Minute)
		s.wait(send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil).ID, "done") // and then T001 gets its note
		s.wantRecovery(false, "")
		s.want("with the list", s.states(), "T001 lto5 replaced", "T002 lto5 replaced", "T003 lto6 open")
	})
}
