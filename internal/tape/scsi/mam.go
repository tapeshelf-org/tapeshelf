package scsi

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode"
)

// AttributeID names a value in the cartridge memory.
type AttributeID uint16

// The attributes that tapeshelf uses: [HP5] p. 146 to 149, [HP6] p. 142 to 148,
// [IBM] 6.5.2. The comments give the format and the length.
const (
	AttrRemainingCapacity AttributeID = 0x0000 // binary, 8, MiB, of the partition
	AttrMaximumCapacity   AttributeID = 0x0001 // binary, 8, MiB, of the partition
	AttrTapeAlertFlags    AttributeID = 0x0002 // binary, 8, set during the previous load
	AttrLoadCount         AttributeID = 0x0003 // binary, 8
	AttrMemoryFree        AttributeID = 0x0004 // binary, 8, bytes
	AttrFormattedDensity  AttributeID = 0x0006 // binary, 1
	// AttrInitializationCount is 1 byte in [HP5] and 2 bytes in [IBM].
	AttrInitializationCount AttributeID = 0x0007
	// AttrVolumeChange is a number that the drive changes when the tape is written,
	// binary, 4.
	AttrVolumeChange    AttributeID = 0x0009
	AttrWrittenInLife   AttributeID = 0x0220 // binary, 8, MiB
	AttrReadInLife      AttributeID = 0x0221 // binary, 8, MiB
	AttrManufacturer    AttributeID = 0x0400 // ASCII, 8
	AttrMediumSerial    AttributeID = 0x0401 // ASCII, 32
	AttrMediumLength    AttributeID = 0x0402 // binary, 4, meters
	AttrMediumDensity   AttributeID = 0x0405 // binary, 1
	AttrManufactureDate AttributeID = 0x0406 // ASCII, 8, YYYYMMDD
	// AttrMediumType is 00h for data, 01h for a cleaning cartridge and 80h for
	// WORM, binary, 1. [HP5] lists only the first two.
	AttrMediumType AttributeID = 0x0408
	// AttrCleaningCycles is the maximum number of cycles of a cleaning
	// cartridge, binary, 2. It has no meaning for others.
	AttrCleaningCycles AttributeID = 0x0409

	AttrApplicationVendor  AttributeID = 0x0800 // ASCII, 8
	AttrApplicationName    AttributeID = 0x0801 // ASCII, 32
	AttrApplicationVersion AttributeID = 0x0802 // ASCII, 8
	// AttrUserLabel is the user medium text label, text, 160. LTFS writes its
	// volume name here when it formats a tape ([LTFS] libltfs/tape.c).
	AttrUserLabel AttributeID = 0x0803
	// AttrTextEncoding is the text localization identifier, binary, 1. It
	// applies to all attributes in text format.
	AttrTextEncoding AttributeID = 0x0805
	// AttrBarcode is ASCII, 32. [HP5] adds "Format is YYYYMMDD", which is a
	// slip: the text describes a bar code, and [HP6] and [IBM] have no such
	// sentence.
	AttrBarcode AttributeID = 0x0806
	// AttrCoherency is the volume coherency information, binary. See Coherency.
	AttrCoherency AttributeID = 0x080C
)

// Values of AttrTextEncoding ([HP5] p. 150).
const (
	encodingASCII = 0x00
	encodingUTF8  = 0x81
)

// Format is how the value of an attribute is encoded.
type Format uint8

const (
	FormatBinary Format = 0
	FormatASCII  Format = 1 // 20h to 7Eh, padded with spaces
	FormatText   Format = 2 // in the encoding of AttrTextEncoding
)

// Attribute is one value from the cartridge memory.
type Attribute struct {
	ID       AttributeID
	ReadOnly bool // only the drive can change it
	Format   Format
	Value    []byte
}

// Attributes are the values of one partition, in ascending order.
type Attributes []Attribute

// Find returns the attribute, and false if the cartridge does not have it.
func (as Attributes) Find(id AttributeID) (Attribute, bool) {
	for _, a := range as {
		if a.ID == id {
			return a, true
		}
	}
	return Attribute{}, false
}

// Uint returns a binary attribute as a number.
func (as Attributes) Uint(id AttributeID) Count {
	a, _ := as.Find(id)
	return number(a.Value)
}

