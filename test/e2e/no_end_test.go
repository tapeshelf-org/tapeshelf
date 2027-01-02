package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage/storagetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// These scenarios are about a power cut that takes the end of the data from a tape: what the jobs, the pages, a
// restore and the recovery do with that tape until nobody needs it. Nothing is written to it after the cut. The
// tests of the packages have every moment of a cut; here is what comes after it.

// losesEndAfter cuts the power of the house after n more bytes, and the tape in the first drive loses its end.
func (s *scenario) losesEndAfter(n int64) {
	s.drive.LoseEnd()
	s.drive.PowerOffAfter(n)
}

// wantNoEnd checks what the catalog has of a tape without an end of data, and that no check counts for it.
func (s *scenario) wantNoEnd(when, number, state string) {
	s.t.Helper()
	if one := get[api.Tape](s, "/api/v1/tapes/"+number); string(one.State) != state || !one.NoEnd || one.LastCheckAt != nil {
		s.t.Errorf("%s, %s is %+v, want it %s and without its end", when, number, one, state)
	}
}

// wantOnlyOn checks the card about a tape without an end of data, which is the only open problem. files are only on
// that tape.
func (s *scenario) wantOnlyOn(when, number string, files int64) {
	s.t.Helper()
	open := s.problems()
	if len(open) != 1 || open[0].Kind != app.ProblemTapeNoEnd || open[0].Tape != number || len(open[0].Actions) > 0 || open[0].NoEnd == nil || open[0].NoEnd.OnlyFiles != files {
		s.t.Errorf("%s, the open problems are %+v, want %d files that are only on %s", when, open, files, number)
		return
	}
	s.wantPage("/problems", number+" has no end of data", "nowhere else")
}

// contents returns the files of a collection in a folder, as the NAS has them.
func (s *scenario) contents(slug, folder string) map[string][]byte {
	s.t.Helper()
	all := map[string][]byte{}
	for _, name := range s.paths(slug) {
		if strings.HasPrefix(name, folder+"/") {
			all[name] = s.nas.read(name)
		}
	}
	return all
}

