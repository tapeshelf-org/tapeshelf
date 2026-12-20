package e2e

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
)

// updates runs a scan and returns the collections of which the stream of events has sent a new
// state until the scan was done, and that scan.
func (s *scenario) updates() (changed []api.Collection, scan api.ScanStatus) {
	s.t.Helper()
	first := true
	s.must(s.watch("/api/v1/scan", []string{"collection.updated", "scan.done"}, func(content []byte) (done bool, err error) {
		if first {
			first = false
			send[api.ScanStatus](s, http.MethodPost, "/api/v1/scan", object{})
			return false, nil
		}
		c, err := decode[api.Collection](content)
		if err == nil && c.ID != "" {
			changed = append(changed, c)
			return false, nil
		}
		scan, err = decode[api.ScanStatus](content)
		return true, err
	}))
	return changed, scan
}

// Whoever follows the events learns what a scan has found: the new numbers of each collection
// that has changed, once, and the folders that it could not judge. These have no number, so they
// open no problem, and the user is told all the same.
func TestAScanTellsWhatItHasFound(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
	play(t, with, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		s.nas.games("music", 1)
		games := s.collect("Games", collection.Archive, "games")
		s.collect("Music", collection.Archive, "music")
		s.scan()
		ids := func(all []api.Collection) (ids []string) {
			for _, c := range all {
				ids = append(ids, c.ID)
			}
			return ids
		}
		if changed, _ := s.updates(); len(changed) != 0 {
			t.Errorf("nothing has changed, and there are events about %v", ids(changed))
		}

		before := s.collection(games).Stats
		for _, name := range []string{"a", "b", "c"} {
			s.nas.write("games/New game/"+name, noise(name, 50_000))
		}
		changed, _ := s.updates()
		if !slices.Equal(ids(changed), []string{games}) || changed[0].Stats.Files != before.Files+3 || changed[0].Stats.WaitingBytes != before.WaitingBytes+150_000 {
			t.Errorf("after a scan with three new files, the events say %+v, and before it was %+v", changed, before)
		}

		// From one collection to the other: both are another one now.
		s.nas.write("music/New game/d", noise("d", 50_000))
		s.scan()
		s.must(os.Rename(s.nas.path("music/New game"), s.nas.path("games/Newer game")))
		changed, _ = s.updates()
		got := ids(changed)
		if slices.Sort(got); !slices.Equal(got, []string{"games", "music"}) {
			t.Errorf("after a move, there are events about %v", got)
		}
		s.wantTold("so far")

		s.unmount("games")
		changed, scan := s.updates()
		if len(changed) != 0 || len(scan.Problems) != 1 || !strings.HasSuffix(scan.Problems[0].Path, "/games") {
			t.Errorf("without the share, there are events about %v, and the scan says %+v", ids(changed), scan.Problems)
		}
		s.pass(5 * time.Second)
		if m := s.wantTold("the share is gone", copy.ProblemEmpty)[0]; !strings.Contains(m.Text, "games") {
			t.Errorf("%+v", m)
		}
	})
}
