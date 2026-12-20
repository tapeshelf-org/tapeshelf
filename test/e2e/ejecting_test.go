package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
)

// A tape comes out by itself when no job has needed it for half an hour, and one message says
// so. A restart begins that time anew, because nobody knows what happened meanwhile.
func TestATapeThatNoJobNeeds(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, env: []string{
		"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00", "TAPESHELF_EJECT_AFTER_MINUTES=30",
	}}
	play(t, with, func(t *testing.T, s *scenario) {
		loaded := func() *api.LoadedTape {
			t.Helper()
			return get[api.Drive](s, "/api/v1/drives/"+s.drive.id).Loaded
		}
		comesOut := func(when string, in time.Duration) {
			t.Helper()
			l := loaded()
			if l == nil || l.EjectsAt == nil || (time.Until(*l.EjectsAt)-in).Abs() > time.Minute {
				t.Fatalf("%s: the drive has %+v, want a tape that comes out in %v", when, l, in)
			}
		}
		s.nas.games("games", 2)
		games := s.collect("Games", collection.Archive, "games")
		s.scan()
		job := s.archive(games)
		s.insert(s.blank())
		s.waitUntil(job, "the files", func(j api.Job) bool { return j.Progress != nil && j.Progress.DoneBytes > 0 })
		if l := loaded(); l != nil && l.EjectsAt != nil {
			t.Errorf("during the job, the tape comes out at %v", l.EjectsAt)
		}
		overview, err := s.process.request(http.MethodGet, "/", nil)
		if s.must(err); !strings.Contains(string(overview), "s ejected; stick on label T001") {
			t.Error("the first day does not say that the tape comes out")
		}
		s.wait(job, "done")
		s.pass(5 * time.Second)
		comesOut("after the job", 30*time.Minute)

		s.pass(20 * time.Minute)
		s.restart()
		s.pass(15 * time.Second)
		comesOut("after the restart", 30*time.Minute)
		s.told.Take()

		s.pass(29 * time.Minute)
		s.wantTold("one minute before")
		s.pass(2 * time.Minute)
		if l := loaded(); l != nil {
			t.Fatalf("after half an hour, the drive has %+v", l)
		}
		if m := s.wantTold("the tape is out", "T001 is out of the drive")[0]; !strings.Contains(m.Text, "Put it into the case marked T001.") {
			t.Errorf("%+v", m)
		}
		s.restart()
		s.pass(10 * time.Minute)
		s.wantTold("it stays out")
	})
}
