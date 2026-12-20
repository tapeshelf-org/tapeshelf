package e2e

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// planMove asks what another generation changes.
func (s *scenario) planMove(choices object) api.MigrationPlan {
	s.t.Helper()
	if choices == nil {
		choices = object{}
	}
	return send[api.MigrationPlan](s, http.MethodPost, "/api/v1/migration/plan", choices)
}

// applyMove applies choices to the library as it is.
func (s *scenario) applyMove(choices object) api.MigrationPlan {
	s.t.Helper()
	body := object{"version": s.planMove(choices).Version}
	for name, value := range choices {
		body[name] = value
	}
	return send[api.MigrationPlan](s, http.MethodPost, "/api/v1/migration/apply", body)
}

// choices writes what a plan says about each collection: "ps5 finish_open of 2, 0 new".
func choices(p api.MigrationPlan) (all []string) {
	for _, c := range p.CollectionChanges {
		choice := "nothing"
		if c.Choice != nil {
			choice = string(*c.Choice)
		}
		all = append(all, fmt.Sprintf("%s %s of %d, %d new", c.Collection, choice, len(c.Options), c.NewVolumes))
	}
	return all
}

// states writes the tapes: "T001 lto5 full".
func (s *scenario) states() (all []string) {
	s.t.Helper()
	for _, t := range get[[]api.Tape](s, "/api/v1/tapes") {
		all = append(all, fmt.Sprintf("%s %s %s", t.ID, t.Generation, t.State))
	}
	return all
}

func (s *scenario) want(what string, got []string, want ...string) {
	s.t.Helper()
	if !slices.Equal(got, want) {
		s.t.Errorf("%s: %q\nwant %q", what, got, want)
	}
}

// An LTO-7 drive comes next to an LTO-5 one. What somebody chooses decides what the next write, the
// next volume and the next snapshot do, also for jobs that are there already, and can be changed as
// long as nothing has begun.
func TestChoicesForANewGeneration(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		old, ps5, chain := s.drive, s.blank(), s.blank()
		old.insert(ps5)
		s.wait(s.archive(games), "done")
		old.eject()
		old.insert(chain)
		docs := s.collect("Docs", collection.Snapshot, "docs")
		s.wait(s.snapshot(docs), "done")

		// The plan needs no drive, changes nothing, and is the same each time.
		before := s.states()
		p := s.planMove(nil)
		if p.Generation == nil || *p.Generation != "lto7" || p.Drive != nil || p.AppliedAt != nil || p.TapeBytes != 5_731e9 {
			t.Errorf("without a drive: %+v", p)
		}
		s.want("the suggestion", choices(p), "ps5 finish_open of 2, 0 new", "docs new_chain of 2, 1 new")
		if again := s.planMove(nil); !reflect.DeepEqual(again, p) {
			t.Errorf("the second answer is another one:\n%+v\n%+v", p, again)
		}
		s.refused("conflict", "/api/v1/migration/apply", object{"version": p.Version})

		next := s.connect("NEW", 7)
		s.refused("conflict", "/api/v1/migration/apply", object{"version": p.Version}) // there is a drive now
		p = s.planMove(nil)
		s.refused("bad_request", "/api/v1/migration/apply", object{})
		s.refused("bad_request", "/api/v1/migration/apply", object{"version": p.Version, "choices": object{games: "new_chain"}})
		s.wantDrives("before anybody applies", "DRIVE1 idle all", "NEW new")
		s.want("the tapes", s.states(), before...)

		// Nothing is closed at once, so the choice can be taken back.
		p = s.applyMove(object{"choices": object{games: "close_open"}})
		s.wantDrives("afterwards", "DRIVE1 idle finish_volumes", "NEW idle all")
		s.want("the tapes", s.states(), before...)
		if p.AppliedAt == nil {
			t.Error("nobody can see that the plan was applied")
		}
		// What was applied is the suggestion from then on.
		s.want("then", choices(s.planMove(nil)), "ps5 close_open of 2, 0 new", "docs new_chain of 2, 1 new")
		s.applyMove(object{"choices": object{games: "finish_open"}})
		s.want("taken back", choices(s.planMove(nil)), "ps5 finish_open of 2, 0 new", "docs new_chain of 2, 1 new")
		s.nas.games("games", 2)
		s.scan()
		old.eject()
		old.insert(ps5)
		s.ranOn("more for the open volume", s.archive(games), old)

		// A job that waits for the open tape in the old drive follows the choice, and goes to the new
		// drive. The tape is closed when the new volume has begun.
		old.eject()
		s.must(old.TakeOut())
		s.nas.games("games", 3)
		s.scan()
		id := s.archive(games)
		s.waitFor(id, "tape", "T001")
		blocks := s.snapshot(docs) // a new chain, although nothing has changed
		s.waitForBlank(blocks, 1)
		s.applyMove(object{"choices": object{games: "close_open"}})
		s.restart() // it is stored
		if j := s.waitUntil(id, "the queue for the other drive", func(j api.Job) bool { return j.State == job.Queued }); !slices.Equal(j.Tapes, []string{"T004"}) || !slices.Equal(j.Drives, []string{"NEW"}) {
			t.Errorf("the job that waited for T001:\n%s", describeJob(j))
		}
		s.want("before a new tape is there", s.states(), before...)
		newChain, newVolume := s.tape(fake.TapeOptions{Generation: 7}), s.tape(fake.TapeOptions{Generation: 7})
		next.insert(newChain)
		s.ranOn("the snapshot", blocks, next)
		s.want("after the snapshot", s.states(), "T001 lto5 open", "T002 lto5 full", "T003 lto7 open")
		if all := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots"); len(all) != 2 || all[0].Kind != "full" || all[0].Tape != "T003" {
			t.Errorf("the snapshots are %+v", all)
		}
		s.waitForBlank(id, 1)
		s.must(next.TakeOut())
		next.insert(newVolume)
		s.ranOn("the new volume", id, next)
		s.want("in the end", s.states(), "T001 lto5 full", "T002 lto5 full", "T003 lto7 open", "T004 lto7 open")
		s.want("the last plan", choices(s.planMove(nil)), "ps5 nothing of 0, 0 new", "docs nothing of 0, 0 new")
		s.wantArchived(games)
	})
}

