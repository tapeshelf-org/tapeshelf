package e2e

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// print returns a checksum of everything that is on a tape and in its chip.
func (s *scenario) print(t *fake.Tape) string {
	s.t.Helper()
	sum := sha256.New()
	s.must(filepath.WalkDir(filepath.Dir(t.FilesDir()), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		fmt.Fprintf(sum, "%s %d %s", path, len(content), content)
		return err
	}))
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// untouched returns a check that nothing was written to a tape since now.
func (s *scenario) untouched(t *fake.Tape) (check func()) {
	s.t.Helper()
	before := s.print(t)
	return func() {
		s.t.Helper()
		if s.print(t) != before {
			s.t.Errorf("something was written to the tape %s", t.ID())
		}
	}
}

// waitFor returns when a job waits for a reason, also if it has waited for it before: what
// the step says must have the text.
func (s *scenario) waitFor(id int64, reason, says string) api.Job {
	s.t.Helper()
	return s.waitUntil(id, reason+": "+says, func(j api.Job) bool {
		return j.State == "waiting" && string(j.Wait.Reason) == reason && strings.Contains(steps(j), says)
	})
}

// refused sends a request that must be answered with an error code.
func (s *scenario) refused(code, path string, body any) {
	s.t.Helper()
	if _, err := s.process.request(http.MethodPost, path, body); err == nil || !strings.Contains(err.Error(), `"code":"`+code+`"`) {
		s.t.Errorf("POST %s %v is answered with %v, want %s", path, body, err, code)
	}
}

func resolve(problem int64) string { return fmt.Sprintf("/api/v1/problems/%d/resolve", problem) }

var erase = object{"action": "erase", "confirm": "ERASE"}

// someoneElses is a tape with files that tapeshelf has not written.
func (s *scenario) someoneElses() *fake.Tape {
	s.t.Helper()
	return s.tape(fake.TapeOptions{ID: "HOLIDAYS", Content: tape.ContentVolume})
}

// games is a scenario with a collection of which something waits for a tape.
func (s *scenario) games() string {
	s.t.Helper()
	s.nas.games("games", 2)
	slug := s.collectSmall("PS5", collection.Archive, "games")
	s.scan()
	return slug
}

// Everything that somebody can put into the drive when a job needs a blank tape. Only a
// blank one is used, and after everything else, the job asks again.
func TestInsertedWhenABlankTapeIsWanted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		insert       func(s *scenario) *fake.Tape
		reason, says string
		wrong        string // its name
		number       string
	}{
		{"a tape of the catalog", func(s *scenario) *fake.Tape {
			s.nas.photos("photos", 2)
			photos := s.collect("Photos", collection.Photos, "photos")
			s.scan()
			tp := s.first(photos)
			s.drive.eject()
			return tp
		}, "blank_tape", "and the catalog counts on it. It was left in the drive, and nothing was written to it.", "Photos Vol. 1", "T001"},
		{"a write-protected blank tape", func(s *scenario) *fake.Tape { return s.tape(fake.TapeOptions{WriteProtected: true}) },
			"blank_tape", "write-protected", "", ""},
		{"a write-protected tape with data", func(s *scenario) *fake.Tape {
			return s.tape(fake.TapeOptions{Content: tape.ContentVolume, WriteProtected: true})
		}, "blank_tape", "write-protected", "BACKUP", ""},
		{"a tape that the drive cannot write", func(s *scenario) *fake.Tape { return s.tape(fake.TapeOptions{Generation: 7}) },
			"blank_tape", "LTO-7", "", ""},
		{"a volume of another program", func(s *scenario) *fake.Tape { return s.someoneElses() },
			"decision", "The tape “BACKUP” is not blank. It is not in the catalog. Type ERASE", "", ""},
		{"data without LTFS", func(s *scenario) *fake.Tape { return s.tape(fake.TapeOptions{Content: tape.ContentOther}) },
			"decision", "It is not in the catalog. Type ERASE", "", ""},
		{"a cleaning cartridge", func(s *scenario) *fake.Tape { return s.tape(fake.TapeOptions{Cleaning: true}) },
			"blank_tape", "Insert a blank LTO-5 tape.", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				tp := tt.insert(s)
				cleans := tp.State().Cleaning
				check := s.untouched(tp)
				job := s.archive(s.games())
				s.waitFor(job, "blank_tape", "Insert a blank LTO-5 tape.")
				if cleans {
					s.drive.RaiseAlert(tape.AlertCleanNow)
				}
				began := time.Now().Truncate(time.Second)
				s.insert(tp)
				j := s.waitFor(job, tt.reason, tt.says)
				s.pass(5 * time.Minute)
				d := get[api.Drive](s, "/api/v1/drives/"+s.drive.id)
				if cleans {
					if d.State != "idle" || d.LastCleanedAt == nil || d.LastCleanedAt.Before(began) {
						t.Errorf("after the cleaning, the drive is %+v", d)
					}
				} else {
					check()
				}
				if j.Wait.WrongNumber != tt.number || tt.wrong != "" && j.Wait.WrongTape != tt.wrong || j.Wait.WrongTape == "" && tt.reason != "decision" && !cleans {
					t.Errorf("the job waits for %+v, want the wrong tape %q with the number %q", j.Wait, tt.wrong, tt.number)
				}
				// A tape in a question stays in the drive, and so does a tape of the catalog, until
				// somebody presses "Eject now".
				if tt.reason == "decision" || tt.number != "" {
					if d.Loaded == nil {
						t.Error("the tape is not in the drive")
					}
					s.drive.eject()
				}
				s.insert(s.blank())
				s.wait(job, "done")
				if !cleans {
					check()
				}
				if tt.reason == "decision" {
					s.refused("conflict", resolve(*j.Problem), erase)
				}
			})
		})
	}
}

