package drives_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Which two drives can copy a tape together, for every pair of generations and of roles, every tape
// that can be the original, and every one that can become the copy.
func TestWhichDrivesCanCopyTogether(t *testing.T) {
	// What each generation can do, as the manuals have it. The last drive that reads two
	// generations back is LTO-7, and LTO-10 knows only its own tapes.
	reads := map[tape.Generation][]tape.Generation{5: {5}, 6: {5, 6}, 7: {5, 6, 7}, 8: {7, 8}, 9: {8, 9}, 10: {10}}
	writes := map[tape.Generation][]tape.Generation{5: {5}, 6: {5, 6}, 7: {6, 7}, 8: {7, 8}, 9: {8, 9}, 10: {10}}
	writer := map[drives.Role]bool{drives.RoleAll: true, drives.RoleNewVolumes: true, drives.RoleFinishVolumes: true}
	roles := append(drives.Roles(), "") // "" is a drive that gets no jobs

	can, cannot := 0, 0
	for a := tape.Generation(5); a <= 10; a++ {
		for b := tape.Generation(5); b <= 10; b++ {
			for _, roleA := range roles {
				for _, roleB := range roles {
					w, r := drives.Drive{Role: roleA}, drives.Drive{Role: roleB}
					w.Serial, w.Generation, r.Serial, r.Generation = "A", a, "B", b
					for from := tape.Generation(5); from <= 10; from++ {
						// The copy can be begun already. Otherwise it needs a blank tape that is
						// as large as the original, unless there is little on that one.
						for onto := tape.Generation(0); onto <= 10; onto++ {
							for _, least := range []tape.Generation{5, from} {
								if 0 < onto && onto < 5 {
									continue
								}
								fits := a >= least
								if onto != 0 {
									fits = slices.Contains(writes[a], onto)
								}
								want := writer[roleA] && roleB != "" && slices.Contains(reads[b], from) && fits
								what := fmt.Sprintf("LTO-%d (%q) writes onto %d, at least %d, and LTO-%d (%q) reads %d", a, roleA, onto, least, b, roleB, from)
								if got := drives.Couple(w, r, from, onto, least); got != want {
									t.Fatalf("%s: %t", what, got)
								}
								if want {
									can++
								} else {
									cannot++
								}
							}
						}
					}
				}
			}
		}
	}
	if can < 1000 || cannot < 1000 {
		t.Errorf("%d pairs can and %d cannot, so this says nothing", can, cannot)
	}
	one := drives.Drive{Role: drives.RoleAll}
	one.Serial, one.Generation = "A", 5
	if drives.Couple(one, one, 5, 0, 5) {
		t.Error("one drive is two")
	}
}
