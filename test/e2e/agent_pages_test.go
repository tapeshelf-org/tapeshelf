package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
)

// The computer with the drive is on only for backups. Settings › Drives shows it, and while it is
// off, a job waits for it: Jobs and Overview say so, and a message asks to switch it on.
func TestTheComputerWithTheDriveIsOff(t *testing.T) {
	with := setup{told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
	play(t, with, func(t *testing.T, s *scenario) {
		workshop := s.realComputerWith("WORKSHOP")
		s.onlyThere(workshop)
		s.wantPage("/settings/drives", "workshop The computer with the drive · token WORKSHOP Connected", "tapeshelf e2e",
			"Spool files wait on the disk of the computer for the tape Size", "Computer workshop",
			"Without a TLS address, everybody in your network can read the token and the files.") // it reaches tapeshelf with http://
		if agents := get[api.DriveAgents](s, "/api/v1/drive-agents"); len(agents.Computers) != 1 || agents.Computers[0].Name != "workshop" ||
			agents.Computers[0].Scheme != "http" || len(agents.Computers[0].Drives) != 1 || agents.Computers[0].Drives[0].SpoolBytes == 0 {
			t.Errorf("GET /drive-agents = %+v", agents)
		}
		s.told.Take()

		// It is switched off, and a job comes.
		workshop.stop()
		s.pass(10 * time.Second)
		s.wantDrives("while it is off", "DRIVE1 idle read_only", "WORKSHOP gone all")
		if d := get[api.Drive](s, "/api/v1/drives/WORKSHOP"); d.Computer != "workshop" {
			t.Errorf("the drive says %q", d.Computer)
		}
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		id := s.archive(games)
		s.pass(5 * time.Second)
		const waits = "1 job waits. Switch on the computer with the drive."
		s.wantPage("/jobs", waits, "The drive is in workshop, which is not connected since")
		s.wantPage("/", waits)
		s.wantPage("/settings/drives", "workshop The computer with the drive · token WORKSHOP Not connected", "1 job waits for its drive.")
		// Everything that needs no tape works meanwhile.
		s.wantPage("/files")
		s.wantTold("within the grace")
		s.pass(10 * time.Minute)
		m := s.wantTold("after ten minutes", "Switch on workshop")[0]
		if !strings.HasPrefix(m.Text, waits+"\nThe drive is in workshop.") {
			t.Errorf("the message says %q", m.Text)
		}

		// One more waiting job changes the count, but is no new reason to switch it on.
		s.nas.games("more", 1)
		more := s.collectSmall("PS4", collection.Archive, "more")
		s.scan()
		second := s.archive(more)
		s.pass(5 * time.Second)
		s.pass(11 * time.Minute)
		s.wantPage("/", "2 jobs wait. Switch on the computer with the drive.")
		s.wantTold("one more job while the same computer is off")
		s.tell(second, "cancel")

		// It is back, and the job runs there.
		workshop.start()
		s.pass(10 * time.Second)
		s.wantDrives("when it is back", "DRIVE1 idle read_only", "WORKSHOP idle all")
		workshop.drive.insert(s.blank())
		s.ranOn("the write job", id, workshop.drive)
		s.wantArchived(games)
		if page, err := s.process.request("GET", "/jobs", nil); err != nil || strings.Contains(string(page), waits) {
			t.Errorf("after the job, Jobs still says that it waits: %v", err)
		}
		s.pass(10 * time.Second)
		s.told.Take() // the requests for tapes while it was connected
		workshop.stop()
		s.pass(10 * time.Second)
		second = s.archive(more)
		s.pass(5 * time.Second)
		s.wantTold("off again, within the grace")
		s.pass(10 * time.Minute)
		s.wantTold("off again after having returned", "Switch on workshop")
		workshop.start()
		s.pass(10 * time.Second)
		workshop.drive.insert(s.blank())
		s.ranOn("the second write job", second, workshop.drive)
		s.wantArchived(more)
	})
}
