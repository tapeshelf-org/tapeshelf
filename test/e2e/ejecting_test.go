package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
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

// The job for the second chain of snapshots waits for its tape, which can take weeks. It does not
// need the tape of the first chain, so that one comes out by itself, if that is switched on.
// Otherwise it stays in for the next snapshot.
func TestSecondChainAndATapeThatNoJobNeeds(t *testing.T) {
	t.Parallel()
	for minutes, want := range map[string]struct {
		in        string // the tape of the first chain after two hours
		one, both []string
	}{
		"0":  {in: "T001", both: []string{"Insert a blank LTO-5 tape"}},
		"30": {one: []string{"T001 is out of the drive"}, both: []string{"Insert a blank LTO-5 tape"}},
	} {
		with := setup{told: &notifytest.Recorder{}, env: []string{
			"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00", "TAPESHELF_EJECT_AFTER_MINUTES=" + minutes,
		}}
		t.Run("after "+minutes, func(t *testing.T) {
			play(t, with, func(t *testing.T, s *scenario) {
				inside := func() string {
					if l := get[api.Drive](s, "/api/v1/drives/"+s.drive.id).Loaded; l != nil {
						return l.Tape
					}
					return ""
				}
				own := func(m notifytest.Message, number string) {
					t.Helper()
					if !strings.Contains(m.Text, "Put it into the case marked "+number+".") {
						t.Errorf("the message is %+v", m)
					}
				}
				s.nas.write("docs/plan.txt", noise("plan", 30_000))
				docs := s.keepTwo("Docs", "docs")
				tapes := []*fake.Tape{s.blank(), s.blank()}
				s.insert(tapes[0])
				s.wait(s.snapshot(docs), "done")
				id := s.second(docs).ID
				s.waitFor(id, "blank_tape", "This job has not ejected T001, because the next snapshot may go there too. It needs a blank LTO-5 tape.")
				s.pass(2 * time.Hour)
				if got := inside(); got != want.in {
					t.Errorf("two hours after the snapshot, the drive has %q, want %q", got, want.in)
				}
				for _, m := range s.wantTold("two hours after the snapshot", want.one...) {
					own(m, "T001")
				}
				s.wantPage("/jobs", "It needs a blank LTO-5 tape.")
				s.wantPage("/jobs/2/insert-tape", "T101", "so that no other job has to wait for it")
				s.pass(10 * time.Hour)
				s.wantTold("in the morning", want.both...)

				// Somebody comes with the second tape. Nothing in the drive is in the way if the
				// first one is out.
				if want.in != "" {
					s.drive.eject()
				}
				s.insert(tapes[1])
				s.wait(id, "done")
				s.pass(2 * time.Hour)
				left := ""
				if want.in != "" {
					left = "T101"
				}
				if got := inside(); got != left {
					t.Errorf("after the second chain, the drive has %q, want %q", got, left)
				}
				over := append([]string{"Finished: Docs: snapshot → Vol. 1, copy 2"}, slices.Repeat([]string{"T101 is out of the drive"}, len(want.one))...)
				for _, m := range s.wantTold("after the second chain", over...)[1:] {
					if own(m, "T101"); !strings.Contains(m.Text, "Office") {
						t.Errorf("the message is %+v", m)
					}
				}

				// The next snapshot asks for the first tape again, and the job after it for the second.
				s.nas.write("docs/plan.txt", noise("another plan", 30_000))
				next := s.snapshot(docs)
				s.waitFor(next, "tape", "T001")
				s.swap(tapes[0])
				s.wait(next, "done")
				s.waitFor(s.second(docs).ID, "tape", "It needs the tape T101.")
				s.pass(2 * time.Hour)
				if got := inside(); got != want.in {
					t.Errorf("two hours after the next snapshot, the drive has %q, want %q", got, want.in)
				}
				s.swap(tapes[1])
				s.wait(s.unfinished()[0].ID, "done")
				s.checkTapes()
			})
		})
	}
}
