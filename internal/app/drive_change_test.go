package app

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// chooseAll gives jobs to all drives, as if somebody had kept them all. Call it before the registry is there.
func chooseAll(t *testing.T, st *store.Store, all []tape.Drive) {
	t.Helper()
	err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
		for _, d := range all {
			i := d.Info()
			_, err := q.AddDrive(t.Context(), gen.AddDriveParams{
				Serial: i.Serial, Vendor: i.Vendor, Model: i.Model, Firmware: i.Firmware, Device: i.Device,
				Generation: int64(i.Generation), Simulated: 1, Role: new(string(drives.RoleAll)),
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNewDrives(t *testing.T) {
	known := func(serial string, g tape.Generation, change func(*drives.Drive)) drives.Drive {
		d := drives.Drive{DriveInfo: tape.DriveInfo{Serial: serial, Generation: g}, State: drives.StateIdle, Role: drives.RoleAll, Version: 1}
		if change != nil {
			change(&d)
		}
		return d
	}
	found := func(d *drives.Drive) { d.State, d.Role = drives.StateNew, "" }
	tapes := []library.Tape{
		{ID: "T001", Generation: 6, Condition: library.OK}, {ID: "T002", Generation: 5, Condition: library.OK}, {ID: "T003", Generation: 6, Condition: library.OK},
		{ID: "T004", Generation: 7, Condition: library.Retired}, // nobody needs a drive for it
	}
	all := []drives.Drive{
		known("OLD", 5, nil), known("NEW", 7, found), known("TWIN", 5, found),
		known("LATER", 8, func(d *drives.Drive) { found(d); d.Dismissed = true }),
		known("BEFORE", 6, func(d *drives.Drive) { found(d); d.Version = 3 }),
		known("AWAY", 9, func(d *drives.Drive) { found(d); d.State = drives.StateGone }),
	}
	got := NewDrivesOf(all, tapes)
	uses := []DriveUse{{Generation: 5, Reads: true}, {Generation: 6, Reads: true, Writes: true}}
	if len(got) != 2 || got[0].Serial != "NEW" || !got[0].HasPlan || !slices.Equal(got[0].Others, []tape.Generation{5}) || !slices.Equal(got[0].Tapes, uses) {
		t.Errorf("got %+v", got)
	} else if got[1].Serial != "TWIN" || got[1].HasPlan {
		t.Errorf("a drive as old as the oldest tapes: %+v", got[1])
	}
	// Without a tape, the drive that gets jobs says what is newer.
	if got := NewDrivesOf(all[:3], nil); !got[0].HasPlan || got[1].HasPlan || len(got[0].Tapes) != 0 {
		t.Errorf("without tapes: %+v", got)
	}
}

func TestDriveWork(t *testing.T) {
	old := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "OLD", Generation: 5}, State: drives.StateIdle, Role: drives.RoleFinishVolumes}
	newer := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "NEW", Generation: 7}, State: drives.StateIdle, Role: drives.RoleAll}
	tapes := []library.Tape{
		{ID: "T001", Generation: 5, Condition: library.OK, Full: true}, {ID: "T002", Generation: 5, Condition: library.OK}, {ID: "T003", Generation: 7, Condition: library.OK},
		{ID: "T004", Generation: 5, Condition: library.OK, Leaving: true}, // somebody wants nothing more there
		{ID: "T005", Generation: 9, Condition: library.OK},                // no drive here could
	}
	queued := []job.Job{{ID: 1, Drives: []string{"OLD", "NEW"}}, {ID: 2, Drives: []string{"NEW"}}, {ID: 3}}
	for _, tt := range []struct {
		name       string
		old, newer drives.Role
		noNew      bool
		stuck      []string
	}{
		{"as after adding", drives.RoleFinishVolumes, drives.RoleAll, false, nil},
		{"nobody finishes", drives.RoleReadOnly, drives.RoleAll, false, []string{"T002"}},
		{"nobody begins", drives.RoleFinishVolumes, drives.RoleFinishVolumes, true, nil},
		{"only reading", drives.RoleReadOnly, drives.RoleReadOnly, true, []string{"T002", "T003"}},
		{"nobody has chosen a drive", "", "", false, nil},
	} {
		old.Role, newer.Role = tt.old, tt.newer
		w := WorkOf([]drives.Drive{old, newer}, tapes, queued)
		if w.NoNewVolumes != tt.noNew || !slices.Equal(w.Stuck, tt.stuck) {
			t.Errorf("%s: %+v", tt.name, w)
		}
		if tt.old != "" && (!slices.Equal(w.Queued["OLD"], []int64{1}) || !slices.Equal(w.Queued["NEW"], []int64{1, 2}) || !slices.Equal(w.Nobody, []int64{3})) {
			t.Errorf("%s: the jobs are %+v", tt.name, w)
		}
	}
}
