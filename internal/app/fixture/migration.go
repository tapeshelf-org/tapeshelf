package fixture

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// migration is everyday with a second drive, which nobody has accepted yet. One of the
// exporters does not answer.
func migration() *household {
	h := everyday()
	h.describe(true)
	h.drives = append(h.drives, drives.Drive{
		DriveInfo: tape.DriveInfo{Serial: "CZ17HK2041", Vendor: "HP", Model: "Ultrium 15000", Firmware: "J5SW", Device: "/dev/nst1", Generation: 7},
		Version:   1, State: drives.StateNew, PowerOnHours: new(318), Loads: new(402), AlertsKnown: true, AddedAt: Now,
	})
	return h
}
