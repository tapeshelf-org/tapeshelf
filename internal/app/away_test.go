package app

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// A job waits for another computer only if every drive that may run it is gone, and one of them is
// on another computer. test/e2e has the whole way, with the message.
func TestAwayFor(t *testing.T) {
	t.Parallel()
	drive := func(serial, computer string, s drives.State) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Serial: serial, Computer: computer}, State: s}
	}
	off := []drives.Drive{drive("HU1", "workshop", drives.StateGone), drive("HU2", "garage", drives.StateGone), drive("HU3", "", drives.StateGone), drive("HU4", "", drives.StateIdle)}
	for _, c := range []struct {
		name string
		j    job.Job
		want []string
	}{
		{"queued for one", job.Job{State: job.Queued, Drives: []string{"HU1"}}, []string{"workshop"}},
		{"for two computers", job.Job{State: job.Queued, Drives: []string{"HU1", "HU2"}}, []string{"workshop", "garage"}},
		{"also for a drive here that is gone", job.Job{State: job.Queued, Drives: []string{"HU1", "HU3"}}, []string{"workshop"}},
		{"only for a drive here that is gone", job.Job{State: job.Queued, Drives: []string{"HU3"}}, nil},
		{"also for a drive that is there", job.Job{State: job.Queued, Drives: []string{"HU1", "HU4"}}, nil},
		{"for no drive, because of the roles", job.Job{State: job.Queued, Drives: []string{}}, nil},
		{"keeps its drive", job.Job{State: job.Waiting, HoldsDrive: true, Drive: "HU1", Drives: []string{"HU4"}, Wait: &job.Wait{Reason: job.ReasonDrive}}, []string{"workshop"}},
		// Nobody can insert a tape while the computer is off.
		{"waits for a tape there", job.Job{State: job.Waiting, HoldsDrive: true, Drive: "HU1", Wait: &job.Wait{Reason: job.ReasonTape}}, []string{"workshop"}},
		{"a drive that nobody knows", job.Job{State: job.Queued, Drives: []string{"HU9"}}, nil},
	} {
		got, ok := awayFor(c.j, off)
		if !slices.Equal(got, c.want) || ok != (c.want != nil) {
			t.Errorf("%s: %v %v, want %v", c.name, got, ok, c.want)
		}
	}
}