// Text returns an attribute in ASCII or text format without its padding, or ""
// if the cartridge does not have it. A character that cannot be shown becomes
// U+FFFD.
func (as Attributes) Text(id AttributeID) string {
	a, _ := as.Find(id)
	// LTFS pads text with NUL, others use spaces.
	s := strings.Trim(string(a.Value), "\x00 ")
	if a.Format == FormatText {
		if enc := as.Uint(AttrTextEncoding); !enc.Known || enc.N == encodingUTF8 || enc.N == encodingASCII {
			return printableText(s)
		}
		// One of the ISO 8859 sets. Only its ASCII half is certain.
	}
	return printable(s)
}

// printable replaces every byte that is not a printable ASCII character.
func printable(s string) string {
	b := []byte(s)
	var out strings.Builder
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			out.WriteRune(unicode.ReplacementChar)
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// printableText is printable for UTF-8.
func printableText(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(s, string(unicode.ReplacementChar)))
}

// attributeLength is more than the 16 KiB chip of LTO-6 and later can hold.
const attributeLength = 32 << 10

// Attributes reads all attributes of a partition; LTFS uses partitions 0 and 1.
//
// It does not check whether a tape is in the drive. An IBM drive before LTO-7
// keeps the attributes of the last cartridge and returns them when it is empty
// ([IBM] 5.2.16); use Cartridge unless that does not matter.
func (d *Device) Attributes(partition uint8) (Attributes, error) {
	b, err := d.do(Request{CDB: readAttributeCDB(partition, attributeLength), In: attributeLength})
	if err != nil {
		return nil, err
	}
	return parseAttributes(b)
}

// readAttributeCDB asks for the values (service action 00h) of all attributes
// from 0000h on ([HP5] p. 141). Byte 14 has the CACHE bit on newer drives, but
// is reserved on LTO-5 and must be 0 there.
func readAttributeCDB(partition uint8, length uint32) []byte {
	cdb := make([]byte, 16)
	cdb[0] = opReadAttribute
	cdb[7] = partition
	binary.BigEndian.PutUint32(cdb[10:], length)
	return cdb
}

// parseAttributes reads the answer to READ ATTRIBUTE ([HP5] p. 143 to 145).
func parseAttributes(b []byte) (Attributes, error) {
	const op = "READ ATTRIBUTE"
	if len(b) < 4 {
		return nil, malformed(op, "%d bytes, want at least 4", len(b))
	}
	// The length counts the bytes after it. It is not reduced when the answer is
	// cut off.
	n := uint64(binary.BigEndian.Uint32(b))
	if n > uint64(len(b)-4) {
		return nil, malformed(op, "%d bytes announced, %d received", n, len(b)-4)
	}
	var as Attributes
	for rest := b[4 : 4+n]; len(rest) > 0; {
		// ID (2), read-only bit and format (1), length (2), value.
		if len(rest) < 5 || len(rest) < 5+int(binary.BigEndian.Uint16(rest[3:])) {
			return nil, malformed(op, "the last attribute is cut off")
		}
		end := 5 + int(binary.BigEndian.Uint16(rest[3:]))
		as = append(as, Attribute{
			ID:       AttributeID(binary.BigEndian.Uint16(rest)),
			ReadOnly: rest[2]&0x80 != 0,
			Format:   Format(rest[2] & 0x03),
			Value:    rest[5:end:end],
		})
		rest = rest[end:]
	}
	return as, nil
}

// CartridgeKind is what a cartridge is for.
type CartridgeKind string

const (
	KindUnknown  CartridgeKind = ""
	KindData     CartridgeKind = "data"
	KindCleaning CartridgeKind = "cleaning"
	KindWORM     CartridgeKind = "worm" // can be written only once
)

// Cartridge is what the chip in the cartridge says.
type Cartridge struct {
	Kind            CartridgeKind
	Generation      Generation
	Serial          string // given by the maker; unique and never changes
	Manufacturer    string
	ManufactureDate string // YYYYMMDD

	VolumeName  string
	Barcode     string // only if a program has stored it
	Application string // the program that wrote the tape, such as "IBM LTFS 2.4.5"

	// Of the partition that was asked for.
	CapacityMiB, RemainingMiB Count

	LoadCount           Count
	WrittenMiB, ReadMiB Count // over the life of the tape
	MemoryFree          Count // bytes left in the chip
	PreviousAlerts      []TapeAlert
	Attributes          Attributes // everything, including what is not above
}

