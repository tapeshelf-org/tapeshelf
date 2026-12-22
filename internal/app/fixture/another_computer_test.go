package fixture

import (
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Only the two scenarios of design/screens/DrivesAgent.html and JobsAgent.html have a drive on
// another computer. In one it is connected and job 57 writes through its spool, in the other it
// is off and the jobs wait for it.
func TestDriveOnAnotherComputer(t *testing.T) {
	t.Parallel()
	for _, s := range []Scenario{Everyday, FreshInstall, Migration} {
		a := Open(s)
		away, err := a.Away(t.Context())
		if hub := a.DriveAgents(); err != nil || len(away.Jobs) != 0 || hub.Agents == nil || len(hub.Agents) != 0 || hub.Ended != nil {
			t.Errorf("%s: %+v, %+v, %v", s, hub, away, err)
		}
	}

	on := Open(AnotherComputer)
	hub, list := on.DriveAgents(), on.Drives()
	if len(hub.Agents) != 1 || hub.Agents[0].Drives[0].Info != list[0].DriveInfo || list[0].Computer != workshop || list[0].State != drives.StateBusy {
		t.Errorf("connected: %+v, %+v", hub, list)
	}
	if hub.Agents[0].Computer.Version != on.Versions().Tapeshelf {
		t.Errorf("workshop has tapeshelf %s", hub.Agents[0].Computer.Version)
	}
	if j, err := on.Job(t.Context(), 57); err != nil || j.State != job.Running || j.Spool == nil || j.TapeIndex != 1 {
		t.Errorf("job 57: %+v, %v", j, err)
	}
	if j, _ := on.Job(t.Context(), 57); j.Progress.Rate != j.Spool.Speed.Source || j.Progress.Remaining.Round(time.Minute) != 10*time.Minute {
		t.Errorf("job 57 writes %d bytes per second and takes another %s, and the network brings %d", j.Progress.Rate, j.Progress.Remaining, j.Spool.Speed.Source)
	}
	if away, err := on.Away(t.Context()); err != nil || len(away.Jobs) != 0 {
		t.Errorf("connected: %+v, %v", away, err)
	}

	off := Open(ComputerOff)
	away, err := off.Away(t.Context())
	ids := []int64{}
	for _, j := range away.Jobs {
		ids = append(ids, j.ID)
	}
	if err != nil || !slices.Equal(ids, []int64{57, 58, 59, 60}) || !slices.Equal(away.Computers, []string{workshop}) || away.Time == 0 || !away.Since.Equal(off.DriveAgents().Ended.At) {
		t.Errorf("off: %+v, %v", away, err)
	}
	if hub, d := off.DriveAgents(), off.Drives()[0]; len(hub.Agents) != 0 || d.State != drives.StateGone || d.Job != 0 {
		t.Errorf("off: %+v, %+v", hub, d)
	}
}
