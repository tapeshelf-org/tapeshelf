package scsi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Label is what tapeshelf stores in the chip of a cartridge. An empty field
// leaves the stored value as it is; nothing is ever deleted.
type Label struct {
	// VolumeName is the name for people, such as "Retro Games Vol. 1", at most
	// 160 bytes of UTF-8.
	VolumeName string
	// Barcode is what the label on the cartridge says, such as "T00007L5".
	Barcode string
	// Protected allows to try it with a write-protected cartridge too. The sources do not say that
	// every drive takes it, so the answer can be ErrWriteProtected all the same.
	Protected bool
}

// Lengths of the two attributes ([HP5] p. 149, [IBM] 6.5.2.4). A drive rejects
// other lengths.
const (
	userLabelLength = 160
	barcodeLength   = 32
)

// WriteLabel writes l to the chip of the cartridge whose medium serial number
// is serial, as read with Cartridge. It is the only method that changes
// anything, and several things keep it from doing so by accident:
//
//   - The Device must come from OpenWritable or NewWritable.
//   - Only the user label with its text encoding and the bar code can be
//     written. Attribute 080Ch, by which LTFS knows that its index is up to
//     date, cannot be reached from here.
//   - It reads the chip first and refuses if the serial number is another one,
//     or if the cartridge is not for data, or is write-protected without Label.Protected.
//     If the tape is changed after that, the drive answers the write with
//     ErrMediumChanged instead of carrying it out.
//   - It reads the chip again and returns ErrNotStored if it differs. Such a
//     failure, or one of the writing itself, can leave part of the label.
//
// The chip belongs to LTFS too: formatting a tape writes the same attributes
// ([LTFS] libltfs/tape.c). So call WriteLabel after formatting and while the
// tape is not mounted.
func (d *Device) WriteLabel(serial string, l Label) error {
	const op = "WRITE ATTRIBUTE"
	refuse := func(kind error, format string, args ...any) error {
		return &Error{Op: op, Kind: kind, Detail: fmt.Sprintf(format, args...)}
	}
	if !d.writable {
		return refuse(ErrReadOnly, "")
	}
	attrs, err := l.attributes()
	if err != nil {
		return refuse(ErrInvalidLabel, "%v", err)
	}
	if serial == "" {
		return refuse(ErrWrongCartridge, "no serial number given")
	}
	c, err := d.Cartridge(0)
	if err != nil {
		return err
	}
	if c.Serial != serial {
		return refuse(ErrWrongCartridge, "its serial number is %q, not %q", c.Serial, serial)
	}
	if c.Kind != KindData {
		return refuse(ErrWrongCartridge, "it is not a data cartridge (%q)", c.Kind)
	}
	m, err := d.Medium()
	if err != nil {
		return err
	}
	if m.WriteProtected && !l.Protected {
		return refuse(ErrWriteProtected, "")
	}

	list := parameterList(attrs)
	if _, err := d.do(Request{CDB: writeAttributeCDB(0, uint32(len(list))), Out: list}); err != nil {
		return err
	}

	stored, err := d.Attributes(0)
	if err != nil {
		return err
	}
	for _, want := range attrs {
		got, ok := stored.Find(want.ID)
		if !ok || !bytes.Equal(got.Value, want.Value) {
			return refuse(ErrNotStored, "attribute %04Xh", uint16(want.ID))
		}
	}
	return nil
}

// attributes returns the attributes to write in ascending order, as [HP5]
// p. 256 asks for.
func (l Label) attributes() (Attributes, error) {
	var as Attributes
	if l.VolumeName != "" {
		if err := checkText(l.VolumeName, userLabelLength); err != nil {
			return nil, fmt.Errorf("volume name: %w", err)
		}
		// LTFS does the same: text padded with NUL, declared as UTF-8.
		value := make([]byte, userLabelLength)
		copy(value, l.VolumeName)
		as = append(as,
			Attribute{ID: AttrUserLabel, Format: FormatText, Value: value},
			Attribute{ID: AttrTextEncoding, Format: FormatBinary, Value: []byte{encodingUTF8}})
	}
	if l.Barcode != "" {
		if err := checkText(l.Barcode, barcodeLength); err != nil {
			return nil, fmt.Errorf("barcode: %w", err)
		}
		if printable(l.Barcode) != l.Barcode {
			return nil, fmt.Errorf("barcode: only ASCII characters are possible")
		}
		value := bytes.Repeat([]byte{' '}, barcodeLength)
		copy(value, l.Barcode)
		as = append(as, Attribute{ID: AttrBarcode, Format: FormatASCII, Value: value})
	}
	if len(as) == 0 {
		return nil, fmt.Errorf("it is empty")
	}
	return as, nil
}

func checkText(s string, limit int) error {
	switch {
	case len(s) > limit:
		return fmt.Errorf("%d bytes, at most %d fit", len(s), limit)
	case !utf8.ValidString(s):
		return fmt.Errorf("not valid UTF-8")
	case strings.TrimSpace(s) != s:
		return fmt.Errorf("spaces at the beginning or end would be lost")
	case strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }):
		return fmt.Errorf("it contains a character that cannot be shown")
	}
	return nil
}

// writeAttributeCDB builds the command for a parameter list of length bytes
// ([HP5] p. 256).
//
// Byte 1 bit 0 is WTC (write through cache) in [IBM] 5.2.43, but reserved in
// [HP5] and [HP6], and HP drives reject a reserved bit that is set. So it stays
// 0. An IBM drive may then keep the value in its memory until the tape is
// unloaded.
func writeAttributeCDB(partition uint8, length uint32) []byte {
	cdb := make([]byte, 16)
	cdb[0] = opWriteAttribute
	cdb[7] = partition
	binary.BigEndian.PutUint32(cdb[10:], length)
	return cdb
}

// parameterList encodes attributes for WRITE ATTRIBUTE ([HP5] p. 144 and 257).
func parameterList(as Attributes) []byte {
	b := make([]byte, 4)
	for _, a := range as {
		b = binary.BigEndian.AppendUint16(b, uint16(a.ID))
		b = append(b, byte(a.Format))
		b = binary.BigEndian.AppendUint16(b, uint16(len(a.Value)))
		b = append(b, a.Value...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)-4))
	return b
}
