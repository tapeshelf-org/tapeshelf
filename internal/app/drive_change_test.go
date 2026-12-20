package app

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// chooseAll gives jobs to all drives, which the application does not do yet, see ManyDrives.
// Call it before the registry is there.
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
