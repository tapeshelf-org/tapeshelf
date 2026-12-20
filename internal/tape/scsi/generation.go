package scsi

import (
	"strconv"
	"strings"
)

// Generation is an LTO generation, of a drive or of a tape. The zero value
// means unknown.
type Generation string

const (
	LTO1   Generation = "LTO-1"
	LTO2   Generation = "LTO-2"
	LTO3   Generation = "LTO-3"
	LTO4   Generation = "LTO-4"
	LTO5   Generation = "LTO-5"
	LTO6   Generation = "LTO-6"
	LTO7   Generation = "LTO-7"
	LTOM8  Generation = "LTO-7 M8" // an LTO-7 cartridge initialized at 9 TB in an LTO-8 drive
	LTO8   Generation = "LTO-8"
	LTO9   Generation = "LTO-9"
	LTO10  Generation = "LTO-10"
	LTOP10 Generation = "LTO-10 P" // the cartridge with 40 TB
)

// densities maps medium density codes. 44h to 60h: [IBM] table 313; [HP5]
// p. 175 confirms 44h, 46h and 58h. 40h, 42h, 62h and 63h are only from [MHVTL]
// include/vtlcart.h, which takes the last two from edition 08 of [IBM]. [LTFS]
// tape_drivers.h has the same two, as TC_DC_LTO10 and TC_DC_LTOP10.
var densities = map[byte]Generation{
	0x40: LTO1,
	0x42: LTO2,
	0x44: LTO3,
	0x46: LTO4,
	0x58: LTO5,
	0x5A: LTO6,
	0x5C: LTO7,
	0x5D: LTOM8,
	0x5E: LTO8,
	0x60: LTO9,
	0x62: LTO10,
	0x63: LTOP10,
}

// TapeGeneration returns the generation for a medium density code.
func TapeGeneration(density byte) Generation { return densities[density] }

// productPrefixes are the beginnings of product identifications, with the number
// of the generation next: "Ultrium 5-SCSI" (HP, HPE), "ULT3580-TD5",
// "ULTRIUM-HH5", "HH LTO Gen 5" (IBM), "ULTRIUM 5" (Quantum). From [IBM] table
// 43 and [LTFS] hp_tape.c, ibm_tape.c and quantum_tape.c. LTFS writes generation
// 10 of IBM as "A".
var productPrefixes = []string{
	"ULTRIUM-TD", "ULTRIUM-HH", "ULT3580-TD", "ULT3580-HH", "HH LTO GEN ", "ULTRIUM ",
}

// DriveGeneration returns the generation for the product identification of a
// drive.
func DriveGeneration(product string) Generation {
	p := strings.ToUpper(strings.TrimSpace(product))
	for _, prefix := range productPrefixes {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		rest, _, _ = strings.Cut(rest, "-")
		if rest == "A" {
			return LTO10
		}
		if n, err := strconv.ParseUint(rest, 10, 8); err == nil && 1 <= n && n <= 10 {
			return Generation("LTO-" + strconv.FormatUint(n, 10))
		}
		return ""
	}
	return ""
}
