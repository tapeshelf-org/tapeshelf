package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// blames are the words about a tape that somebody has inserted by mistake.
var blames = []string{"was in the drive", "in the drive was", "wrong", "and not T", "nothing was written", "not blank", "counts on it"}

// blamesNobody checks that a job asks for its tape as if the drive were empty.
func (s *scenario) blamesNobody(what string, id int64, out string) {
	s.t.Helper()
	j := s.job(id)
	if j.Wait == nil || j.Wait.WrongTape != "" || j.Wait.WrongNumber != "" || j.Wait.OutNumber != out {
		s.t.Errorf("%s: the job waits for %+v, want it to have ejected %q without calling it wrong", what, j.Wait, out)
	}
	said := steps(j)
	for _, l := range get[[]api.JobLogLine](s, jobPath(id)+"/log") {
		said += l.Text + "\n"
	}
	s.blamesNobodyIn(what + ": " + said)
	page, err := s.process.request(http.MethodGet, routes.JobInsertTape(id), nil)
	s.must(err)
	if html := string(page); strings.Contains(html, "not the right tape") || j.Wait.Reason != "cleaning" && !strings.Contains(html, "is out of the drive.") {
		s.t.Errorf("%s: the page Insert tape does not say that %s is out of the drive, as it should be", what, out)
	}
}

func (s *scenario) blamesNobodyIn(text string) {
	s.t.Helper()
	for _, word := range blames {
		if strings.Contains(strings.ToLower(text), strings.ToLower(word)) {
			s.t.Errorf("%q is in the text:\n%s", word, text)
		}
	}
}

// The tape of the job before is still in the drive when the next job needs another one, whatever
// the two jobs do, and also if tapeshelf or the house was off in between. Nobody has made a mistake
// then. Whoever inserts the same tape once more has.
func TestTheTapeOfTheJobBeforeIsNoWrongOne(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		first := s.blank()
		s.insert(first)
		s.wait(s.archive(games), "done")

		s.nas.photos("photos", 2)
		photos := s.collectSmall("Photos", collection.Photos, "photos")
		s.scan()
		write := s.archive(photos)
		s.waitFor(write, "blank_tape", "Insert a blank LTO-5 tape")
		s.blamesNobody("another collection begins a tape", write, "T001")
		second := s.blank()
		s.insert(second)
		s.wait(write, "done")

		s.nas.games("games", 3)
		s.scan()
		to := s.nas.path("back")
		post := func(path string, body any) func() int64 {
			return func() int64 { return send[api.Job](s, http.MethodPost, path, body).ID }
		}
		for _, tt := range []struct {
			name      string
			before    func()
			add       func() int64
			reason    string
			wantsT001 bool
		}{
			{"a check", func() {}, post("/api/v1/tapes/T001/check", nil), "tape", true},
			{"a check after a restart", s.restart, post("/api/v1/tapes/T001/check", nil), "tape", true},
			{"a check after a power cut", s.cutPower, post("/api/v1/tapes/T001/check", nil), "tape", true},
			{"a restore", func() {}, func() int64 {
				return s.queue("restore", object{"folders": []object{{"collection": games, "path": s.nas.path("games")}}, "to": to})
			}, "tape", true},
			{"a check of the drive", func() {}, post("/api/v1/drives/"+s.drive.id+"/check", object{"tapes": []string{"T001"}}), "tape", true},
			{"the cleaning", func() {}, post("/api/v1/drives/"+s.drive.id+"/clean", nil), "cleaning", false},
			{"more for a tape", func() {}, func() int64 { return s.archive(games) }, "tape", true},
			{"a snapshot", func() {}, func() int64 { // it begins by itself
				s.nas.projects("docs")
				s.collect("Docs", collection.Snapshot, "docs")
				s.scan()
				return s.unfinished()[0].ID
			}, "blank_tape", false},
		} {
			// T002 has had a job, and is in the drive.
			if second.State().Ejected {
				s.insert(second)
			}
			s.wait(send[api.Job](s, http.MethodPost, "/api/v1/tapes/T002/check", nil).ID, "done")
			tt.before()
			s.pass(time.Minute)
			id := tt.add()
			s.waitFor(id, tt.reason, "Insert ")
			s.blamesNobody(tt.name, id, "T002")
			// These two take only what they wait for, and leave everything else alone.
			if tt.name != "the cleaning" && tt.name != "a check of the drive" {
				check := s.untouched(second)
				s.insert(second)
				j := s.waitUntil(id, "the tape that somebody has inserted by mistake", func(j api.Job) bool {
					return j.State == "waiting" && j.Wait.WrongNumber == "T002"
				})
				// It stays in the drive until somebody presses "Eject now".
				if !strings.Contains(steps(j), "It was left in the drive, and nothing was written to it.") || j.Wait.OutNumber != "" || second.State().Ejected {
					t.Errorf("%s: after the mistake, the job is\n%s%+v", tt.name, describeJob(j), j.Wait)
				}
				check()
			}
			if tt.wantsT001 {
				if !second.State().Ejected {
					s.drive.eject()
				}
				s.insert(first)
				s.wait(id, "done")
				s.insertAgain(second)
				continue
			}
			s.tell(id, "cancel")
			s.waitUntil(id, "cancelled", func(j api.Job) bool { return j.State == "cancelled" })
		}
	})
}

// insertAgain puts a tape into the drive, also if another one is there.
func (s *scenario) insertAgain(t *fake.Tape) {
	s.t.Helper()
	s.drive.eject()
	s.insert(t)
	s.pass(time.Minute)
}
