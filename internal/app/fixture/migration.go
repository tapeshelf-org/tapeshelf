package fixture

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// migration is everyday with a second drive, which nobody has accepted yet, and the
// tapes that the plan makes from the old ones.
func migration() *household {
	h := everyday()
	h.drives = append(h.drives, drives.Drive{
		DriveInfo: tape.DriveInfo{Serial: "CZ17HK2041", Vendor: "HP", Model: "Ultrium 15000", Firmware: "J5SW", Device: "/dev/nst1", Generation: 7},
		Version:   1, State: drives.StateNew, PowerOnHours: 318, Loads: 402,
	})
	h.merges = []merge{{"T012", ps5}, {"T013", ps4}, {"T014", retro}, {"T015", photos}}
	return h
}

// Merge is a tape that the plan for a new generation makes.
type Merge struct {
	Tape, Barcode string
	Collection    string
	From          []string // the old tapes, in the order of their volumes
	FromTapes     int64    // bytes on them
	New           int64    // bytes that wait and come along
	Capacity      int64
}

// Merges returns the plan. Only the scenario Migration has one.
func (a *App) Merges() []Merge {
	var all []Merge
	for _, m := range a.home.merges {
		c := a.home.collection(m.collection)
		one := Merge{Tape: m.tape, Barcode: barcode(m.tape, 7), Collection: m.collection, FromTapes: c.Statistics.OnTapeBytes, New: c.waiting.bytes}
		one.Capacity, _ = tape.Generation(7).Native()
		for _, t := range a.home.tapes {
			if t.Collection == m.collection && t.Copy == 1 {
				one.From = append(one.From, t.ID)
			}
		}
		all = append(all, one)
	}
	return all
}
