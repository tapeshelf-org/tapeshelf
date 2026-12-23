package e2e

import (
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
)

// The patterns of names that are always left out change only what the catalog counts as a
// part of a collection. Nothing on the NAS or on a tape changes, and nothing of a tape is
// lost: a restore still brings back what the patterns leave out, and without the patterns,
// everything is there again with nothing to write.
func TestPatternsChangeNothingOnTheNASOrOnATape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slug := s.games()
		// The bin of the share is archived, as before the list had the system folders.
		list := send[struct{ Patterns []string }](s, http.MethodGet, "/api/v1/storage/exclusions", nil).Patterns
		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{}})
		s.nas.write("games/Game 01 (Europe)/@Recycle/deleted.bin", []byte("deleted by somebody, and on a tape"))
		s.scan()
		tp := s.blank()
		s.insert(tp)
		s.wait(s.archive(slug), "done")
		s.wantArchived(slug)
		nas, untouched := s.nas.content("games"), s.untouched(tp)
		folder := s.nas.path("games/Game 01 (Europe)")
		plan := func() api.RestorePlan {
			t.Helper()
			return send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true",
				object{"kind": "restore", "folders": []object{{"collection": slug, "path": folder}}, "to": s.nas.path("back")})
		}
		before := plan()
		same := func(when string) {
			t.Helper()
			if now := s.nas.content("games"); !maps.Equal(now, nas) {
				t.Errorf("%s, the NAS has changed", when)
			}
			untouched()
			s.checkTapes()
			s.wantWaiting(slug, 0)
			if p := plan(); p.Files != before.Files || p.Bytes != before.Bytes || len(p.Tapes) != 1 || p.Tapes[0].ID != "T001" {
				t.Errorf("%s, a restore would bring back %+v, want %+v", when, p, before)
			}
		}

		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": list})
		s.scan()
		same("with the list of a new catalog")
		if c := s.collection(slug); c.Stats.Files != int64(len(nas))-1 {
			t.Errorf("the collection has %d files, want all %d except the one in the bin", c.Stats.Files, len(nas))
		}

		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{"media/", "*.iso", "@Recycle/"}})
		s.scan()
		same("with the patterns")
		if c := s.collection(slug); c.Stats.Files != 2 { // the empty .nomedia of each game
			t.Errorf("the collection has %d files, want only those that the patterns do not match", c.Stats.Files)
		}

		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{}})
		s.scan()
		same("without them")
		if c := s.collection(slug); c.Stats.Files != int64(len(nas)) {
			t.Errorf("the collection has %d files, want %d", c.Stats.Files, len(nas))
		}
	})
}

// A tape has files from a folder with the snapshots of a NAS. Then the folder is left out,
// and no scan looks into it any more. The files leave the collection, but they are never
// deleted or missing, also when the NAS has removed the snapshots, and they can come back
// from the tape. Without the pattern, they belong to the collection again.
func TestSnapshotsOfTheNASAreLeftOutAfterATapeHasThem(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const folder = "games/@Recently-Snapshot"
		slug := s.games()
		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{}})
		s.nas.write(folder+"/daily.1/save.bin", []byte("as it was yesterday"))
		s.nas.write(folder+"/daily.2/save.bin", []byte("as it was the day before"))
		s.scan()
		s.insert(s.blank())
		s.wait(s.archive(slug), "done")
		s.wantArchived(slug)
		whole, snapshots := s.nas.content("games"), s.nas.content(folder)

		// status wants every file of the snapshots with one, and nothing deleted or to write.
		status := func(when, want string, files int) {
			t.Helper()
			found := 0
			for _, f := range get[struct{ Items []api.File }](s, "/api/v1/search?include_deleted=true&q=save.bin").Items {
				if found++; string(f.NASStatus) != want || len(f.Versions) != 1 || len(f.Versions[0].Locations) != 1 {
					t.Errorf("%s, %s is %q, want %q, with one version on one tape: %+v", when, f.Path, f.NASStatus, want, f.Versions)
				}
			}
			if found != len(snapshots) {
				t.Errorf("%s, the catalog has %d files of the snapshots, want %d", when, found, len(snapshots))
			}
			if c := s.collection(slug); c.Stats.Files != int64(files) {
				t.Errorf("%s, the collection has %d files, want %d", when, c.Stats.Files, files)
			}
			if c := get[api.Changes](s, "/api/v1/changes"); c.Deleted.Files+c.Moved.Files+c.NewOrChanged.Files != 0 {
				t.Errorf("%s, something has changed: %+v", when, c.ChangeAmounts)
			}
			s.wantWaiting(slug, 0)
		}
		rest := len(whole) - len(snapshots)
		status("before", "present", len(whole))

		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{"@Recently-Snapshot/"}})
		s.scan()
		status("with the pattern", "left", rest)
		s.must(os.RemoveAll(s.nas.path(folder)))
		s.scan()
		status("without the folder on the NAS", "left", rest)

		s.restore(object{"kind": "restore", "folders": []object{{"collection": slug, "path": s.nas.path("games")}}, "to": s.nas.path("back")})
		back := map[string]string{}
		for name, content := range s.nas.content("back") {
			back[strings.TrimPrefix(name, "back/")] = content
		}
		if !maps.Equal(back, whole) {
			t.Errorf("%d files have come back, want %d as they were", len(back), len(whole))
		}

		for name, content := range snapshots {
			s.nas.write(name, []byte(content))
		}
		s.must(os.RemoveAll(s.nas.path("back")))
		send[object](s, http.MethodPut, "/api/v1/storage/exclusions", object{"patterns": []string{}})
		s.scan()
		status("back again", "present", len(whole))
	})
}
