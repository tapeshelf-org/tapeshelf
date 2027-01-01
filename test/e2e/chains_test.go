package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// second waits for the job that tapeshelf adds by itself for the newest snapshot.
func (s *scenario) second(slug string) api.Job {
	s.t.Helper()
	var found []api.Job
	s.must(s.watch("/api/v1/jobs", []string{"queue.changed", "job.updated"}, func([]byte) (bool, error) {
		found = slices.DeleteFunc(s.unfinished(), func(j api.Job) bool { return j.Kind != "snapshot_copy" })
		return len(found) > 0, nil
	}))
	if j := found[0]; len(found) != 1 || !j.Automatic || j.Collection != slug {
		s.t.Errorf("the jobs for the second chain are %+v", found)
	}
	return found[0]
}

// swap takes the tape out that stays in the drive for the other chain.
func (s *scenario) swap(t *fake.Tape) {
	s.t.Helper()
	s.drive.eject()
	s.insert(t)
}

// keepTwo makes a collection of snapshots with a second copy at the office.
func (s *scenario) keepTwo(name, folder string) string {
	s.t.Helper()
	slug := s.collect(name, collection.Snapshot, folder)
	place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Office"}).ID
	send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{"version": s.collection(slug).Version, "copies": 2, "copy_places": []string{place}})
	return slug
}