// A game is only on an open tape, and the owner has agreed to add to it. The power goes meanwhile, and the tape
// loses its end. The game comes back from there all the same, and is on another tape at the end.
func TestTheOnlyCopyLosesItsEnd(t *testing.T) {
	told := setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
	play(t, told, func(t *testing.T, s *scenario) {
		const gone = "games/Game 02 (Europe)"
		s.household(3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		content := s.contents(games, gone)
		s.must(os.RemoveAll(s.nas.path(gone)))
		s.nas.write("games/New game/disc.iso", noise("new", 1_100_000))
		s.scan()
		before := s.nasNow()

		id := s.archive(games)
		s.losesEndAfter(600_000)
		s.addsToOnlyCopy(id, "T001")
		s.awaitPowerCut()
		unchanged := s.untouched(tp)
		s.waitFor(id, "blank_tape", "T001 has no end of data after a power cut")
		s.pass(10 * time.Second)
		s.wantNoEnd("after the cut", "T001", "damaged")
		only := int64(len(content)) - 1 // the other games have an empty file too
		s.wantOnlyOn("after the cut", "T001", only)
		about := func() (n int) {
			for _, m := range s.told.Take() {
				if m.Title == "T001 has no end of data" {
					n++
				}
			}
			return n
		}
		if n := about(); n != 1 {
			t.Errorf("%d messages are about T001, want 1", n)
		}
		next := s.blank()
		s.insert(next)
		s.wait(id, "done")
		s.wantLog(id, "“"+gone+"/disc.iso” is only on T001 now.")
		s.wantArchived(games)
		storagetest.Same(t, s.nas.root, before)
		s.restart()

		// Without the confirmation, nothing reads the tape.
		s.refused("conflict", "/api/v1/jobs", object{"kind": "restore", "items": []int64{s.item(games, gone)}, "to": s.nas.root})
		s.fromDamaged("T001", gone, "", []*fake.Tape{tp}, content)
		if added := storagetest.OnlyNew(t, s.nas.root, before, gone); len(added) < len(content) {
			t.Errorf("the restore has added %q", added)
		}
		check := s.check()
		s.wait(check, "done")
		s.wantLog(check, fmt.Sprintf("%d files could be read, and nothing is wrong with what was read.", 3*21), "no check makes it count again")
		s.wantNoEnd("after a check", "T001", "damaged")

		// The card is over as soon as a scan has seen the game on the NAS, and the files wait for a tape.
		s.wantOnlyOn("before a scan", "T001", only)
		s.scan()
		s.pass(time.Minute)
		if open := s.problems(); len(open) > 0 {
			t.Errorf("with the game on the NAS, the open problems are %+v", open)
		}
		s.wantWaiting(games, only)
		id = s.archive(games)
		s.waitFor(id, "tape", "T002")
		s.swap(next)
		s.wait(id, "done")
		s.pass(time.Minute)
		s.wantArchived(games)
		if open := s.problems(); len(open) > 0 {
			t.Errorf("with everything on T002, the open problems are %+v", open)
		}
		if n := about(); n != 0 {
			t.Errorf("%d more messages are about T001", n)
		}
		s.want("at the end", s.states(), "T001 lto5 damaged", "T002 lto5 open")
		unchanged()
	})
}

// The power goes before anything on the first tape of a collection has counted. Nobody needs the tape, so its
// cartridge is the next blank one after the word ERASE.
func TestAFirstTapeLosesItsEnd(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		before := s.nasNow()
		tp := s.blank()
		s.insert(tp)
		s.losesEndAfter(600_000)
		id := s.archive(games)
		s.awaitPowerCut()
		unchanged := s.untouched(tp)
		s.waitFor(id, "blank_tape", "T001 has no end of data after a power cut")
		s.pass(10 * time.Second)
		s.wantNoEnd("after the cut", "T001", "retired")
		if open := s.problems(); len(open) > 0 {
			t.Errorf("the open problems are %+v, although nothing was lost", open)
		}
		s.insert(tp)
		j := s.waitFor(id, "decision", "Type ERASE")
		s.refused("confirm_required", resolve(*j.Problem), object{"action": "erase", "confirm": "erase"})
		unchanged()
		send[api.Problem](s, http.MethodPost, resolve(*j.Problem), erase)
		s.wait(id, "done")
		if got := tp.State().Volume.Barcode; got != "T00002L5" {
			t.Errorf("the cartridge is %q now", got)
		}
		s.wantArchived(games)
		s.want("at the end", s.states(), "T001 lto5 destroyed", "T002 lto5 open")
		storagetest.Same(t, s.nas.root, before)
	})
}

// The power goes while an unmount writes the last index, and no index on the tape can be trusted afterwards. The
// job leaves its tape, the pages name it by its label and never call it foreign, and a check says that nothing on it
// can be read.
func TestOnlyTheLabelSaysWhichTapeItIs(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.first(games)
		s.nas.games("games/more", 1)
		s.scan()
		before := s.nasNow()
		s.losesEndAfter(600_000)
		id := s.archive(games)
		s.awaitPowerCut()
		s.must(tp.LoseIndex())
		unchanged := s.untouched(tp)
		s.waitFor(id, "blank_tape", "T001 has no end of data after a power cut")
		s.wantNoEnd("after the cut", "T001", "damaged")

		// Somebody inserts it again in place of a blank one. It is named, and nobody is asked about ERASE.
		s.insert(tp)
		j := s.waitFor(id, "blank_tape", "This is T001, which is marked as damaged.")
		if j.Problem != nil {
			t.Errorf("the job asks %d about a tape that the catalog knows", *j.Problem)
		}
		d := get[[]api.Drive](s, "/api/v1/drives")[0]
		if l := d.Loaded; l == nil || l.Tape != "T001" || l.Foreign || l.LTFS || l.Blank {
			t.Errorf("the drive has %+v", l)
		}
		s.wantPage("/jobs/"+fmt.Sprint(id)+"/insert-tape", "That's T001, ", "It goes back into the case marked T001.")
		s.wantPage("/drives", "This drive cannot read the tape that is in it.")

		s.swap(s.blank())
		s.wait(id, "done")
		s.wantArchived(games)
		s.swap(tp)
		check := s.check()
		s.wait(check, "done")
		s.wantLog(check, "LTFS cannot open T001 any more")
		s.wantNoEnd("after the check", "T001", "damaged")
		unchanged()
		storagetest.Same(t, s.nas.root, before)
	})
}

