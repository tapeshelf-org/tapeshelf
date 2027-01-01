package scsi

import (
	"bytes"
	"encoding/binary"
	"slices"
)

// publicAttributes are the ones that say nothing about the owner. Every other
// attribute is redacted, also one that this package does not know.
var publicAttributes = []AttributeID{
	0x0000, 0x0001, 0x0002, 0x0003, 0x0004, 0x0005, 0x0006, 0x0007, 0x0009,
	0x0220, 0x0221, 0x0222, 0x0223, 0x0224, 0x0225,
	0x0400, 0x0402, 0x0403, 0x0404, 0x0405, 0x0407, 0x0408, 0x0409, 0x0500,
	0x0800, 0x0801, 0x0802, 0x0805, 0x080B,
}

// Redact returns a copy of a recorded exchange without serial numbers, names
// and bar codes: X replaces each character and 00h each other byte, so that all
// lengths stay as they were. It keeps only what it knows to be harmless and
// blanks the rest.
func Redact(x Exchange) Exchange {
	x.CDB = slices.Clone(x.CDB)
	x.Data = slices.Clone(x.Data)
	x.Out = slices.Clone(x.Out)
	x.Sense = slices.Clone(x.Sense)
	redactSense(x.Sense)
	if len(x.CDB) == 0 {
		blank(x.Data)
		blank(x.Out)
		return x
	}
	switch x.CDB[0] {
	case opInquiry:
		blank(x.Out)
		redactInquiry(x.CDB, x.Data)
	case opLogSense:
		blank(x.Out)
		redactLogPage(x.Data)
	case opModeSense10:
		blank(x.Out)
		blank(x.Data[min(16, len(x.Data)):]) // after the block descriptor
	case opReadAttribute:
		blank(x.Out)
		redactAttributes(x.Data)
	case opWriteAttribute:
		blank(x.Data)
		redactAttributes(x.Out)
	case opRead6: // what somebody has written on the tape, so not even its spaces stay
		clear(x.Data)
		blank(x.Out)
	default:
		blank(x.Data)
		blank(x.Out)
	}
	return x
}

// blank overwrites b and leaves padding alone.
func blank(b []byte) {
	for i, c := range b {
		switch {
		case c > 0x20 && c <= 0x7E:
			b[i] = 'X'
		case c != 0x20:
			b[i] = 0
		}
	}
}

// redactSense keeps the key and the codes. [IBM] drives put more into the rest.
func redactSense(b []byte) {
	if len(b) == 0 {
		return
	}
	if code := b[0] & 0x7F; code == 0x72 || code == 0x73 {
		blank(b[min(8, len(b)):])
		return
	}
	blank(b[min(3, len(b)):min(7, len(b))]) // information, can be a block number
	blank(b[min(18, len(b)):])
}

func redactInquiry(cdb, b []byte) {
	if len(cdb) < 3 || cdb[1]&0x01 == 0 {
		blank(b[min(36, len(b)):]) // vendor specific; [IBM] has the serial number here
		return
	}
	if cdb[2] != 0 { // page 00h is the list of pages
		blank(b[min(4, len(b)):])
	}
}

// redactLogPage keeps numbers of up to 8 bytes that do not look like text, and the capacities of page 17h.
func redactLogPage(b []byte) {
	if len(b) < 4 {
		blank(b)
		return
	}
	if b[0]&0x3F == 0 { // the list of pages
		return
	}
	end := min(len(b), 4+int(binary.BigEndian.Uint16(b[2:])))
	blank(b[end:])
	for rest := b[4:end]; len(rest) > 0; {
		if len(rest) < 4 || len(rest) < 4+int(rest[3]) {
			blank(rest)
			return
		}
		value := rest[4 : 4+int(rest[3])]
		if !capacities(b[0]&0x3F, binary.BigEndian.Uint16(rest), value) && (len(value) > 8 || looksLikeText(value)) {
			blank(value)
		}
		rest = rest[4+len(value):]
	}
}

// capacities reports whether a value of page 17h is a list of capacities, with one descriptor of 8 bytes for
// each partition; see parseEnds. They say where the data ends, and nothing about the owner.
func capacities(page byte, code uint16, value []byte) bool {
	if page != pageVolumeStatistics || code < 0x0202 || code > 0x0204 || len(value)%8 != 0 {
		return false
	}
	for d := range slices.Chunk(value, 8) {
		if d[0] != 7 || d[1] != 0 || d[2] != 0 {
			return false
		}
	}
	return true
}

func looksLikeText(b []byte) bool {
	b = bytes.Trim(b, "\x00 ")
	return len(b) >= 4 && !slices.ContainsFunc(b, func(c byte) bool { return c < 0x20 || c > 0x7E })
}

func redactAttributes(b []byte) {
	if len(b) < 4 {
		blank(b)
		return
	}
	end := 4 + int(min(uint64(len(b)-4), uint64(binary.BigEndian.Uint32(b))))
	blank(b[end:])
	for rest := b[4:end]; len(rest) > 0; {
		if len(rest) < 5 || len(rest) < 5+int(binary.BigEndian.Uint16(rest[3:])) {
			blank(rest)
			return
		}
		value := rest[5 : 5+int(binary.BigEndian.Uint16(rest[3:]))]
		if !slices.Contains(publicAttributes, AttributeID(binary.BigEndian.Uint16(rest))) {
			blank(value)
		}
		rest = rest[5+len(value):]
	}
}