// The same for a job that needs its own tape, which is never a question. A tape of the catalog
// stays in the drive until somebody presses "Eject now" (the decision of the owner of 2026-12-21).
func TestInsertedWhenAnotherTapeIsWanted(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		own := s.first(games)
		s.drive.eject()
		s.nas.photos("photos", 2)
		photos := s.collectSmall("Photos", collection.Photos, "photos")
		s.scan()
		other := s.first(photos)
		s.drive.eject()
		s.nas.games("games", 3)
		s.scan()
		job := s.archive(games)
		s.waitFor(job, "tape", "T001")
		for _, tt := range []struct {
			tape        *fake.Tape
			says        string
			wrong, name string
		}{
			{other, "was “Photos Vol. 1” with the barcode T00002L5, and not T001. It was left in the drive, and nothing was written to it.", "T002", "Photos Vol. 1"},
			{s.blank(), "and not T001", "", ""},
			{s.someoneElses(), "BACKUP", "", "BACKUP"},
			{s.tape(fake.TapeOptions{Content: tape.ContentOther}), "", "", ""},
		} {
			check := s.untouched(tt.tape)
			s.insert(tt.tape)
			stays := tt.wrong != ""
			s.waitUntil(job, "the wrong tape", func(j api.Job) bool {
				return j.State == "waiting" && j.Wait.WrongTape != "" && j.Wait.WrongNumber == tt.wrong && tt.tape.State().Ejected != stays
			})
			s.pass(time.Minute)
			if tt.tape.State().Ejected == stays {
				t.Errorf("the tape %s is %+v", tt.tape.ID(), tt.tape.State())
			}
			j := s.job(job)
			if j.State != "waiting" || j.Wait.Reason != "tape" || j.Wait.Tape != "T001" || j.Wait.WrongNumber != tt.wrong ||
				tt.name != "" && j.Wait.WrongTape != tt.name || !strings.Contains(steps(j), tt.says) || j.Problem != nil {
				t.Errorf("after the tape %s, the job is\n%s%+v", tt.tape.ID(), describeJob(j), j.Wait)
			}
			check()
			if stays {
				s.drive.eject()
			}
		}
		s.insert(own)
		s.wait(job, "done")
		s.wantArchived(games)
		s.wantArchived(photos)
	})
}

// The whole way of ERASE through the API: what is asked, what is refused, and that the
// tape becomes a tape of the collection.
func TestEraseATapeOfAnotherProgram(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 3})
		tp := s.someoneElses()
		check := s.untouched(tp)
		job := s.archive(games)
		s.insert(tp)
		j := s.waitFor(job, "decision", "Type ERASE")
		problem := *j.Problem
		for _, body := range []object{{"action": "erase"}, {"action": "erase", "confirm": "yes"}, {"action": "erase", "confirm": "erase"}} {
			s.refused("confirm_required", resolve(problem), body)
		}
		s.tell(job, "pause")
		s.refused("conflict", resolve(problem), erase)
		s.tell(job, "resume")
		again := s.waitUntil(job, "a new question", func(j api.Job) bool { return j.Problem != nil && *j.Problem != problem })
		check()
		if p := send[api.Problem](s, http.MethodPost, resolve(*again.Problem), erase); p.ResolvedAt == nil || p.Action != "erase" {
			t.Errorf("the answered problem is %+v", p)
		}
		s.wait(job, "done")
		s.wantLog(job, "Erasing the tape “BACKUP” with the cartridge number", "because the user has typed ERASE")
		s.wantArchived(games)
		// The tape was not one of the three.
		if n := get[api.BlankTapes](s, "/api/v1/inventory/blank-tapes"); n.Count != 2 {
			t.Errorf("the number of blank tapes is %+v, want 2", n)
		}
		s.refused("conflict", resolve(*again.Problem), erase)
		s.wantArchived(games)
	})
}