// Cartridge checks that a cartridge is in the drive and reads its chip. It
// works before the tape is ready to be read if the drive allows it, and for a
// cleaning cartridge.
func (d *Device) Cartridge(partition uint8) (Cartridge, error) {
	err := d.TestUnitReady()
	if err != nil && !memoryAccessible(err) {
		return Cartridge{}, err
	}
	as, readErr := d.Attributes(partition)
	if readErr != nil {
		if isKind(err, ErrCleaningCartridge) {
			return Cartridge{Kind: KindCleaning}, readErr
		}
		return Cartridge{}, readErr
	}
	c := newCartridge(as)
	if isKind(err, ErrCleaningCartridge) {
		c.Kind = KindCleaning
	}
	return c, nil
}

// memoryAccessible reports whether an answer to TEST UNIT READY says that a
// cartridge is there although no tape is ready.
func memoryAccessible(err error) bool {
	if isKind(err, ErrCleaningCartridge) || isKind(err, ErrNotLoaded) || isKind(err, ErrIncompatible) {
		return true
	}
	// 3A04h: medium not present, medium auxiliary memory accessible.
	var e *Error
	return errors.As(err, &e) && e.Kind == ErrNoMedium && e.Sense != nil && e.Sense.ASCQ == 0x04
}

// isKind is errors.Is for exactly this kind.
func isKind(err, kind error) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == kind
}

func newCartridge(as Attributes) Cartridge {
	c := Cartridge{
		Serial:          as.Text(AttrMediumSerial),
		Manufacturer:    as.Text(AttrManufacturer),
		ManufactureDate: as.Text(AttrManufactureDate),
		VolumeName:      as.Text(AttrUserLabel),
		Barcode:         as.Text(AttrBarcode),
		CapacityMiB:     as.Uint(AttrMaximumCapacity),
		RemainingMiB:    as.Uint(AttrRemainingCapacity),
		LoadCount:       as.Uint(AttrLoadCount),
		WrittenMiB:      as.Uint(AttrWrittenInLife),
		ReadMiB:         as.Uint(AttrReadInLife),
		MemoryFree:      as.Uint(AttrMemoryFree),
		Attributes:      as,
	}
	c.Application = strings.Join(strings.Fields(strings.Join([]string{
		as.Text(AttrApplicationVendor), as.Text(AttrApplicationName), as.Text(AttrApplicationVersion),
	}, " ")), " ")
	switch t := as.Uint(AttrMediumType); {
	case !t.Known:
	case t.N == 0x00:
		c.Kind = KindData
	case t.N == 0x01:
		c.Kind = KindCleaning
	case t.N == 0x80:
		c.Kind = KindWORM
	}
	// A formatted tape can have another density than the medium was made for:
	// an M8 tape is an LTO-7 cartridge.
	for _, id := range []AttributeID{AttrFormattedDensity, AttrMediumDensity} {
		if v := as.Uint(id); v.Known && v.N <= 0xFF && c.Generation == "" {
			c.Generation = TapeGeneration(byte(v.N))
		}
	}
	if a, ok := as.Find(AttrTapeAlertFlags); ok && len(a.Value) == 8 {
		c.PreviousAlerts = alertsFromBits(a.Value)
	}
	return c
}

// Coherency is what LTFS notes about a partition when it has written an index
// there: which index, and the state of the tape at that moment.
type Coherency struct {
	VolumeChange uint64 // the value of AttrVolumeChange then
	Generation   uint64 // of the index
	Block        uint64 // where the index begins, in that partition
	UUID         string // of the volume
}

// Coherency returns the note of LTFS, and false if there is none. The layout is the
// one of tape_get_cart_coherency in [LTFS] libltfs/tape.c.
func (as Attributes) Coherency() (Coherency, bool) {
	a, ok := as.Find(AttrCoherency)
	v := a.Value
	// The length of the first number (1), three numbers (8 each), the length of the
	// rest (2), "LTFS" with a NUL (5), the UUID with a NUL (37), the version (1). LTFS
	// does not rely on version 0.
	//
	// The NUL behind "LTFS" can be any byte: tape_set_cart_coherency of LTFS 2.4.9.0 does not write it, so what
	// was in its memory goes into the chip. LTFS itself refuses such a note then (12062W) and reads the tape
	// instead. The rest of the note is right.
	if !ok || len(v) != 70 || v[0] != 8 || string(v[27:31]) != "LTFS" || v[69] == 0 {
		return Coherency{}, false
	}
	return Coherency{
		VolumeChange: binary.BigEndian.Uint64(v[1:]),
		Generation:   binary.BigEndian.Uint64(v[9:]),
		Block:        binary.BigEndian.Uint64(v[17:]),
		UUID:         printable(string(v[32:68])),
	}, true
}
