package browser

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// elsewhere is a drive of the shelf in another computer, as one of a drive agent is.
type elsewhere struct{ tape.Drive }

func (d elsewhere) Info() tape.DriveInfo {
	i := d.Drive.Info()
	i.Simulated, i.Computer = false, "workshop"
	return i
}

// TestSwitchOnTheComputer turns off the computer with the only drive that may write. The open
// pages say by themselves that a job waits for it, also on a phone, and stop when it is back.
func TestSwitchOnTheComputer(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	hu2, err := s.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: fake.Instant})
	s.must(err)
	workshop := &elsewhere{hu2}
	s.elsewhere.Store(workshop)
	settingsPage, jobs, overview := s.open(routes.SettingsDrives(), 1440, 900), s.open(routes.Jobs(), 390, 844), s.open(routes.Overview(), 1440, 900)
	const (
		list, computers, away, home = "#settings-drives-list", "#settings-drives-computers", "#jobs-away", "#overview-away"
		waits                       = "1 job waits. Switch on the computer with the drive."
	)
	settingsPage.waitUntil("the drive of the other computer is there", shows(list, "workshop"))
	// It is the first drive that is no simulated one, so it gets every job by itself. The one of the
	// NAS may only read, so a job that writes has to wait for the other computer.
	for _, d := range s.app.Drives() {
		if d.Serial == "HU1" {
			_, err := s.app.SetDriveRole(t.Context(), d.Serial, d.Version, drives.RoleReadOnly)
			s.must(err)
		}
	}

	s.elsewhere.Store(nil)
	settingsPage.waitUntil("the computer is off", shows(computers, "Not connected"))
	if got := value[string](jobs, `document.querySelector("`+away+`").innerText`); got != "" {
		t.Errorf("no job waits, but the page says %q", got)
	}
	s.add(map[string]any{"Title": "Movies Vol. 1", "Access": job.WriteNewTape})
	jobs.waitUntil("the page Jobs says what to do", shows(away, waits)+" && "+shows(away, "The drive is in workshop."))
	overview.waitUntil("Overview says so too", shows(home, waits))
	settingsPage.waitUntil("the computer has the job", shows(computers, "1 job waits for its drive. Switch the computer on."))
	if got := value[string](jobs, tooWide) + value[string](jobs, tooSmall); got != "" {
		t.Errorf("on a phone: %s", got)
	}

	s.elsewhere.Store(workshop)
	jobs.waitUntil("the message goes when the computer is back", `!`+shows(away, "The drive is in"))
	overview.waitUntil("on Overview too", `!`+shows(home, "The drive is in"))
}
