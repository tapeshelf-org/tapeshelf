package tape

import (
	"fmt"
	"time"
)

// Generation is the generation of an LTO drive or tape, such as 5 for LTO-5.
// The zero value is an unknown generation.
type Generation int

// firstLTFS is the first generation whose tapes have the two partitions that
// LTFS needs.
const firstLTFS Generation = 5

// Generations has every generation whose tapes tapeshelf can use, the oldest first.
// Native knows all of them. Refusal says which drives and tapes of them it cannot use.
var Generations = []Generation{firstLTFS, 6, 7, 8, 9, 10}

// String returns the form that the API uses, such as "lto5".
func (g Generation) String() string {
	if g <= 0 {
		return "unknown"
	}
	return fmt.Sprintf("lto%d", int(g))
}

// Printed returns a generation as it is printed on a cartridge, such as "LTO-5".
func (g Generation) Printed() string { return fmt.Sprintf("LTO-%d", int(g)) }

// Writes reports whether a drive of generation g can write a volume on a tape
// of another generation: its own and the one before, but LTO-10 only its own.
//
// Writes and Reads are from https://www.lto.org/roadmap/ ("up to the 7th generation … writing back
// one generation and reading back two"; the 8th and 9th "write back and read back one"; the 10th
// "does not support backwards compatibility") and https://www.lto.org/faqs-about-lto/. Everybody
// who has to know what fits together asks these two.
func (g Generation) Writes(tape Generation) bool {
	return tape >= firstLTFS && (tape == g || g < 10 && tape == g-1)
}

// Reads reports whether a drive of generation g can read a volume on a tape of
// another generation: also the second one before its own, but from LTO-8 on only
// what it can write.
func (g Generation) Reads(tape Generation) bool {
	return g.Writes(tape) || tape >= firstLTFS && g < 8 && tape == g-2
}

// Native returns the capacity of a tape in bytes and the highest speed of a drive,
// both without compression. They are 0 for a generation that is not known here.
//
// Both are the smaller value where there are two: a half-height drive of LTO-8 or LTO-9 is
// slower than a full-height one, and LTO-10 has a larger tape too, see VariantP. So an
// estimate is rather too long than too short. No limit depends on the speed.
func (g Generation) Native() (capacity, bytesPerSecond int64) {
	n := native[g]
	return n.capacity, n.bytesPerSecond
}

// Slowest returns the speed below which a drive cannot write a tape of the generation, in
// bytes per second, or 0 for a generation that is not known here. A drive that gets less
// stops, goes back and starts again, all the time, which wears the tape out.
//
// Drives differ, and this is the highest value that a maker gives for its lowest speed, so
// that it is enough for every drive.
func (g Generation) Slowest() int64 { return native[g].slowest }

// Memory returns how much a drive can hold before it is on the tape, in bytes, or 0 for a
// generation that is not known here. It covers a short time without data: two seconds at full
// speed with LTO-5. Full-height drives of some makers have twice as much. Provisional until the
// hardware runs; see the issue tapeshelf-ebk.6.
func (g Generation) Memory() int64 {
	switch {
	case native[g].capacity == 0:
		return 0
	case g == 5:
		return 256e6
	case g == 6:
		return 512e6
	}
	return 1e9
}

// native is from these data sheets:
//
//	[HPE]     HPE StoreEver LTO Ultrium Tape Drives, QuickSpecs, 2020: LTO-5 to LTO-8, half
//	          height, "Sustained transfer rate" and "Data rate matching range"
//	[IBM]     https://www.ibm.com/docs/en/STAKKZ/con_LTOdrive_speedmatching.html, "Speed
//	          matching": LTO-7 to LTO-10, full and half height
//	[Quantum] LTO-9 HH SAS User's Guide, 6-68132-04, tables 1 and 2
//	[LTO]     https://www.lto.org/lto-10/
var native = map[Generation]struct{ capacity, bytesPerSecond, slowest int64 }{
	5: {1_500e9, 140e6, 47e6},  // [HPE]
	6: {2_500e9, 160e6, 54e6},  // [HPE]
	7: {6_000e9, 300e6, 102e6}, // [HPE]; the slowest is 100 there and 101.46 in [IBM]
	// Full height 360 and 400 MB/s. The slowest of LTO-8 is 100 in [HPE] and 112 in [IBM].
	8:  {12_000e9, 300e6, 112e6},
	9:  {18_000e9, 300e6, 177e6}, // [Quantum], and the slowest also in [IBM]
	10: {30_000e9, 400e6, 162e6}, // [LTO]; the slowest from [IBM]
}

// Calibration returns how long a drive usually measures a new tape of the generation
// before its first use, and the longest time that the makers give. Both are 0 for a
// generation that does not need it. Only LTO-9 does, once in the life of a tape. See
// Status.Calibrating.
//
// "Media optimization averages 40 minutes per first load", most end within 60, and some take
// up to 2 hours ([Quantum] "Media Optimization"). IBM gives 20 and 30 minutes, and the
// same 2 hours (LTO SCSI Reference, GA32-0928-06, 4.1 and annex E.3). LTO-10 does not need
// it ([LTO]).
func (g Generation) Calibration() (usual, longest time.Duration) {
	if g == 9 {
		return 40 * time.Minute, 2 * time.Hour
	}
	return 0, 0
}

// Variant says that a tape is not the ordinary one of its generation.
type Variant string

const (
	Ordinary Variant = ""
	// VariantM8 is an LTO-7 cartridge that was initialized with 9 TB for LTO-8 drives,
	// which are the only ones that can use it. Its generation is 8 for such a drive.
	// tapeshelf reads one and never writes one.
	VariantM8 Variant = "m8"
	// VariantP is the cartridge of LTO-10 with 40 TB instead of 30.
	VariantP Variant = "p"
	// VariantWORM is a tape that can be written only once.
	VariantWORM Variant = "worm"
)

// MediaID returns the two characters that a barcode ends with: "L5" to "L9", "M8", and for
// LTO-10 "LA", or "PA" for the one with 40 TB (https://www.ibm.com/docs/en/STAKKZ/
// con_LTOdrive_cartridges_barcodelabel.html). It is "" for a generation that is not known here.
func MediaID(g Generation, v Variant) string {
	switch {
	case native[g].capacity == 0:
		return ""
	case g == 8 && v == VariantM8:
		return "M8"
	case g == 10 && v == VariantP:
		return "PA"
	case g == 10:
		return "LA"
	}
	return fmt.Sprintf("L%d", int(g))
}
