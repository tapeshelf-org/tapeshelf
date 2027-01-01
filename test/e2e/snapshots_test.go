package e2e

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Every snapshot can be put together again from its tape alone, whatever has happened since.

// content is what a folder on the NAS has now, by the path of each file.
func (n *nas) content(folder string) map[string]string {
	n.t.Helper()
	files := map[string]string{}
	n.must(fs.WalkDir(os.DirFS(n.root), folder, func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files[name] = string(n.read(name))
		}
		return err
	}))
	return files
}

// snapshot queues a snapshot, as a script does.
func (s *scenario) snapshot(slug string) int64 {
	s.t.Helper()
	return s.queue("snapshot", object{"collection": slug})
}

// scheduled waits for the job of the next snapshot, and compares its time with the collection.
func (s *scenario) scheduled(slug string) (next api.Job) {
	s.t.Helper()
	s.must(s.watch("/api/v1/jobs?state=scheduled", []string{"queue.changed"}, func([]byte) (bool, error) {
		for _, j := range get[struct{ Items []api.Job }](s, "/api/v1/jobs?state=scheduled").Items {
			if j.Collection == slug {
				next = j
				return true, nil
			}
		}
		return false, nil
	}))
	if at := s.collection(slug).Snapshot.NextAt; at == nil || next.ScheduledAt == nil || !at.Equal(*next.ScheduledAt) {
		s.t.Errorf("the collection has the next snapshot at %v, and the job is %+v", at, next)
	}
	return next
}

// wantSnapshots rebuilds every snapshot of a tape with nothing but the tape.
func (s *scenario) wantSnapshots(t *fake.Tape, want ...map[string]string) []ontape.Snapshot {
	s.t.Helper()
	folder, err := ontape.Open(s.t.Context(), onTape{t})
	s.must(err)
	s.must(folder.Check(s.t.Context()))
	if len(folder.Snapshots) != len(want) {
		s.t.Fatalf("the tape has %d snapshots, want %d: %+v", len(folder.Snapshots), len(want), folder.Snapshots)
	}
	got := make([]map[string]string, len(want))
	for i := range got {
		got[i] = map[string]string{}
	}
	s.must(folder.Manifest(s.t.Context(), func(l ontape.Line) error {
		content, err := t.ReadFile(l.Name)
		for i := range got {
			if err == nil && l.Snapshots.Has(i+1) {
				got[i][l.Path] = string(content[l.Offset:][:l.Length])
			}
		}
		return err
	}))
	for i := range want {
		if !maps.Equal(got[i], want[i]) {
			s.t.Errorf("snapshot %d has %q, want %q", i+1, slices.Sorted(maps.Keys(got[i])), slices.Sorted(maps.Keys(want[i])))
		}
	}
	return folder.Snapshots
}

// wantOnPage checks what the page Snapshots says.
func (s *scenario) wantOnPage(slug string, parts ...string) {
	s.t.Helper()
	page, err := s.process.request("GET", "/collections/"+slug+"/snapshots", nil)
	s.must(err)
	for _, part := range parts {
		if !strings.Contains(string(page), part) {
			s.t.Errorf("the page has no %q:\n%s", part, page)
		}
	}
}

func (s *scenario) setSnapshots(slug string, settings object) {
	s.t.Helper()
	send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{"version": s.collection(slug).Version, "snapshot": settings})
}