// Three snapshots go on two chains without anybody asking for the second one. A file changes
// between the two writes, the power fails during one, and the first chain needs a new tape alone.
// Then the tapes of the first chain are lost, and the other one gives every snapshot back.
func TestTwoChainsOfSnapshots(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
	play(t, with, func(t *testing.T, s *scenario) {
		s.nas.write("docs/a.img", noise("a", 2_200_000))
		s.nas.write("docs/b.img", noise("b", 1_200_000))
		s.nas.write("docs/plan.txt", noise("plan", 30_000))
		docs := s.keepTwo("Docs", "docs")
		first, second := s.small(2), s.blank()
		taken := func() []api.Snapshot { return get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots") }

		s.insert(first[0])
		one := s.nas.content("docs")
		s.wait(s.snapshot(docs), "done")
		id := s.second(docs).ID
		s.waitFor(id, "blank_tape", "This job has not ejected T001")
		s.pass(12 * time.Hour) // the night is no time for this, also without quiet hours
		if m := s.wantTold("the second chain waits", "Insert a blank LTO-5 tape")[0]; !strings.HasPrefix(m.Text, "It becomes T101.\nJob #2, “Docs: snapshot → Vol. 1, copy 2”, waits for it.") {
			t.Errorf("%+v", m)
		}
		s.wantPage("/collections/"+docs+"/snapshots", "The last snapshot goes on a second tape")
		s.wantPage("/jobs/2/insert-tape", "For copy 2 of “Docs Vol. 1”, which belongs at Office.", "T101")
		s.nas.write("docs/plan.txt", noise("another plan", 30_000))
		s.drive.PowerOffAtSync(1, fake.AfterIndex)
		s.swap(second)
		s.awaitPowerCut()
		s.finish(id, []*fake.Tape{second})
		s.wantLog(id, "docs/plan.txt")
		lacking := maps.Clone(one)
		delete(lacking, "docs/plan.txt")
		s.wantSnapshots(first[0], one)
		if d := s.wantSnapshots(second, lacking)[0]; d.Files != 2 || d.LeftOut != 1 || d.New != 3 {
			t.Errorf("the second tape says %+v", d)
		}
		if got := taken()[0]; got.Tape != "T001" || got.LeftOut != 0 || !reflect.DeepEqual(got.Copies, []api.SnapshotCopy{{Copy: 2, Tape: "T101", Chain: "T101", Needs: []string{}, Kind: "full", SizeBytes: 3_400_000, Lacks: 1}}) {
			t.Errorf("the snapshot is %+v", got)
		}
		s.wantPage("/collections/"+docs+"/snapshots", "copy 2", "2 files, without 1 that had changed by then")
		s.wantPage("/tapes/T101/copy", "Docs has a chain of snapshots")
		if trip := get[api.Trip](s, "/api/v1/trips/next"); trip.To != "office" || len(trip.Tapes) != 1 || trip.Tapes[0].Tape != "T101" {
			t.Errorf("the next trip is %+v", trip)
		}

		// The next one needs the first tape only, and then the second one. Both get the changes.
		s.nas.write("docs/new.txt", noise("new", 40_000))
		two := s.nas.content("docs")
		s.swap(first[0])
		id = s.snapshot(docs)
		s.addsToOnlyCopy(id, "T001") // the first plan.txt, which the second tape lacks
		s.wait(id, "done")
		id = s.second(docs).ID
		s.waitFor(id, "tape", "T101")
		s.swap(second)
		s.wait(id, "done")

		// This one has no room on the first tape. The second chain goes on where it is.
		s.nas.write("docs/a.img", noise("a again", 2_200_000))
		three := s.nas.content("docs")
		id = s.snapshot(docs)
		s.waitFor(id, "blank_tape", "")
		s.insert(first[1])
		s.wait(id, "done")
		s.waitFor(s.second(docs).ID, "tape", "T101")
		s.swap(second)
		s.wait(s.unfinished()[0].ID, "done")
		s.wantSnapshots(first[0], one, two)
		s.wantSnapshots(first[1], three)
		s.wantSnapshots(second, lacking, two, three)
		s.checkTapes()
		s.checkDescribed()
		all := taken()
		slices.Reverse(all)
		if len(all) != 3 || all[2].Kind != "full" || all[2].Tape != "T002" || all[2].Copies[0].Kind != "changes" || all[2].Copies[0].Tape != "T101" {
			t.Fatalf("the snapshots are %+v", all)
		}

		// The copy of the catalog on the second chain knows both. From here on, that is all there is.
		before := s.dump()
		s.loseData()
		s.readCatalog(second)
		s.wantRecovery(true, "T101 source, T002 wanted") // something can have been written there later
		s.readCatalog(first[1])
		s.wantRecovery(true, "T002 older, T101 source")
		after := s.dump()
		for _, table := range []string{"snapshots", "snapshot_changes", "snapshot_copies", "snapshot_needs", "snapshot_holds"} {
			if !slices.Equal(before[table], after[table]) {
				t.Errorf("the table %s has\n%s\nwant\n%s", table, strings.Join(after[table], "\n"), strings.Join(before[table], "\n"))
			}
		}
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
		s.insert(second)
		for _, id := range []string{"T001", "T002"} {
			send[api.Tape](s, http.MethodPost, "/api/v1/tapes/"+id+"/lost", object{"reason": library.Lost})
		}
		elsewhere := func(tape, want string) {
			t.Helper()
			p := get[api.RecoveryPlan](s, "/api/v1/tapes/"+tape+"/recovery-plan").Snapshots
			if got := fmt.Sprintf("%d of %d on %v, newest on %v", p.Also, p.On, p.Tapes, p.Newest); got != want {
				t.Errorf("without %s: %s, want %s", tape, got, want)
			}
		}
		elsewhere("T001", "1 of 2 on [T101], newest on [{T101 0}]") // T101 lacks a file of the first one
		elsewhere("T002", "1 of 1 on [T101], newest on [{T101 0}]")
		s.must(os.RemoveAll(s.nas.path("docs")))
		s.must(os.Mkdir(s.nas.path("docs"), 0o755))
		s.restoreAsOf(docs, "docs", all[1].TakenAt, two)
		s.restoreAsOf(docs, "docs", all[2].TakenAt, three)
		plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", object{"kind": "restore", "folders": []object{{"collection": docs, "path": s.nas.path("docs")}}, "as_of": all[0].TakenAt})
		if plan.Files != 2 || plan.OnNoTape != 1 || len(plan.Tapes) != 1 || plan.Tapes[0].ID != "T101" {
			t.Errorf("the plan for the first snapshot is %+v", plan)
		}
		s.drive.eject()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T101/lost", object{"reason": library.Lost})
		elsewhere("T101", "0 of 3 on [], newest on []")
		for _, one := range all {
			s.refused("conflict", "/api/v1/jobs?dry_run=true", object{"kind": "restore", "folders": []object{{"collection": docs, "path": s.nas.path("docs")}}, "as_of": one.TakenAt})
		}
		if text := strings.Join(s.queued(), " "); text != "" {
			t.Errorf("after the loss, there are jobs for %s", text)
		}
	})
}
