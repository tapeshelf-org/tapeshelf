package collection

import (
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// TapesFor says what the drives can write that get the jobs. One that is switched off counts
// too, because a plan says what will happen, and jobs wait for their drives. As long as nobody
// has chosen a drive, all of them count, so that the setup has a plan already.
func TapesFor(all []drives.Drive) Tapes {
	if chosen := drives.ChosenOf(all); len(chosen) > 0 {
		all = chosen
	}
	blank := 0
	for _, d := range all {
		if d.Loaded != nil && d.Loaded.Blank && d.Refusal() == "" {
			blank++
		}
	}
	return Tapes{New: writesTo(all), Blank: blank, Append: func(tape tape.Generation) bool {
		return slices.ContainsFunc(all, func(d drives.Drive) bool {
			return d.Role != drives.RoleReadOnly && d.Role != drives.RoleNewVolumes && d.Generation.Writes(tape)
		})
	}}
}

// writesTo returns the newest generation of tape that a drive writes, or 0. A drive that is
// switched off counts only if there is no other.
func writesTo(all []drives.Drive) (newest tape.Generation) {
	for _, gone := range []bool{false, true} {
		for _, d := range all {
			if d.Role != drives.RoleReadOnly && (d.State == drives.StateGone) == gone {
				newest = max(newest, d.Generation)
			}
		}
		if newest > 0 {
			break
		}
	}
	return newest
}
