package scsi

import "encoding/binary"

// TestUnitReady returns nil if a tape is loaded and ready, and otherwise what
// is in the way, such as ErrNoMedium or ErrBecomingReady.
func (d *Device) TestUnitReady() error {
	_, err := d.do(Request{CDB: make([]byte, 6)}) // all zero, [HP5] "TEST UNIT READY"
	return err
}

// Medium is what the drive says about the loaded tape without its chip.
type Medium struct {
	Density    byte // medium density code, 0 if the drive does not report one
	Generation Generation
	// WriteProtected is true if the tab of the cartridge is set. The sources do
	// not say whether a drive also sets it for a generation that it can only
	// read.
	WriteProtected bool
}

// Medium checks that a tape is ready and asks the drive about it. The check
// comes first because without a tape the write protection is "unstable"
// ([HP5] p. 125).
func (d *Device) Medium() (Medium, error) {
	if err := d.TestUnitReady(); err != nil {
		return Medium{}, err
	}
	b, err := d.do(Request{CDB: modeSenseCDB(modeLength), In: modeLength})
	if err != nil {
		return Medium{}, err
	}
	return parseMode(b)
}

const modeLength = 64

// modeSenseCDB asks for mode page 0, which HP defines as the header and the
// block descriptor alone ([HP5] p. 125). The Linux st driver asks IBM drives for
// the same page (st.c, MODE SENSE in check_tape).
func modeSenseCDB(length uint16) []byte {
	return []byte{opModeSense10, 0, 0, 0, 0, 0, 0, byte(length >> 8), byte(length), 0}
}

// parseMode reads the mode parameter header ([HP5] p. 96, [IBM] table 329) and
// the block descriptor. The medium type in byte 2 is left alone: HP and IBM use
// different codes, and the chip of the cartridge says the same.
func parseMode(b []byte) (Medium, error) {
	if len(b) < 8 {
		return Medium{}, malformed("MODE SENSE", "%d bytes, want at least 8", len(b))
	}
	// The mode data length does not count itself.
	if n := int(binary.BigEndian.Uint16(b)); n < 6 {
		return Medium{}, malformed("MODE SENSE", "mode data length %d, want at least 6", n)
	}
	m := Medium{WriteProtected: b[3]&0x80 != 0}
	if n := int(binary.BigEndian.Uint16(b[6:])); n >= 8 {
		if len(b) < 16 {
			return Medium{}, malformed("MODE SENSE", "the block descriptor is cut off")
		}
		m.Density = b[8]
		m.Generation = TapeGeneration(m.Density)
	}
	return m, nil
}
