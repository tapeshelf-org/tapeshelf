package e2e

import (
	"net/http"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

var lto9 = setup{generation: 9}

// calibration is how long a drive measures a new tape on the fake clock. It is long enough for
// every look at the drive and shorter than two hours, because waiting costs real time.
const calibration = 12 * time.Minute

// uncalibrated is a new LTO-9 tape.
func (s *scenario) uncalibrated() *fake.Tape {
	s.t.Helper()
	return s.tape(fake.TapeOptions{Calibration: 100 * calibration}) // the drives are 100 times as fast
}

// wantCalibrating checks that the API says so, and that tapeshelf does not send the tape out.
func (s *scenario) wantCalibrating(since time.Time) {
	s.t.Helper()
	path := "/api/v1/drives/" + s.drive.id
	d := get[api.Drive](s, path)
	if d.State != "busy" || d.CalibratingSince == nil || d.CalibratingSince.Before(since.Truncate(time.Second)) || d.Loaded != nil {
		s.t.Errorf("while the drive calibrates a tape, it is %+v", d)
	}
	s.refused("drive_busy", path+"/eject", nil)
}

// A job asks for a tape and gets one that the drive has to calibrate. It goes on waiting, over
// a restart too, and then uses the tape by itself.
func TestCalibrationOfAWantedTape(t *testing.T) {
	play(t, lto9, func(t *testing.T, s *scenario) {
		id := s.archive(s.games())
		s.waitFor(id, "blank_tape", "Insert a blank LTO-9 tape.")
		tp := s.uncalibrated()
		check := s.untouched(tp)
		began := time.Now()
		s.insert(tp)
		s.pass(5 * time.Minute)
		s.wantCalibrating(began)
		if j := s.job(id); j.State != job.Waiting || j.Wait.WrongTape != "" {
			t.Errorf("meanwhile, the job is %+v", j)
		}
		s.restart()
		s.pass(5 * time.Minute)
		s.wantCalibrating(began)
		check()
		s.wait(id, "done")
		if took := time.Since(began); took < calibration {
			t.Errorf("the job used the tape after %s", took)
		}
		s.wantArchived(s.job(id).Collection)
	})
}

// The tape is in the drive before anybody needs it, so a job gets the drive in the middle of
// it. Cancelling the job leaves the drive alone, and the next job uses the tape.
func TestJobDuringACalibration(t *testing.T) {
	play(t, lto9, func(t *testing.T, s *scenario) {
		games := s.games()
		tp := s.uncalibrated()
		check := s.untouched(tp)
		began := time.Now()
		s.insert(tp)
		s.pass(time.Minute)
		first := s.archive(games)
		s.pass(5 * time.Minute)
		s.wantCalibrating(began)
		if j := s.job(first); j.State.Finished() || j.State == job.Stopped {
			t.Errorf("meanwhile, the job is %+v", j)
		}
		asked := time.Now()
		s.tell(first, "cancel")
		s.wait(first, string(job.Cancelled))
		if took := time.Since(asked); took > time.Minute {
			t.Errorf("the job needed %s to end", took)
		}
		s.wantCalibrating(began)
		check()

		second := s.archive(games)
		s.wait(second, "done")
		if took := time.Since(began); took < calibration || took > 30*time.Minute {
			t.Errorf("the second job ended %s after the tape was inserted; was the calibration interrupted?", took)
		}
		s.wantArchived(games)
	})
}

// A power cut interrupts the calibration. It begins again, and the job waits for it.
func TestPowerCutDuringACalibration(t *testing.T) {
	play(t, lto9, func(t *testing.T, s *scenario) {
		games := s.games()
		id := s.archive(games)
		s.waitFor(id, "blank_tape", "Insert a blank LTO-9 tape.")
		s.insert(s.uncalibrated())
		s.pass(10 * time.Minute)
		s.cutPower()
		again := time.Now()
		s.pass(5 * time.Minute)
		s.wantCalibrating(again.Add(-time.Minute))
		s.wait(id, "done")
		s.wantArchived(games)
	})
}

// A tape that must never be written to is refused with the same sentence everywhere, and the
// job asks for another one.
func TestRefusedTapes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		tape fake.TapeOptions
		says string
	}{
		{fake.TapeOptions{Generation: 4}, "This is an LTO-4 tape. tapeshelf keeps everything in LTFS, which needs LTO-5 or newer."},
		// Nobody is asked to erase one with data, because nothing could be written to it.
		{fake.TapeOptions{Variant: "worm", Content: tape.ContentVolume}, "This is a WORM tape, which can be written only once. LTFS cannot use it here."},
		{fake.TapeOptions{Variant: "m8", Content: tape.ContentVolume}, "This is an LTO-7 tape in the M8 format. tapeshelf can read it, but never writes to one."},
		{fake.TapeOptions{Generation: 9}, "This is an LTO-9 tape, which the LTO-8 drive cannot use."},
	} {
		t.Run(tt.says, func(t *testing.T) {
			play(t, setup{generation: 8}, func(t *testing.T, s *scenario) {
				games := s.games()
				tp := s.tape(tt.tape)
				check := s.untouched(tp)
				id := s.archive(games)
				s.waitFor(id, "blank_tape", "Insert a blank LTO-8 tape.")
				s.insert(tp)
				s.waitFor(id, "blank_tape", tt.says)
				check()
				// Without a job, the tape stays in the drive, and the API says the same.
				send[api.Job](s, http.MethodPost, jobPath(id)+"/cancel", nil)
				s.pass(time.Minute)
				s.insert(tp)
				s.pass(2 * time.Minute)
				if l := get[api.Drive](s, "/api/v1/drives/"+s.drive.id).Loaded; l == nil || l.Refusal == "" {
					t.Errorf("in the drive is %+v", l)
				}
				check()
			})
		})
	}
}
