package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// check asks a drive to check tapes, or all that are left.
func (d *drive) check(tapes ...string) int64 {
	d.s.t.Helper()
	return send[api.Job](d.s, http.MethodPost, "/api/v1/drives/"+d.id+"/check", object{"tapes": tapes}).ID
}

// wantChecked compares what the API says about the checks of a drive: "T001 20/0, left T002".
func (d *drive) wantChecked(when, want string) {
	d.s.t.Helper()
	c := get[api.Drive](d.s, "/api/v1/drives/"+d.id).Check
	got := "nothing"
	if c != nil {
		got = ""
		for _, one := range c.Checked {
			got += fmt.Sprintf("%s %d/%d, ", one.Tape, one.Files, one.Unreadable)
			if one.Readable != (one.Files > 0 && one.Unreadable == 0) {
				d.s.t.Errorf("%s: %+v", when, one)
			}
		}
		got += strings.TrimSpace("left " + strings.Join(c.Left, " "))
	}
	if got != want {
		d.s.t.Errorf("%s: %s, want %s", when, got, want)
	}
}

// wantEmpty checks that the drive has ejected its tape.
func (d *drive) wantEmpty(when string) {
	d.s.t.Helper()
	if in := get[api.Drive](d.s, "/api/v1/drives/"+d.id).Loaded; in != nil {
		d.s.t.Errorf("%s: %s still has %+v", when, d.id, in)
	}
}

// A new drive gets three old tapes, over several days and in no order. It cannot read one of them,
// and the old drive can, so nothing happens to that tape.
func TestCanTheNewDriveReadTheOldTapes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		var tapes []*fake.Tape
		var slugs []string
		for _, name := range []string{"one", "two", "three", "four"} {
			s.nas.games(name, 2)
			slugs = append(slugs, s.collectSmall(name, collection.Archive, name))
		}
		s.scan()
		for _, slug := range slugs {
			tp := s.blank()
			s.drive.insert2(tp)
			s.wait(s.archive(slug), "done")
			tapes = append(tapes, tp)
		}
		s.drive.eject()
		s.must(s.drive.TakeOut())

		next := s.connect("NEW", 6)
		s.refused("conflict", "/api/v1/drives/NEW/check", nil)
		next.adopt()
		next.wantChecked("before", "nothing")

		// Two of them, the second one first. In between, another job gets the drive.
		id := next.check("T001", "T002")
		if j := s.waitFor(id, "tape", "Insert any of these tapes: T001, T002."); j.TapeCount != 2 {
			t.Errorf("the job asks:\n%s", describeJob(j))
		}
		// The tape that it asks for first, or reads, is the one that the job names.
		at := func(j api.Job, index int, tapes ...string) {
			t.Helper()
			if !slices.Equal(j.Tapes, tapes) || j.TapeIndex != index || j.TapeCount != len(tapes) {
				t.Errorf("tape %d of %d of %v, want %d of %v", j.TapeIndex, j.TapeCount, j.Tapes, index, tapes)
			}
		}
		same := s.untouched(tapes[1])
		next.insert(tapes[1])
		j := s.waitFor(id, "tape", "T002 is done. Insert T001.")
		at(j, 2, "T002", "T001")
		next.wantEmpty("after T002")
		same()
		next.wantChecked("after one tape", "T002 20/0, left T001 T003 T004")
		next.insert2(tapes[2])
		s.ranOn("another job in between", send[api.Job](s, http.MethodPost, "/api/v1/tapes/T003/check", nil).ID, next)
		if j = s.job(id); j.State != job.Waiting {
			t.Errorf("the check after that:\n%s", describeJob(j))
		}
		s.tell(id, "cancel")
		s.wait(id, "cancelled")
		next.eject()

		// Later somebody goes on with the rest, and the power fails on the way.
		files, err := tapes[0].Files()
		s.must(err)
		for _, f := range files {
			if f.Size > 0 && !ontape.Own(f.Path) {
				s.must(tapes[0].MakeUnreadable(f.Path, 0))
			}
		}
		id = next.check()
		if j := s.waitFor(id, "tape", "Insert any of these tapes: T001, T003, T004."); !slices.Equal(j.Tapes, []string{"T001", "T003", "T004"}) {
			t.Errorf("the rest:\n%s", describeJob(j))
		}
		next.insert2(tapes[0])
		s.waitFor(id, "tape", "T001 is done.")
		next.wantChecked("after the bad tape", "T002 20/0, T001 3/3, left T003 T004")
		s.cutPower()
		s.must(tapes[3].FailMounts())
		next.insert2(tapes[3])
		at(s.waitFor(id, "tape", "T004 is done. Insert T003."), 3, "T001", "T004", "T003")
		next.wantEmpty("after T004")
		next.insert2(tapes[2])
		j = s.wait(id, "done")
		at(j, 3, "T001", "T004", "T003")
		next.wantEmpty("after the last tape")
		if text := steps(j); !strings.Contains(text, "This drive cannot read T001, T004 well.") {
			t.Errorf("the job says %s", text)
		}
		s.wantPage("/jobs", "This drive cannot read T001, T004 well.", "✕ not all readable")
		next.wantChecked("at the end", "T002 20/0, T001 3/3, T004 0/0, T003 20/0, left")
		for _, one := range get[[]api.Tape](s, "/api/v1/tapes") {
			if one.State == "check_due" || one.State == "damaged" {
				t.Errorf("%s is %s", one.ID, one.State)
			}
		}
		s.refused("conflict", "/api/v1/drives/NEW/check", nil)

		// After a cleaning, the bad one is tried again.
		s.must(tapes[0].ClearFaults())
		id = next.check("T001")
		s.waitFor(id, "tape", "Insert T001.")
		next.insert2(tapes[0])
		s.wait(id, "done")
		next.wantChecked("once more", "T002 20/0, T004 0/0, T003 20/0, T001 20/0, left")
	})
}
