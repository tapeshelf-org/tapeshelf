package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// wantIdentical checks that a tape has the files of another one, with the same names, contents and
// times, and that it says which copy it is.
func (s *scenario) wantIdentical(original, made *fake.Tape, number string, copy int) {
	s.t.Helper()
	files := func(t *fake.Tape) map[string]string {
		list, err := t.Files()
		s.must(err)
		all := map[string]string{}
		for _, f := range list {
			if ontape.Own(f.Path) {
				continue
			}
			content, err := t.ReadFile(f.Path)
			s.must(err)
			all[f.Path] = fmt.Sprint(f.ModTime.UTC(), " ", len(content), " ", bytes.Clone(content))
		}
		return all
	}
	a, b := files(original), files(made)
	for name, content := range a {
		if b[name] != content {
			s.t.Errorf("%s has another “%s” than its original", number, name)
		}
	}
	if len(a) != len(b) || len(a) == 0 {
		s.t.Errorf("%s has %d files, and its original %d", number, len(b), len(a))
	}
	from, err := ontape.Open(s.t.Context(), onTape{original})
	s.must(err)
	folder, err := ontape.Open(s.t.Context(), onTape{made})
	s.must(err)
	if folder.Tape != number || folder.Copy != copy || folder.Volume != from.Volume || folder.Collection.ID != from.Collection.ID || !folder.Full {
		s.t.Errorf("%s describes itself as %+v", number, folder.Info)
	}
	if a, b := from.Summary, folder.Summary; (a == nil) != (b == nil) || a != nil && *a != *b {
		s.t.Errorf("%s has the summary %+v, and its original %+v", number, b, a)
	}
}

// queued returns the unfinished jobs with their tapes, such as "T001 T101".
func (s *scenario) queued() (all []string) {
	s.t.Helper()
	for _, j := range s.unfinished() {
		all = append(all, strings.Join(j.Tapes, " "))
	}
	return all
}

// wantEmptyStaging says that no job has left anything in the staging folder.
func (s *scenario) wantEmptyStaging() {
	s.t.Helper()
	left, err := os.ReadDir(filepath.Join(s.process.dir, "staging"))
	s.must(err)
	if len(left) > 0 {
		s.t.Errorf("the staging folder has %v", left)
	}
}