// A restart and a power cut end the stay of the tape, and with it the question.
func TestQuestionAfterARestart(t *testing.T) {
	t.Parallel()
	for name, interrupt := range map[string]func(s *scenario){
		"restart": func(s *scenario) { s.restart() }, "power cut": func(s *scenario) { s.cutPower() },
	} {
		t.Run(name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				tp := s.someoneElses()
				check := s.untouched(tp)
				job := s.archive(s.games())
				s.insert(tp)
				first := *s.waitFor(job, "decision", "Type ERASE").Problem
				interrupt(s)
				second := *s.waitUntil(job, "a new question", func(j api.Job) bool { return j.Problem != nil && *j.Problem != first }).Problem
				s.refused("conflict", resolve(first), erase)
				check()
				send[api.Problem](s, http.MethodPost, resolve(second), erase)
				s.wait(job, "done")
			})
		})
	}
}

// A tape that tapeshelf has written with another catalog, such as one that was lost. The
// question says so, with everything that the tape says about itself.
func TestTapeOfAnotherTapeshelf(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		tp := s.first(s.games())
		s.drive.eject()
		s.must(s.process.stop())
		s.process = newProcess(s, filepath.Join(filepath.Dir(s.process.dir), "run9"))
		s.process.acceptDrive()
		s.process.endSetup()
		s.process.start()
		s.pass(3 * time.Second)

		check := s.untouched(tp)
		job := s.archive(s.games())
		s.insert(tp)
		j := s.waitFor(job, "decision", "It is not in this catalog, but tapeshelf has written it.")
		q := get[api.Problem](s, fmt.Sprintf("/api/v1/problems/%d", *j.Problem)).Erase
		if !q.Tapeshelf || q.Number != "T001" || q.Collection != "PS5" || q.State != "" || q.Files == nil || *q.Files == 0 || len(q.Folders) != 1 {
			t.Errorf("the question is %+v", q)
		}
		s.pass(time.Minute)
		check()
	})
}

// A tape that somebody has marked as destroyed is asked about, with the files that would be
// lost, and counts as a blank one again.
func TestEraseATapeThatWasGivenUp(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.first(games)
		s.drive.eject()
		// The files are only on this tape after that.
		s.must(os.RemoveAll(s.nas.path("games/Game 01 (Europe)")))
		s.scan()
		send[struct{}](s, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": 0})
		s.must(s.library().Change(t.Context(), func(tx *library.Tx) error { return errors.Join(tx.Destroy("T001"), tx.SetUnlisted("T001", true)) }))
		s.restart() // it has another copy of the library

		job := s.archive(games)
		s.insert(tp)
		j := s.waitFor(job, "decision", "It was T001, which is marked as destroyed.")
		q := get[api.Problem](s, fmt.Sprintf("/api/v1/problems/%d", *j.Problem))
		if e := q.Erase; q.Tape != "T001" || e.Number != "T001" || e.State != "destroyed" || e.OnlyFiles == 0 || e.OnlyBytes == 0 || e.NotSeenFiles != 0 || !e.MayHaveMore {
			t.Errorf("the problem is %+v with %+v", q, e)
		}
		send[api.Problem](s, http.MethodPost, resolve(q.ID), erase)
		done := s.wait(job, "done")
		if len(done.Tapes) != 1 || done.Tapes[0] == "T001" {
			t.Errorf("the job has written %v, want a new number", done.Tapes)
		}
		// One more when it was erased, and one less when it was formatted.
		if n := get[api.BlankTapes](s, "/api/v1/inventory/blank-tapes"); n.Count != 0 {
			t.Errorf("the number of blank tapes is %+v, want 0", n)
		}
		s.checkDescribed()
	})
}

// A test that was cancelled leaves a tape with test data. It can be used again.
func TestTapeOfACancelledTest(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		tp := s.blank()
		s.insert(tp)
		test := s.drive.test()
		s.wait(test, "verify")
		s.tell(test, "cancel")
		s.pass(time.Minute)
		if tp.State().Content == tape.ContentBlank {
			t.Fatal("the cancelled test has left a blank tape")
		}
		again := s.drive.test()
		j := s.waitFor(again, "decision", "It is not in the catalog. Type ERASE")
		send[api.Problem](s, http.MethodPost, resolve(*j.Problem), erase)
		s.wait(again, "done")
		if got := tp.State().Content; got != tape.ContentBlank {
			t.Errorf("after the test, the tape has the content %s", got)
		}
	})
}

// The job kind clean through the API, with a job behind it.
func TestCleanTheDrive(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.blank()
		check := s.untouched(tp)
		s.insert(tp)
		s.drive.RaiseAlert(tape.AlertCleanNow)
		clean := send[api.Job](s, http.MethodPost, "/api/v1/drives/"+s.drive.id+"/clean", nil).ID
		s.waitFor(clean, "cleaning", "was ejected")
		job := s.archive(games)
		s.pass(time.Minute)
		if j := s.job(job); j.State != "queued" {
			t.Errorf("behind the cleaning, the job is %s", j.State)
		}
		check()
		s.insert(s.tape(fake.TapeOptions{Cleaning: true}))
		s.wait(clean, "done")
		s.insert(tp)
		s.wait(job, "done")
		s.wantArchived(games)
	})
}
