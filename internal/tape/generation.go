package tape

import "fmt"

// Generation is the generation of an LTO drive or tape, such as 5 for LTO-5.
// The zero value is an unknown generation.
type Generation int

// firstLTFS is the first generation whose tapes have the two partitions that
// LTFS needs.
const firstLTFS Generation = 5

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
