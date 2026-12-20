package tape

import (
	"fmt"
	"strings"
)

// Refusal says why tapeshelf cannot use a drive at all, or why it never writes to a tape in
// that drive, in whole sentences for the user. It is "" for what it can use. t is nil for a
// question about the drive alone.
//
// This is the only place that decides it, and everybody shows its words: the log, the API,
// the pages and the jobs. It looks only at what kind of tape it is. What is on the tape is a
// matter of Unfit.
func Refusal(drive DriveInfo, t *Tape) string {
	const ltfs = "tapeshelf keeps everything in LTFS, which needs LTO-5 or newer."
	switch d := drive.Generation; {
	case d <= 0:
		return "This is no LTO drive that tapeshelf knows. " + ltfs
	case d < firstLTFS:
		return fmt.Sprintf("This is an %s drive. %s", d.Printed(), ltfs)
	case native[d].capacity == 0:
		return fmt.Sprintf("This is an %s drive, which is newer than this version of tapeshelf.", d.Printed())
	case d == 10 && !strings.EqualFold(strings.TrimSpace(drive.Vendor), "IBM") && !drive.Simulated:
		// The tables of supported drives in LTFS, src/tape_drivers/hp_tape.c and
		// quantum_tape.c, end at LTO-9, also in the newest version, 2.4.9.2. Only ibm_tape.c
		// has LTO-10.
		return fmt.Sprintf("This is an LTO-10 drive of %s. LTFS can use LTO-10 drives only if they are from IBM, so tapeshelf cannot use it either.", strings.TrimSpace(drive.Vendor))
	case t == nil:
		return ""
	}
	mine, its := drive.Generation, t.Generation
	switch {
	case its == 0 && t.Variant == VariantM8:
		return "This is an LTO-7 tape in the M8 format, which only LTO-8 drives can read. tapeshelf never writes to one."
	case its == 0:
		return "The drive cannot say which generation of tape this is."
	case its < firstLTFS:
		return fmt.Sprintf("This is an %s tape. %s", its.Printed(), ltfs)
	case t.Variant == VariantWORM:
		return "This is a WORM tape, which can be written only once. LTFS cannot use it here."
	case t.Variant == VariantM8:
		return "This is an LTO-7 tape in the M8 format. tapeshelf can read it, but never writes to one."
	case mine.Writes(its):
		return ""
	case mine.Reads(its):
		return fmt.Sprintf("This is an %s tape. The %s drive can read it, but not write to it.", its.Printed(), mine.Printed())
	}
	return fmt.Sprintf("This is an %s tape, which the %s drive cannot use. It writes %s.", its.Printed(), mine.Printed(), mine.writable())
}

// writable lists the tapes that a drive writes, such as "LTO-7 and LTO-8 tapes".
func (g Generation) writable() string {
	if g.Writes(g - 1) {
		return (g - 1).Printed() + " and " + g.Printed() + " tapes"
	}
	return g.Printed() + " tapes"
}