// A full copy and two snapshots with changes. The power fails during the second one, and the
// command before the third one fails.
func TestSnapshotsOfAFolder(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		docs := s.collect("Projects & docs", collection.Snapshot, "docs")
		tp := s.blank()
		s.insert(tp)
		want := []map[string]string{s.nas.content("docs")}
		s.wait(s.snapshot(docs), "done")

		// New, changed, moved and deleted.
		s.nas.write("docs/dokumenty/nowy.txt", noise("new", 30_000))
		s.nas.write("docs/app/src/a/x/module00.go", noise("changed", 400))
		s.must(os.Rename(s.nas.path("docs/library/LICENSE"), s.nas.path("docs/library/COPYING")))
		s.must(os.Remove(s.nas.path("docs/app/src/empty.go")))
		want = append(want, s.nas.content("docs"))
		s.drive.PowerOffAtSync(1, fake.AfterIndex)
		id := s.snapshot(docs)
		s.addsToOnlyCopy(id, "T001") // the files that were changed and deleted
		s.awaitPowerCut()
		s.wantSnapshots(tp, want[0])
		s.finish(id, []*fake.Tape{tp})
		s.wasInterrupted(id)
		s.wantSnapshots(tp, want...)

		s.setSnapshots(docs, object{"pre_command": "echo no connection; exit 2"})
		id = s.snapshot(docs)
		p := s.problem(id, problem.CommandFailed)
		s.wantLog(id, "> no connection")
		dump := s.nas.path("docs/dump.sql")
		s.setSnapshots(docs, object{"pre_command": "printf 'create table' > '" + dump + "'"})
		s.answer(p, problem.Retry)
		s.wait(id, "done")
		want = append(want, s.nas.content("docs"))
		if want[2]["docs/dump.sql"] != "create table" {
			t.Error("the command has not run before the snapshot")
		}
		taken := s.wantSnapshots(tp, want...)
		s.wantArchived(docs)
		s.wantOnPage(docs, "Projects &amp; docs", "T001", "Full copy", ">1 changed<", ">2 new<", ">2 deleted<", ">65 files<")
		for i, tree := range want {
			s.wantPage(planOf(docs, taken[i].TakenAt), "Everything as it was on", fmt.Sprintf("%d files", len(tree)), "T001 · Projects & docs Vol. 1 · in the drive", "Your folders stay as they are.")
		}
		s.wantPage("/tapes?tape=T001", "Projects & docs Vol. 1 Snapshot 3 snapshots", "In the drive now")
		s.wantPage("/tapes/T001/copy", "Projects & docs has a chain of snapshots")

		// Each one comes back as a whole and in part, after everything on the NAS is gone. The
		// staging folder is gone too, because a restore can be larger than it, so it never uses it.
		s.must(os.RemoveAll(s.nas.path("docs")))
		s.must(os.Mkdir(s.nas.path("docs"), 0o755))
		staging := filepath.Join(s.process.dir, "staging")
		s.must(os.Remove(staging))
		defer func() {
			if _, err := os.Lstat(staging); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a restore has made the staging folder: %v", err)
			}
		}()
		for i, tree := range want {
			s.restoreAsOf(docs, "docs", taken[i].TakenAt, tree)
			part := maps.Clone(tree)
			maps.DeleteFunc(part, func(name, _ string) bool { return !strings.HasPrefix(name, "docs/library/") })
			s.restoreAsOf(docs, "docs/library", taken[i].TakenAt, part)
			// And so does what the next one does not have any more, without a name.
			if i+1 < len(want) {
				gone := maps.Clone(tree)
				maps.DeleteFunc(gone, func(name, _ string) bool { _, kept := want[i+1][name]; return kept })
				s.wantDeleted(docs, taken[i].TakenAt, taken[i+1].Deleted, gone)
			}
		}
	})
}

// planOf is the address of what the page Snapshots shows for one of them.
func planOf(slug string, takenAt time.Time) string {
	return "/collections/" + slug + "/snapshots/restore?as_of=" + takenAt.UTC().Format(time.RFC3339)
}