// A volume that begins at once begins by itself, and the one after it waits for enough again.
func TestStartNow(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collect("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // so it is full after one job
		s.scan()
		s.insert(s.blank())
		s.wait(s.archive(games), "done")
		s.want("the first volume", s.states(), "T001 lto5 full")
		s.nas.games("games", 2)
		s.scan()
		s.wantNotQueued(games, collection.NotEnough)

		next := s.connect("NEW", 7)
		s.want("the suggestion", choices(s.planMove(nil)), "ps5 start_at_amount of 2, 0 new")
		s.applyMove(nil)
		s.wantNotQueued(games, collection.NotEnough)
		p := s.applyMove(object{"choices": object{games: "start_now"}})
		s.want("applied", choices(p), "ps5 start_now of 2, 1 new")
		jobs := s.waitForJobs(1)
		next.insert(s.tape(fake.TapeOptions{Generation: 7}))
		s.ranOn("the volume that begins at once", jobs[0].ID, next)
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000})
		s.want("the second volume", s.states(), "T001 lto5 full", "T002 lto7 full")

		s.nas.games("games", 3)
		s.scan()
		s.wantNotQueued(games, collection.NotEnough)
		s.want("the last plan", choices(s.planMove(object{"generation": "lto7"})), "ps5 start_at_amount of 2, 0 new")
	})
}

// waitForJobs waits until somebody has put so many jobs into the queue.
func (s *scenario) waitForJobs(n int) (jobs []api.Job) {
	s.t.Helper()
	s.must(s.watch("/api/v1/jobs?state=queued", []string{"queue.changed"}, func([]byte) (bool, error) {
		jobs = s.unfinished()
		return len(jobs) == n, nil
	}))
	return jobs
}

