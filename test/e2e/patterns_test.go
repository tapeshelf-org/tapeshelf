package e2e

import (
	"maps"
	"net/http"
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