// wantDeleted checks that the list of what was deleted after a snapshot has as many files as the
// table says, and that everything in it comes back as it was.
func (s *scenario) wantDeleted(slug string, at time.Time, count int64, want map[string]string) {
	s.t.Helper()
	list := get[api.PastFiles](s, fmt.Sprintf("/api/v1/collections/%s/snapshots/files?only=deleted&as_of=%s", slug, at.UTC().Format(time.RFC3339)))
	if list.Folder.Files != count || count != int64(len(want)) {
		s.t.Errorf("%d files were deleted after %v, the list has %d, want %d", count, at, list.Folder.Files, len(want))
	}
	if count == 0 {
		return
	}
	params := object{"kind": "restore", "folders": []object{{"collection": slug, "path": s.nas.root, "only": "deleted"}}, "as_of": at}
	to := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", params).To
	s.restore(params)
	got, back := map[string]string{}, strings.TrimPrefix(to, s.nas.root+"/")
	for name, content := range s.nas.content(back) {
		got[strings.TrimPrefix(name, back+"/")] = content
	}
	if !maps.Equal(got, want) {
		s.t.Errorf("what was deleted after %v is %q, want %q", at, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	s.must(os.RemoveAll(to))
}

// restoreAsOf restores a folder as it was and compares it with want, file for file. Then it
// deletes what has come back. It inserts the others when the job asks for the next tape.
func (s *scenario) restoreAsOf(slug, folder string, at time.Time, want map[string]string, others ...*fake.Tape) {
	s.t.Helper()
	params := object{"kind": "restore", "folders": []object{{"collection": slug, "path": s.nas.path(folder)}}, "as_of": at}
	plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", params)
	if plan.Files != int64(len(want)) || plan.AsOf == nil || !plan.AsOf.Equal(at) || plan.Estimated || plan.LeftOut != 0 || plan.OnNoTape != 0 || plan.To != plan.Own {
		s.t.Errorf("the plan for %s as of %v is %+v, want %d files", folder, at, plan, len(want))
	}
	s.restore(params, others...)
	got, back := map[string]string{}, strings.TrimPrefix(plan.To, s.nas.root+"/")
	for name, content := range s.nas.content(back) {
		got[strings.TrimPrefix(name, back+"/")] = content
	}
	if !maps.Equal(got, want) {
		s.t.Errorf("%s as of %v has %q, want %q", folder, at, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	s.must(os.RemoveAll(plan.To))
}

// With one tape for each chain, what has no room begins anew on the next one.
func TestSnapshotsGoOnANewTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.write("docs/a.img", noise("a", 2_200_000))
		s.nas.write("docs/b.img", noise("b", 1_200_000))
		docs := s.collect("Docs", collection.Snapshot, "docs")
		tapes := s.small(2)
		s.insert(tapes[0])
		want := []map[string]string{s.nas.content("docs")}
		s.wait(s.snapshot(docs), "done")

		s.nas.write("docs/a.img", noise("a again", 2_200_000))
		want = append(want, s.nas.content("docs"))
		id := s.snapshot(docs)
		s.waitFor(id, "blank_tape", "")
		s.wantSnapshots(tapes[0], want[0])
		s.insert(tapes[1])
		s.wait(id, "done")
		s.wantSnapshots(tapes[0], want[0])
		s.wantSnapshots(tapes[1], want[1])
		if got := s.volumes(docs); got != "closed open" {
			t.Errorf("the volumes are %s", got)
		}
		s.wantArchived(docs)
		s.wantOnPage(docs, "T001", "T002")
		// The page says which tape the older one needs, also if the next one has most of it.
		taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots")
		s.wantPage(planOf(docs, taken[1].TakenAt), "2 files", "Restore · insert T001")
		s.wantPage(planOf(docs, taken[0].TakenAt), "2 files", "T002 · Docs Vol. 2 · in the drive")

		// The newest tape is lost. Nothing rebuilds it, and its page leads to the next snapshot.
		s.drive.eject()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T002/lost", object{"reason": library.Lost})
		s.refused("conflict", "/api/v1/tapes/T002/rebuild", object{})
		if p := get[api.RecoveryPlan](s, "/api/v1/tapes/T002/recovery-plan").Snapshots; p == nil || p.On != 1 || p.Also != 0 || len(p.Newest) != 0 || !p.BeginsAgain || p.NextAt == nil || p.Refused != "" {
			t.Errorf("the plan has %+v", p)
		}
		part := routes.Fragment("recovery-rebuild-T002")
		s.wantPage(part, "Your folders are not safe on a tape now", "The snapshot on T002 is on no other tape.", "Take a snapshot now")
		s.nas.write("docs/a.img", noise("a once more", 2_200_000))
		_, err := s.process.request(http.MethodPost, "/collections/"+docs+"/snapshot", object{})
		s.must(err)
		id = s.unfinished()[0].ID
		s.waitFor(id, "blank_tape", "")
		s.wantPage(part, "Job #"+strconv.FormatInt(id, 10)+" takes a new one.")
		s.insert(s.blank())
		s.wait(id, "done")
		s.wantPage(part, "The last snapshot is also on T003. The next snapshots do not need T002.", "What only T002 has comes back if it turns up.")
		for at, want := range map[time.Time]api.RestorePlan{
			taken[1].TakenAt: {Files: 2, Tapes: []api.RestoreTape{{ID: "T001"}}},
			taken[0].TakenAt: {Files: 1, Tapes: []api.RestoreTape{{ID: "T003"}}, OnNoTape: 1},
		} {
			params := object{"kind": "restore", "folders": []object{{"collection": docs, "path": s.nas.path("docs")}}, "as_of": at}
			if p := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", params); p.Files != want.Files || p.OnNoTape != want.OnNoTape || len(p.Tapes) != 1 || p.Tapes[0].ID != want.Tapes[0].ID {
				t.Errorf("the plan for %v is %+v, want %+v", at, p, want)
			}
		}
	})
}

