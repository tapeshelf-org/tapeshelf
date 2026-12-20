package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// full writes a volume that is full after one job, and returns its tape, which stays in the drive.
func (s *scenario) full(d *drive) *fake.Tape { return s.fullOf(d, "PS5", "games") }

func (s *scenario) fullOf(d *drive, name, folder string) *fake.Tape {
	s.t.Helper()
	s.nas.games(folder, 3)
	games := s.collectSmall(name, collection.Archive, folder)
	s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000})
	s.scan()
	first := s.blank()
	d.insert(first)
	s.wait(s.archive(games), "done")
	return first
}

// Two drives copy a tape without the staging folder and without a change of tapes. The power fails in
// the middle. While the job needs the original, that stays in its drive, and afterwards both tapes
// come out.
func TestACopyFromDriveToDrive(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, env: []string{
		"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00", "TAPESHELF_EJECT_AFTER_MINUTES=30",
	}}
	play(t, with, func(t *testing.T, s *scenario) {
		old := s.drive
		first := s.full(old)
		next := s.connect("NEW", 5)
		next.adopt()

		plan := send[api.CopyPlan](s, http.MethodPost, "/api/v1/tapes/T001/copy?dry_run=true", nil)
		if !plan.TwoDrives || plan.Staging.NeededBytes != 0 || plan.ReadSeconds != 0 {
			t.Errorf("the plan is %+v", plan)
		}
		direct := func(when string) {
			t.Helper()
			page, err := s.process.request(http.MethodGet, routes.TapeCopy("T001"), nil)
			s.must(err)
			if html := string(page); !strings.Contains(html, copy.CopyStagingDirect) || strings.Contains(html, copy.CopyStagingKept) {
				t.Errorf("%s, the page with the plan does not say that nothing goes through the staging folder", when)
			}
		}
		direct("before the copy")
		s.told.Take()
		id := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/copy", nil).ID
		direct("with the job")
		s.pass(time.Hour)
		if told := s.told.Take(); len(told) != 1 || told[0].Title != "Insert a blank LTO-5 tape" || !strings.Contains(told[0].Text, next.id) {
			t.Errorf("the messages are %+v", told)
		}
		j := s.job(id)
		if j.State != job.Waiting || j.SecondDrive != "" || j.Wait.Reason != job.ReasonBlankTape || j.Wait.Drive != next.id ||
			j.Wait.Also != nil { // the original is inside
			t.Fatalf("the job does not ask for the blank tape:\n%s\n%+v", describeJob(j), j.Wait)
		}

		made := s.blank()
		next.PowerOffAtSync(2, fake.BeforeIndex)
		next.insert(made)
		s.awaitPowerCut()
		if j := s.waitUntil(id, "the question", func(j api.Job) bool { return j.Problem != nil }); j.State.Finished() {
			t.Fatal(describeJob(j))
		}
		s.answer(s.problem(id, problem.PowerCut), problem.Continue)
		s.waitUntil(id, "both drives", func(j api.Job) bool {
			return j.State == job.Running && j.Drive == next.id && j.SecondDrive == old.id
		})
		s.wait(id, "done")
		for _, step := range s.job(id).Steps {
			if step.Name == job.StepRead {
				t.Error("the job has read the original into the staging folder")
			}
		}
		s.wantEmptyStaging()
		s.pass(40 * time.Minute)
		s.wantDrives("after the copy", "DRIVE1 idle all", "NEW idle all")
		for _, tp := range []*fake.Tape{first, made} {
			if !tp.State().Ejected {
				t.Errorf("%s is still in its drive", tp.ID())
			}
		}
		s.wantIdentical(first, made, "T101", 2)
		s.checkTapes()
	})
}

// The drive that reads breaks in the middle. Somebody brings its tape to the other one, and the rest
// goes through the staging folder.
func TestADriveBreaksDuringACopy(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		old := s.drive
		first := s.full(old)
		next := s.connect("NEW", 5)
		next.adopt()
		made := s.blank()
		next.insert(made)
		id := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/copy", nil).ID
		s.wait(id, "write")
		old.breaks()
		s.waitFor(id, "drive", "")
		if j := s.job(id); j.Wait.Drive != old.id {
			t.Errorf("it waits for the drive %s", j.Wait.Drive)
		}
		s.pass(10 * time.Minute)
		s.must(old.PullOut())
		next.insert2(first)
		s.waitFor(id, "tape", "T101")
		next.insert2(made)
		s.wait(id, "done")
		s.wantEmptyStaging()
		s.wantIdentical(first, made, "T101", 2)
		s.checkTapes()
	})
}

// Both drives still have the tapes of the copy before when the next one needs two others. Nobody has
// made a mistake, in neither of the drives.
func TestTheTapesOfTheCopyBefore(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		old := s.drive
		first := s.full(old)
		next := s.connect("NEW", 5)
		next.adopt()
		s.fullOf(next, "PS4", "ps4")
		copyOf := func(number string) int64 {
			return send[api.Job](s, http.MethodPost, "/api/v1/tapes/"+number+"/copy", nil).ID
		}
		id := copyOf("T002")
		s.waitFor(id, "blank_tape", "Insert a blank LTO-5 tape")
		s.blamesNobody("the first copy", id, "T001")
		old.insert(s.blank())
		s.wait(id, "done")

		id = copyOf("T001")
		j := s.waitUntil(id, "both tapes", func(j api.Job) bool { return j.Wait != nil && j.Wait.Also != nil })
		s.blamesNobody("the second copy", id, map[string]string{old.id: "T102", next.id: "T002"}[j.Wait.Drive])
		made := s.blank()
		drives := map[string]*drive{old.id: old, next.id: next}
		drives[j.Wait.Drive].insert(made)
		drives[j.Wait.Also.Drive].insert2(first)
		s.wait(id, "done")
		s.wantIdentical(first, made, "T101", 2)
	})
}