// The drive cannot say whether a tape has its end. When only tapeshelf starts again, the tape is repaired and goes
// on. After a power cut, the job leaves it, although its end may be there.
func TestADriveThatCannotSayItAfterAPowerCut(t *testing.T) {
	play(t, setup{silent: true}, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.blank()
		s.insert(tp)
		id := s.archive(games)
		s.wait(id, "write")
		s.pass(5 * time.Second)
		s.restartAbruptly()
		s.waitUntil(id, "the repair", func(j api.Job) bool { return strings.Contains(steps(j), "its end is checked first") })
		if j := s.wait(id, "done"); !slices.Equal(j.Tapes, []string{"T001"}) {
			t.Errorf("after a restart, the job has the tapes %v", j.Tapes)
		}
		s.wasInterrupted(id)
		s.wantArchived(games)

		s.nas.games("games/more", 1)
		s.scan()
		before := s.nasNow()
		id = s.archive(games)
		s.wait(id, "write")
		s.pass(5 * time.Second)
		s.cutPower()
		unchanged := s.untouched(tp)
		s.waitFor(id, "blank_tape", "The drive cannot tell whether the tape still has its end of data")
		s.wantNoEnd("after the cut", "T001", "damaged")
		s.insert(s.blank())
		if j := s.wait(id, "done"); !slices.Equal(j.Tapes, []string{"T002"}) {
			t.Errorf("after the cut, the job has the tapes %v", j.Tapes)
		}
		s.wantArchived(games)
		storagetest.Same(t, s.nas.root, before)
		unchanged()
	})
}

// The tape of a chain of snapshots loses its end. The chain ends, and the same snapshot is a full copy on a new tape.
// An old one comes back from the cut tape.
func TestAChainLosesItsEnd(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		docs := s.collect("Projects & docs", collection.Snapshot, "docs")
		tp := s.blank()
		s.insert(tp)
		old := s.nas.content("docs")
		s.wait(s.snapshot(docs), "done")
		s.must(os.Remove(s.nas.path("docs/app/LICENSE")))
		s.must(os.Remove(s.nas.path("docs/library/LICENSE")))
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		now := s.nas.content("docs")
		before := s.nasNow()
		s.pass(time.Hour)

		id := s.snapshot(docs)
		s.losesEndAfter(10_000)
		s.addsToOnlyCopy(id, "T001") // the licence
		s.awaitPowerCut()
		unchanged := s.untouched(tp)
		s.waitFor(id, "blank_tape", "T001 has no end of data after a power cut")
		next := s.blank()
		s.insert(next)
		s.wait(id, "done")
		s.wantNoEnd("after the cut", "T001", "damaged")
		s.wantSnapshots(next, now)
		s.wantArchived(docs)
		taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots") // the newest first
		if len(taken) != 2 || taken[0].Kind != "full" || taken[0].Tape != "T002" || taken[1].Tape != "T001" {
			t.Fatalf("the snapshots are %+v", taken)
		}

		ask := object{"kind": "restore", "as_of": taken[1].TakenAt, "folders": []object{{"collection": docs, "path": s.nas.path("docs")}}, "to": s.nas.path("back")}
		if plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", ask); plan.OnlyDamaged.Files != 2 || !slices.Equal(plan.OnlyDamaged.Tapes, []string{"T001"}) {
			t.Errorf("without the confirmation, the plan is %+v, want the licence only on T001", plan)
		}
		ask["allow_damaged_tapes"] = true
		s.feed(s.queue("restore", ask), []*fake.Tape{tp, next})
		got := map[string]string{}
		for name, content := range s.nas.content("back") {
			got[strings.TrimPrefix(name, "back/")] = content
		}
		if !maps.Equal(got, old) {
			t.Errorf("the first snapshot has %q, want %q", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(old)))
		}
		storagetest.OnlyNew(t, s.nas.root, before, "back")
		unchanged()
	})
}