// The new drive takes the place of the old one. If it can read the old tapes, their volumes are closed
// and copied. If it cannot, they stay as they are, and the plan says that they are lost without the old
// drive.
func TestReplacingTheDrive(t *testing.T) {
	t.Parallel()
	for _, g := range []tape.Generation{7, 9} {
		t.Run(g.Printed(), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 1)
				s.nas.write("docs/plan.txt", noise("plan", 30_000))
				games := s.collectSmall("PS5", collection.Archive, "games")
				send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "copies": 2})
				s.scan()
				s.insert(s.blank())
				s.wait(s.archive(games), "done")
				s.drive.eject()
				s.insert(s.blank())
				docs := s.collect("Docs", collection.Snapshot, "docs")
				s.wait(s.snapshot(docs), "done")
				next := s.connect("NEW", g)

				asked := object{"keep_both": false}
				p := s.planMove(asked)
				if reads := g == 7; (len(p.OnlyOldDrive) == 0) != reads || p.CollectionChanges[0].Stuck == reads || p.OldTapes[0].Readable != reads {
					t.Errorf("the plan says %+v", p)
				}
				// With LTO-7, the closed volume needs its copy.
				if want := map[tape.Generation]int{7: 2, 9: 1}[g]; p.TapesNeeded != want {
					t.Errorf("it needs %d tapes, want %d", p.TapesNeeded, want)
				}
				// Nobody can replace a drive that works, and then nothing else has changed either.
				busy := s.drive.test()
				s.wait(busy, "running")
				s.refused("drive_busy", "/api/v1/migration/apply", object{"version": s.planMove(asked).Version, "keep_both": false})
				if p := s.planMove(asked); p.AppliedAt != nil {
					t.Error("a plan that was refused is applied")
				}
				s.tell(busy, "cancel")
				s.wait(busy, "cancelled")

				s.applyMove(asked)
				s.wantDrives("afterwards", "DRIVE1 new", "NEW idle all")
				state := map[tape.Generation]string{7: "full", 9: "open"}[g]
				s.want("the tapes", s.states(), "T001 lto5 "+state, "T002 lto5 "+state)
				// The volume that was closed gets its copy now, without anybody asking.
				s.pass(time.Minute)
				copies := slices.DeleteFunc(s.unfinished(), func(j api.Job) bool { return j.Kind != "copy" })
				if (len(copies) == 1) != (g == 7) {
					t.Fatalf("there are the copies %+v", copies)
				}
				for _, j := range copies {
					s.tell(j.ID, "cancel")
					s.wait(j.ID, "cancelled")
				}
				s.nas.games("games", 2)
				s.scan()
				next.insert(s.tape(fake.TapeOptions{Generation: g}))
				id := s.archive(games)
				s.ranOn("the next game", id, next)
				next.insert2(s.tape(fake.TapeOptions{Generation: g}))
				s.ranOn("the next snapshot", s.snapshot(docs), next)
				if all := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots"); len(all) != 2 || all[0].Kind != "full" {
					t.Errorf("the snapshots are %+v", all)
				}
			})
		})
	}
}

// A job that writes already ends as it was planned, and its tape gets nothing after it. With two
// copies of the snapshots, both chains begin again on new tapes.
func TestChoicesWhileAJobRuns(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		old, ps5 := s.drive, s.blank()
		old.insert(ps5)
		s.wait(s.archive(games), "done")
		old.eject()
		old.insert(s.blank())
		docs := s.keepTwo("Docs", "docs")
		s.wait(s.snapshot(docs), "done")
		id := s.second(docs).ID
		s.waitForBlank(id, 1)
		s.swap(s.blank())
		s.wait(id, "done")
		old.eject()
		old.insert(ps5)
		next := s.connect("NEW", 7)
		next.adopt() // the roles are there already

		s.nas.games("games", 3)
		s.scan()
		id = s.archive(games)
		s.wait(id, "verify")
		p := s.applyMove(object{"choices": object{games: "close_open"}})
		if docs := p.CollectionChanges[1]; docs.NewVolumes != 1 || docs.NewCopies != 1 {
			t.Errorf("two chains begin, and the plan says %+v", docs)
		}
		s.ranOn("the job that was running", id, old)
		s.want("after it", s.states(), "T001 lto5 open", "T002 lto5 open", "T102 lto5 open")

		s.nas.games("games", 4)
		s.nas.write("docs/plan.txt", noise("another plan", 30_000))
		s.scan()
		next.insert(s.tape(fake.TapeOptions{Generation: 7}))
		s.ranOn("the next job", s.archive(games), next)
		next.eject()
		next.insert(s.tape(fake.TapeOptions{Generation: 7}))
		s.ranOn("the next snapshot", s.snapshot(docs), next)
		id = s.second(docs).ID
		s.waitForBlank(id, 1)
		next.eject()
		next.insert(s.tape(fake.TapeOptions{Generation: 7}))
		s.ranOn("its copy", id, next)
		s.want("in the end", s.states(), "T001 lto5 full", "T002 lto5 full", "T003 lto7 open", "T004 lto7 open", "T102 lto5 full", "T104 lto7 open")
		s.wantArchived(games)
	})
}
