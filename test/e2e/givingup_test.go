package e2e

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Somebody says on the page Tapes that nobody needs an old tape. Meanwhile a file has turned out to be only on it, so
// the first answer is refused. After the second one, the cartridge is a blank tape for the next job.
func TestNobodyNeedsAnOldTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const (
			only     = "games/Game 01 (Europe)/disc.iso"
			button   = "Nobody needs it"
			question = "tapes-question-T001"
		)
		s.nas.games("games", 2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		old := s.first(games)
		s.drive.eject()
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 1})
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": library.Lost})
		rebuild := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil).ID
		made := s.blank()
		s.insert(made)
		s.wait(rebuild, "done")
		s.want("after the rebuild", s.states(), "T001 lto5 replaced", "T002 lto5 full")

		page := routes.TapesWith(routes.TapesView{Tape: "T001"})
		s.wantPage(page, "T002 has taken the place of this tape.", button)
		s.wantPage(routes.Fragment(question), "Without T001, you still have everything that is on it", "you type ERASE", "Nothing can undo this.")
		answer := func(missing, status int, says string) {
			t.Helper()
			version := get[api.Tape](s, "/api/v1/tapes/T001").Version
			s.press("POST", routes.TapeGiveUp("T001"), question, url.Values{"missing": {strconv.Itoa(missing)}, "version": {fmt.Sprint(version)}}, status, says)
		}

		// The NAS loses a file, and a check cannot read it on the new tape.
		s.outside(made, func() error { return made.MakeUnreadable(only, 100_000) })
		check := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T002/check", nil).ID
		s.wait(check, "done")
		s.must(os.Remove(s.nas.path(only)))
		s.scan()
		answer(0, 409, "exists nowhere else.")
		s.want("after the refusal", s.states()[:1], "T001 lto5 replaced")
		s.wantPage(routes.Fragment(question), "exists nowhere else.", "Give up 1 file")
		if list, err := s.process.request(http.MethodGet, routes.TapeLostFiles("T001"), nil); err != nil || !strings.Contains(string(list), only) {
			t.Errorf("the list of files is %s, %v", list, err)
		}

		// Until somebody gives it up, no job takes it as a blank tape.
		s.nas.write("docs/letter.txt", noise("letter", 5000))
		docs := s.collectSmall("Docs", collection.Archive, "docs")
		s.scan()
		s.drive.eject()
		job := s.archive(docs)
		s.insert(old)
		s.waitFor(job, "blank_tape", "say so on the page Tapes first, and insert it again")
		s.must(s.drive.PullOut())
		s.pass(time.Minute)
		answer(1, 200, "Nobody needs this tape any more.")
		s.want("afterwards", s.states()[:1], "T001 lto5 retired")
		if text, err := s.process.request(http.MethodGet, page, nil); err != nil || strings.Contains(words(string(text)), button) {
			t.Errorf("the page still has the button: %v", err)
		}
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.NextCheckAt != nil {
			t.Errorf("a check of the tape is due at %s", one.NextCheckAt)
		}
		if _, err := old.ReadFile(only); err != nil {
			t.Errorf("the button has erased the tape: %v", err)
		}

		s.insert(old)
		j := s.waitFor(job, "decision", "It was T001")
		q := get[api.Problem](s, fmt.Sprintf("/api/v1/problems/%d", *j.Problem))
		if q.Erase.Number != "T001" || q.Erase.State != "retired" || q.Erase.OnlyFiles != 1 {
			t.Errorf("the question before the erase is %+v", q.Erase)
		}
		send[api.Problem](s, http.MethodPost, resolve(q.ID), erase)
		if done := s.wait(job, "done"); !slices.Equal(done.Tapes, []string{"T003"}) {
			t.Errorf("the job has written %v, want T003", done.Tapes)
		}
		if _, err := old.ReadFile("docs/letter.txt"); err != nil {
			t.Errorf("the cartridge does not have the new files: %v", err)
		}
		if state := get[api.Tape](s, "/api/v1/tapes/T001").State; state != "destroyed" {
			t.Errorf("the erased tape is %s", state)
		}
	})
}
