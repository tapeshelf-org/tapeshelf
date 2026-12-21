package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// backups returns the names of the backups of the catalog in the backup folder, in order.
func (s *scenario) backups() []string {
	s.t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.process.dir, "backup"))
	s.must(err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A backup of the catalog follows every tape that a job has finished: one that a write job has
// written, and one that was made in the place of a lost tape, as copies are. Neither waits for
// the night.
func TestABackupAfterEveryTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		// The backup that comes some minutes after every start is over, and the next one by
		// itself is at 04:00. So any other backup before that is one for a tape.
		s.pass(6 * time.Minute)
		before := s.backups()
		if len(before) != 1 {
			t.Fatalf("after the start, the backups are %q", before)
		}
		night := time.Date(2000, 1, 1, 4, 0, 0, 0, time.Local)
		// wantOneMore checks that a job has made one more backup.
		wantOneMore := func(job int64, what string) {
			t.Helper()
			ended := s.wait(job, "done").FinishedAt
			s.pass(time.Minute)
			now := s.backups()
			if len(now) != len(before)+1 || !slices.Equal(now[:len(before)], before) {
				t.Errorf("after %s, the backups are %q, and they were %q", what, now, before)
			}
			if ended == nil || !time.Now().Before(night) {
				t.Errorf("%s has ended at %v, and the time is %v, so the backup can be the one of the night", what, ended, time.Now())
			}
			before = now
		}

		s.nas.games("games", 2)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		s.insert(s.blank())
		wantOneMore(s.archive(games), "a write job")
		s.wantArchived(games)

		s.drive.eject()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": library.Lost})
		rebuild := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil)
		s.insert(s.blank())
		wantOneMore(rebuild.ID, "a rebuild")
		s.wantArchived(games)
	})
}