// With two tapes for each chain, the second one gets only what the first one lacks, and a snapshot
// comes back from both.
func TestSnapshotsOnAChainOfTwoTapes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.write("docs/a.img", noise("a", 1_500_000))
		s.nas.write("docs/b.img", noise("b", 1_500_000))
		docs := s.collect("Docs", collection.Snapshot, "docs")
		s.setSnapshots(docs, object{"chain_tapes": 2})
		tapes := s.small(2)
		s.insert(tapes[0])
		var want []map[string]string
		take := func(name string, size int) int64 {
			s.nas.write(name, noise(name+strconv.Itoa(len(want)), size))
			want = append(want, s.nas.content("docs"))
			return s.snapshot(docs)
		}
		s.wait(take("docs/log", 1000), "done")
		id := take("docs/log", 2000)
		s.addsToOnlyCopy(id, "T001") // the first version of docs/log
		s.wait(id, "done")

		id = take("docs/c.img", 2_500_000)
		s.waitFor(id, "blank_tape", "")
		if taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots"); len(taken) != 2 {
			t.Errorf("before the second tape, there are %+v", taken)
		}
		s.insert(tapes[1])
		s.wait(id, "done")
		s.wantLog(id, "so the chain goes on on a new tape with the changes (2 of 2).")
		s.wantSnapshots(tapes[0], want[:2]...)
		s.must(os.Rename(s.nas.path("docs/a.img"), s.nas.path("docs/moved.img")))
		s.wait(take("docs/log", 3000), "done")
		s.must(os.Remove(s.nas.path("docs/b.img")))
		s.wait(take("docs/d.img", 100_000), "done")

		taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots") // the newest first
		if len(taken) != 5 {
			t.Fatalf("there are %d snapshots, want 5", len(taken))
		}
		for i, s := range taken[:3] {
			if s.Kind != "changes" || s.SizeBytes > 2_600_000 {
				t.Errorf("snapshot %d is %+v, which is more than the changes", 5-i, s)
			}
		}
		if got := s.volumes(docs); got != "closed open" {
			t.Errorf("the volumes are %s", got)
		}
		s.must(os.RemoveAll(s.nas.path("docs")))
		s.must(os.Mkdir(s.nas.path("docs"), 0o755))
		s.restoreAsOf(docs, "docs", taken[0].TakenAt, want[4], tapes[0]) // the second one is in the drive
		s.restoreAsOf(docs, "docs", taken[4].TakenAt, want[0])
	})
}

// With "everything", each snapshot writes all files again. The second one is the job that the
// schedule has added, before its time.
func TestSnapshotsOfEverything(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.projects("docs")
		docs := s.collect("Docs", collection.Snapshot, "docs")
		s.setSnapshots(docs, object{"mode": "full"})
		tp := s.blank()
		s.insert(tp)
		want := []map[string]string{s.nas.content("docs")}
		s.wait(s.snapshot(docs), "done")
		once := s.written(tp)
		s.must(os.Remove(s.nas.path("docs/app/src/empty.go")))
		want = append(want, s.nas.content("docs"))
		s.restart()
		next := s.scheduled(docs)
		if at, after := next.ScheduledAt.Local(), time.Now().AddDate(0, 2, 20); at.Before(after) || at.Hour() != 2 || !slices.Equal(next.Tapes, []string{"T001"}) {
			t.Errorf("the next snapshot is %+v", next)
		}
		if j := send[api.Job](s, http.MethodPost, "/api/v1/collections/"+docs+"/snapshot", nil); j.ID != next.ID {
			t.Errorf("“Snapshot now” is job %d, not the scheduled job %d", j.ID, next.ID)
		}
		s.addsToOnlyCopy(next.ID, "T001") // the file that was deleted
		s.wait(next.ID, "done")
		if again := s.scheduled(docs); again.ID == next.ID {
			t.Errorf("after the second snapshot, the next one is %+v", again)
		}
		s.wantSnapshots(tp, want...)
		if taken := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots"); len(taken) != 2 || taken[0].Kind != "full" || taken[0].Deleted != 1 || taken[0].Tape != "T001" {
			t.Errorf("the snapshots are %+v", taken)
		}
		if twice := s.written(tp); len(twice) != 2*len(once) {
			t.Errorf("the tape has %q, and after the first snapshot it had %q", twice, once)
		}
		s.checkTapes()
		s.checkDescribed()
	})
}