// The tape is in the drive of another computer, which loses its power alone, or together with the NAS. What the
// spool of that computer still has goes nowhere.
func TestATapeInAnotherComputerLosesItsEnd(t *testing.T) {
	t.Parallel()
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint("the NAS too: ", both), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				garage := s.computerWith("GARAGE")
				s.onlyThere(garage)
				games := s.games()
				tp := s.blank()
				garage.drive.insert(tp)
				s.wait(s.archive(games), "done")
				s.nas.games("games/more", 2)
				s.scan()
				before := s.nasNow()
				id := s.archive(games)
				s.waitUntil(id, "the middle of the files", func(j api.Job) bool {
					return j.Progress != nil && j.Progress.TotalBytes > 0 && j.Progress.DoneBytes >= j.Progress.TotalBytes/3
				})
				garage.drive.LoseEnd()
				if both {
					s.process.losePower()
					garage.goesDark()
					s.awaitPowerCut()
					garage.comesBack()
				} else {
					garage.cutPower()
				}
				unchanged := s.untouched(tp)
				s.waitFor(id, "blank_tape", "T001 has no end of data after a power cut")
				s.wantNoEnd("after the cut", "T001", "damaged")
				garage.drive.insert(s.blank())
				s.ranOn("the job", id, garage.drive)
				s.wantArchived(games)
				if open := s.problems(); len(open) > 0 {
					t.Errorf("the open problems are %+v, although the NAS has everything", open)
				}
				storagetest.Same(t, s.nas.root, before)
				unchanged()
			})
		})
	}
}

// One of three tapes has lost its end in a power cut, and then the data folder is lost. The tapes bring the catalog
// back, which knows that. What the NAS has of that tape goes on a new one, and the rest comes back from it.
func TestRecoverWithATapeWithoutAnEnd(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slugs, tapes := s.onTapesOfTheirOwn("films", "games", "music")
		const gone = "games/Game 01 (Europe)/disc.iso"
		content := s.nas.read(gone)
		s.must(os.Remove(s.nas.path(gone)))
		before := s.nasNow()
		s.must(s.drive.TakeOut())
		jobtest.LoseEnd(t, s.shelf, tapes[1])
		unchanged := s.untouched(tapes[1])

		s.loseData()
		for _, tp := range []*fake.Tape{tapes[2], tapes[1], tapes[0]} {
			s.readCatalog(tp)
		}
		if state := s.recovery(); !state.Ready {
			t.Errorf("the recovery is %+v", state)
		}
		s.wantNoEnd("after the recovery", "T002", "damaged")
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.scan()
		s.pass(time.Minute)
		s.wantOnlyOn("after the recovery", "T002", 1)
		s.wantArchived(slugs[0])
		s.wantArchived(slugs[2])
		id := s.archive(slugs[1])
		s.waitFor(id, "blank_tape", "")
		next := s.blank()
		s.insert(next)
		s.wait(id, "done")
		s.wantArchived(slugs[1])
		storagetest.Same(t, s.nas.root, before)

		file := get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q=disc.iso&collection="+slugs[1]).Items[0].ID
		s.feed(s.queue("restore", object{"files": []object{{"id": file}}, "to": s.nas.root, "allow_damaged_tapes": true}), tapes)
		if got := s.nas.read(gone); string(got) != string(content) {
			t.Error("the file has not come back as it was")
		}
		storagetest.OnlyNew(t, s.nas.root, before, gone)
		s.scan()
		id = s.archive(slugs[1])
		s.waitFor(id, "tape", "T004")
		s.swap(next)
		s.wait(id, "done")
		s.pass(time.Minute)
		s.wantArchived(slugs[1])
		if open := s.problems(); len(open) > 0 {
			t.Errorf("at the end, the open problems are %+v", open)
		}
		unchanged()
	})
}
