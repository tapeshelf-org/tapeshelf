package tape

import "fmt"

// Generation is the generation of an LTO drive or tape, such as 5 for LTO-5.
// The zero value is an unknown generation.
type Generation int

// firstLTFS is the first generation whose tapes have the two partitions that
// LTFS needs.
const firstLTFS Generation = 5

// Generations has every generation whose tapes tapeshelf can use, the oldest first.
// Native knows all of them.
var Generations = []Generation{firstLTFS, 6, 7, 8, 9}

// String returns the form that the API uses, such as "lto5".
func (g Generation) String() string {
	if g <= 0 {
		return "unknown"
	}
	return fmt.Sprintf("lto%d", int(g))
}

// Writes reports whether a drive of generation g can write a volume on a tape
// of another generation: its own and the one before.
func (g Generation) Writes(tape Generation) bool {
	return tape >= firstLTFS && (tape == g || tape == g-1)
}

// Reads reports whether a drive of generation g can read a volume on a tape of
// another generation: also the second one before its own, but from LTO-8 on only
// what it can write.
func (g Generation) Reads(tape Generation) bool {
	return g.Writes(tape) || tape >= firstLTFS && g < 8 && tape == g-2
}

// Native returns the capacity of a tape in bytes and the highest speed of a drive,
// both without compression. They are 0 for a generation that is not known here.
func (g Generation) Native() (capacity, bytesPerSecond int64) {
	n := native[g]
	return n.capacity, n.bytesPerSecond
}

// native is from the data sheets of full-height drives.
var native = map[Generation]struct{ capacity, bytesPerSecond int64 }{
	5: {1_500e9, 140e6},
	6: {2_500e9, 160e6},
	7: {6_000e9, 300e6},
	8: {12_000e9, 360e6},
	9: {18_000e9, 400e6},
}
