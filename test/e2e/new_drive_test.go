package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// wantDrives compares the drives in any order, such as "DRIVE1 gone all".
func (s *scenario) wantDrives(when string, want ...string) {
	s.t.Helper()
	var got []string
	for _, d := range get[[]api.Drive](s, "/api/v1/drives") {
		got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s", d.ID, d.State, d.Role)))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.t.Errorf("%s: the drives are %q, want %q", when, got, want)
	}
}

// A drive breaks while it writes, and another one takes over with one click. Nobody types
// anything, and nothing is written twice to a tape that counts.
func TestAnotherDriveTakesOver(t *testing.T) {
	t.Parallel()
	for _, g := range []tape.Generation{5, 7} {
		t.Run(g.Printed(), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 3)
				games := s.collectSmall("PS5", "archive", "games")
				s.scan()
				first := s.blank()
				s.insert(first)
				id := s.archive(games)
				s.wait(id, "write")
				s.pass(time.Second)
				old := s.drive
				old.breaks()
				next := s.connect("NEW", g)
				fresh := s.tape(fake.TapeOptions{Generation: g})
				next.insert(fresh)
				same := s.untouched(fresh)
				s.pass(time.Hour)
				s.wantDrives("before anybody has chosen", "DRIVE1 gone all", "NEW new")
				if j := s.job(id); j.State != "waiting" || j.Wait.Reason != "drive" || j.Drive != old.id {
					t.Errorf("a broken drive:\n%s", describeJob(j))
				}
				s.refused("conflict", "/api/v1/drives/NEW/test", nil)
				same()

				page, err := s.process.request(http.MethodGet, "/settings/drives", nil)
				s.must(err)
				for _, says := range []string{"Use this drive instead", map[tape.Generation]string{5: "It can read and write T001.", 7: "No more files go on T001, which will be closed for good."}[g]} {
					if !strings.Contains(string(page), says) {
						t.Errorf("the page does not say %q", says)
					}
				}
				_, err = s.process.request(http.MethodPost, "/drives/NEW/adopt?mode=replace", nil)
				s.must(err)
				s.wantDrives("after the click", "DRIVE1 gone", "NEW busy all")
				on := "T002"
				if g == 5 {
					// The right tape is the one in the old drive.
					on = "T001"
					s.waitFor(id, "tape", "T001")
					same()
					s.must(old.PullOut())
					next.eject()
					s.must(next.TakeOut())
					next.insert(first)
				}
				if j := s.wait(id, "done"); j.Drive != "NEW" || !slices.Contains(j.Tapes, on) {
					t.Errorf("it is done:\n%s", describeJob(j))
				}
				s.drive = next
				s.wantArchived(games)
				for _, one := range get[[]api.Tape](s, "/api/v1/tapes") {
					if (one.State == "full") != (one.ID == "T001" && g == 7) {
						t.Errorf("%s is %s", one.ID, one.State)
					}
				}

				// The old one is repaired, also over a restart.
				old.PowerOn()
				s.pass(time.Minute)
				s.restart()
				s.pass(time.Minute)
				s.wantDrives("the old one is back", "DRIVE1 new", "NEW idle all")
				s.nas.games("games", 4)
				s.scan()
				if j := s.wait(s.archive(games), "done"); j.Drive != "NEW" {
					t.Errorf("the next job ran on %s", j.Drive)
				}
				send[api.Drive](s, http.MethodPost, "/api/v1/drives/DRIVE1/adopt", object{"mode": "replace"})
				s.wantDrives("the old one again", "DRIVE1 idle all", "NEW new")
				if j := s.wait(old.test(), "waiting"); j.Drive != old.id {
					t.Errorf("the test of the old drive: %+v", j)
				}
			})
		})
	}
}

// An LTO-8 drive takes the place of an LTO-5 one, which cannot read the open tape. That stays open,
// and when the old drive gets the jobs again, it adds to it as before.
func TestTheOldDriveIsChosenAgain(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", "archive", "games")
		s.scan()
		old, first := s.drive, s.blank()
		old.insert(first)
		s.wait(s.archive(games), "done")
		number := s.numberOf(first)

		s.connect("NEW", 8)
		send[api.Drive](s, http.MethodPost, "/api/v1/drives/NEW/adopt", object{"mode": "replace"})
		s.wantDrives("with the new drive", "DRIVE1 new", "NEW idle all")
		if got := s.volumes(games); got != "open" {
			t.Errorf("with the new drive, the volumes are %s", got)
		}

		send[api.Drive](s, http.MethodPost, "/api/v1/drives/DRIVE1/adopt", object{"mode": "replace"})
		s.wantDrives("with the old drive again", "DRIVE1 idle all", "NEW new")
		s.nas.games("games", 2)
		s.scan()
		if j := s.wait(s.archive(games), "done"); j.Drive != old.id || !slices.Equal(j.Tapes, []string{number}) {
			t.Errorf("the next job:\n%s", describeJob(j))
		}
		if got := s.volumes(games); got != "open" {
			t.Errorf("the volumes are %s", got)
		}
		s.wantArchived(games)
	})
}
