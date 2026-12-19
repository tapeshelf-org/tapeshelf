package scsi

import "strings"

// Identity is what a device says about itself.
type Identity struct {
	Vendor, Product string // "HP", "Ultrium 5-SCSI"
	Firmware        string
	Serial          string // empty if the device does not report one
	Tape            bool   // false for a disk, a tape library and so on
	Generation      Generation
}

const (
	inquiryLength = 96 // [HP5] p. 42 and [IBM] table 42 fill less or a little more
	serialLength  = 252
	pageSerial    = 0x80 // unit serial number
)

// Inquiry asks who the device is. It works without a tape and is the one
// command that does not collect pending errors (see the package comment).
func (d *Device) Inquiry() (Identity, error) {
	b, err := d.do(Request{CDB: inquiryCDB(0, inquiryLength), In: inquiryLength})
	if err != nil {
		return Identity{}, err
	}
	id, err := parseInquiry(b)
	if err != nil {
		return Identity{}, err
	}
	b, err = d.do(Request{CDB: inquiryCDB(pageSerial, serialLength), In: serialLength})
	if isKind(err, ErrIllegalRequest) {
		return id, nil // the page is optional in general
	}
	if err != nil {
		return Identity{}, err
	}
	id.Serial, err = parseSerial(b)
	if err != nil {
		return Identity{}, err
	}
	return id, nil
}

// inquiryCDB asks for the standard data, or for a vital product data page if
// page is not 0 ([HP5] p. 40).
func inquiryCDB(page byte, length uint16) []byte {
	cdb := []byte{opInquiry, 0, page, byte(length >> 8), byte(length), 0}
	if page != 0 {
		cdb[1] = 0x01 // EVPD
	}
	return cdb
}

func parseInquiry(b []byte) (Identity, error) {
	if len(b) < 36 {
		return Identity{}, malformed("INQUIRY", "%d bytes, want at least 36", len(b))
	}
	// Byte 4 counts the bytes after it. Nothing has been seen that returns less
	// than the 36 bytes of SCSI-2.
	if int(b[4])+5 < 36 {
		return Identity{}, malformed("INQUIRY", "additional length %d, want at least 31", b[4])
	}
	// Peripheral qualifier 0 and device type 1, sequential access.
	id := Identity{
		Tape:     b[0] == 0x01,
		Vendor:   cleanText(b[8:16]),
		Product:  cleanText(b[16:32]),
		Firmware: cleanText(b[32:36]),
	}
	if id.Tape {
		id.Generation = DriveGeneration(id.Product)
	}
	return id, nil
}

// ParseSerial returns the serial number in the page 80h that Inquiry reads. Linux reads
// it too when it finds a device, and shows it in sysfs as the file vpd_pg80.
func ParseSerial(page []byte) (string, error) { return parseSerial(page) }

func parseSerial(b []byte) (string, error) {
	if len(b) < 4 {
		return "", malformed("INQUIRY", "serial number page of %d bytes", len(b))
	}
	if b[1] != pageSerial {
		return "", malformed("INQUIRY", "page %02Xh instead of %02Xh", b[1], pageSerial)
	}
	n := int(b[2])<<8 | int(b[3])
	if n > len(b)-4 {
		return "", malformed("INQUIRY", "serial number of %d bytes, %d received", n, len(b)-4)
	}
	return cleanText(b[4 : 4+n]), nil
}

// cleanText returns text from a device without its padding. A byte that is not
// printable becomes U+FFFD, so that the text cannot harm a terminal or a log.
func cleanText(b []byte) string {
	return strings.Trim(printable(string(b)), " ")
}