// One write job fills two tapes and begins a third one. Each of the full ones gets its copy
// without anybody asking, through a restart and a power cut, and the open one gets none. Then
// somebody asks for one more copy, with the other way to number it. At last, an original cannot
// be read any more.
func TestCopies(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 9)
		games := s.collect("PS5", collection.Archive, "games")
		s.exporter = summarytest.Start(t, gameEntries(9)...)
		s.describe(games, object{"address": summarytest.Address})
		place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Family house"}).ID
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "copies": 2, "copy_places": []string{place}})
		s.scan()
		originals := s.small(3)
		job := s.archive(games)
		for i, tp := range originals {
			s.waitForBlank(job, i+1)
			s.insert(tp)
		}
		s.wait(job, "done")
		want := []string{"T001 T101", "T002 T102", "T003 T103"}[:strings.Count(s.volumes(games), "closed")]
		if got := s.queued(); !slices.Equal(got, want) || len(want) < 2 {
			t.Fatalf("the jobs are for %q, want %q", got, want)
		}
		s.restart()
		if got := s.queued(); !slices.Equal(got, want) {
			t.Fatalf("after a restart, the jobs are for %q, want %q", got, want)
		}

		// The drive has the last tape. The job asks for the first one, and then for a blank one.
		ids := []int64{}
		for _, j := range s.unfinished() {
			ids = append(ids, j.ID)
			if !j.Automatic || j.Kind != "copy" || j.Collection != games {
				t.Errorf("the job is %+v", j)
			}
		}
		same := s.untouched(originals[0])
		s.waitFor(ids[0], "tape", "T001")
		s.insert(originals[0])
		made := []*fake.Tape{s.blank(), s.blank(), s.blank(), s.blank()}
		s.waitFor(ids[0], "blank_tape", "T101")
		for _, id := range ids[2:] {
			s.tell(id, "cancel")
		}
		s.insert(made[0])
		s.wait(ids[0], "done")
		s.wantIdentical(originals[0], made[0], "T101", 2)
		// The copy has the entries of the original, on it and in tapeshelf.
		s.wantPages(games, "T101", made[0])
		_, first := s.ofTape(games, "T001")
		if _, copied := s.ofTape(games, "T101"); !slices.Equal(first, copied) {
			t.Errorf("the page of the copy has %q, and that of the original %q", copied, first)
		}
		s.waitFor(ids[1], "tape", "T002")
		s.insert(originals[1])
		s.waitFor(ids[1], "blank_tape", "T102")
		s.drive.PowerOffAtSync(2, fake.AfterIndex)
		s.insert(made[1])
		s.awaitPowerCut()
		s.answer(s.problem(ids[1], problem.PowerCut), problem.Continue)
		s.wait(ids[1], "done")
		s.wantIdentical(originals[1], made[1], "T102", 2)
		s.wantArchived(games)
		for _, v := range s.collection(games).Volumes[:2] {
			if len(v.Copies) != 2 || v.Copies[1].State != "written" || v.Copies[1].Tape != fmt.Sprintf("T10%d", v.Number) {
				t.Errorf("the volume is %+v", v)
			}
		}
		if trip := get[api.Trip](s, "/api/v1/trips/next"); trip.To != place || len(trip.Tapes) == 0 {
			t.Errorf("the next trip is %+v", trip)
		}

		// One more than the collection keeps.
		now := get[struct{ Version int64 }](s, "/api/v1/settings")
		send[struct{}](s, http.MethodPatch, "/api/v1/settings", object{"version": now.Version, "numbering": object{"copy_scheme": "next_free"}})
		plan := send[api.CopyPlan](s, http.MethodPost, "/api/v1/tapes/T001/copy?dry_run=true", object{"place": place})
		j := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/copy", object{"place": place})
		if plan.Copy != 3 || plan.Wanted || plan.NewTape != j.Tapes[1] || plan.Title != j.Title || plan.Files == 0 || plan.Bytes == 0 || strings.HasPrefix(plan.NewTape, "T2") {
			t.Errorf("the plan is %+v, and the job %+v", plan, j)
		}
		s.refused("conflict", "/api/v1/tapes/T001/copy", object{"copy": 3})
		s.waitFor(j.ID, "tape", "T001")
		s.insert(originals[0])
		s.waitFor(j.ID, "blank_tape", plan.NewTape)
		s.insert(made[2])
		s.wait(j.ID, "done")
		s.wantIdentical(originals[0], made[2], j.Tapes[1], 3)
		s.refused("conflict", "/api/v1/tapes/T001/copy", nil) // it has 3

		s.checkTapes()
		s.drive.eject()
		s.checkDescribed()
		same()
		s.wantEmptyStaging()

		// T002 goes bad, and a third copy of it is refused.
		s.outside(originals[1], func() error { return originals[1].MakeUnreadable(s.written(originals[1])[0], 10) })
		j = send[api.Job](s, http.MethodPost, "/api/v1/tapes/T002/copy", nil)
		s.wait(j.ID, "failed")
		s.wantSuspect("T002")
		if open := s.problems(); len(open) != 1 || open[0].Kind != app.ProblemTapeCheck || open[0].Tape != "T002" {
			t.Errorf("the open problems are %+v", open)
		}
		s.refused("conflict", "/api/v1/tapes/T002/copy", nil)
		s.wantPage("/tapes?tape=T002", "Check this tape first", "in the drive Today Suspect")
		s.wantPage("/tapes/T002/copy", "Check T002 first")
		s.wantEmptyStaging()
	})
}

// notQueued describes what has no job, such as "write games too_little" or "copy T001/2 blank_tape".
func (s *scenario) notQueued() (all []string) {
	s.t.Helper()
	for _, n := range get[[]api.NotQueued](s, "/api/v1/jobs/not-queued") {
		what := n.Collection
		if n.Copy != nil {
			what = fmt.Sprintf("%s/%d", n.Tape, *n.Copy)
		}
		all = append(all, n.Kind+" "+what+" "+string(n.Reason))
	}
	return all
}

// What waits to be written gets the blank tapes before the copies do. A full tape needs its copy
// at the moment when the next volume begins, and the only blank tape goes to the write job.
func TestWritesComeBeforeCopies(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collect("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // so it is full after one job
		s.scan()
		s.first(games)
		s.nas.games("games", 2)
		s.scan()
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 1})
		s.want("before", s.notQueued(), "write ps5 too_little")

		// Both are due after the same change.
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{
			"version": s.collection(games).Version, "copies": 2, "archive": object{"start_volume_at_bytes": 1},
		})
		jobs := s.waitForJobs(1)
		if j := jobs[0]; j.Kind != "write" || !j.Automatic || !slices.Equal(j.Tapes, []string{"T002"}) {
			t.Errorf("the job is %+v", j)
		}
		s.want("with one blank tape", s.notQueued(), "copy T001/2 blank_tape")
		s.waitForBlank(jobs[0].ID, 1)
		s.insert(s.blank())
		s.wait(jobs[0].ID, "done")
		s.wantArchived(games)
		s.want("after the write", s.notQueued(), "copy T001/2 blank_tape", "copy T002/2 blank_tape")

		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 1})
		if jobs := s.waitForJobs(1); jobs[0].Kind != "copy" || !slices.Equal(jobs[0].Tapes, []string{"T001", "T101"}) {
			t.Errorf("then the job is %+v", jobs[0])
		}
		s.want("with the next blank tape", s.notQueued(), "copy T002/2 blank_tape")
	})
}
